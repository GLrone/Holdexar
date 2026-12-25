package wishlist

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"holdexar/server-go/internal/monitoring"
)

func seedGroupFixture(t *testing.T, p *Pool) {
	t.Helper()
	db := p.DB
	rows := []struct {
		appid                     int64
		name, nameEn, nameCn, url string
	}{
		{220, "Portal 2", "Portal 2", "传送门 2", "https://img/220.jpg"},
		{400, "Portal", "Portal", "", ""},
		{620, "Portal 2", "Portal 2", "旧名字", ""},
	}
	for _, r := range rows {
		if _, e := db.Exec(`INSERT INTO games(appid,name,name_en,name_cn,header_image,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
 VALUES(?,?,?,?,?,0,0,0,0,0,0,0,0,0,0,0,0,0)`, r.appid, r.name, r.nameEn, r.nameCn, r.url); e != nil {
			t.Fatal(e)
		}
	}
}

func TestShareIdentityPersistentAndDerivedFromPublicKey(t *testing.T) {
	p, _ := poolFixture(t)
	ctx := context.Background()
	first, e := p.Groups(ctx)
	if e != nil {
		t.Fatal(e)
	}
	id1 := first["identity"].(map[string]any)["sharerId"].(string)
	if !strings.HasPrefix(id1, "HX-") || len(id1) != 22 {
		t.Fatalf("unexpected sharer id: %q", id1)
	}
	second, e := p.Groups(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if got := second["identity"].(map[string]any)["sharerId"].(string); got != id1 {
		t.Fatalf("identity regenerated: %q != %q", got, id1)
	}
	var n int
	if e := p.DB.QueryRow(`SELECT count(*) FROM share_identity`).Scan(&n); e != nil || n != 1 {
		t.Fatalf("identity rows=%d err=%v", n, e)
	}
}

func TestShareIdentityDefaultNamePrefersSteamThenCommunity(t *testing.T) {
	p, _ := poolFixture(t)
	ctx := context.Background()
	if _, e := p.DB.Exec(`INSERT INTO tracked_accounts(steamid,platform,external_id,persona_name,created_at) VALUES('ext:1001','community','1001','外部社区账号','2026-01-01 00:00:00')`); e != nil {
		t.Fatal(e)
	}
	if _, e := p.DB.Exec(`INSERT INTO steam_accounts(steam_id,cookies,persona_name,avatar_url,is_active,is_online,in_game,bound_at,wallet_error,wallet_backoff_level,wallet_fail_streak,wallet_frozen) VALUES('76561198000000001','x','Steam主号','',1,0,'','2026-01-02 00:00:00','',0,0,0)`); e != nil {
		t.Fatal(e)
	}
	groups, e := p.Groups(ctx)
	if e != nil {
		t.Fatal(e)
	}
	identity := groups["identity"].(map[string]any)
	if identity["name"] != "Steam主号" || identity["defaultName"] != "Steam主号" {
		t.Fatalf("steam primary should win: %v", identity)
	}
	if _, e := p.DB.Exec(`DELETE FROM steam_accounts`); e != nil {
		t.Fatal(e)
	}
	groups, _ = p.Groups(ctx)
	if got := groups["identity"].(map[string]any)["defaultName"]; got != "外部社区账号" {
		t.Fatalf("community fallback name=%v", got)
	}
}

func TestSystemGroupsAndBundleSupplement(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedGroupFixture(t, p)
	if _, e := p.Monitor.Apply(ctx, "game", []int64{220, 400}, monitoring.Change{Sources: map[int64][]string{220: {"discovery"}, 400: {"board"}}, AddOnly: true}); e != nil {
		t.Fatal(e)
	}
	var added []int64
	p.OnAdded = func(_ context.Context, ids []int64) (bool, error) { added = append(added, ids...); return true, nil }
	res, e := p.SupplementBundle(ctx, []int64{620, 9999, 620})
	if e != nil {
		t.Fatal(e)
	}
	if res["added"] != 2 || res["crawlTriggered"] != true || len(added) != 2 {
		t.Fatalf("supplement result=%v added=%v", res, added)
	}
	groups, e := p.Groups(ctx)
	if e != nil {
		t.Fatal(e)
	}
	byID := map[string]map[string]any{}
	for _, raw := range groups["groups"].([]map[string]any) {
		byID[raw["id"].(string)] = raw
	}
	if byID["sniff"]["count"] != 2 || byID["bundle"]["count"] != 2 {
		t.Fatalf("group counts=%v", byID)
	}
	detail, e := p.GroupDetail(ctx, "sniff")
	if e != nil {
		t.Fatal(e)
	}
	games := detail["games"].([]map[string]any)
	if len(games) != 2 {
		t.Fatalf("sniff detail games=%v", games)
	}
	bundleDetail, e := p.GroupDetail(ctx, "bundle")
	if e != nil {
		t.Fatal(e)
	}
	bundleGames := bundleDetail["games"].([]map[string]any)
	found := false
	for _, g := range bundleGames {
		if g["appid"].(int64) == 9999 {
			found = true
			if !strings.Contains(g["headerImage"].(string), "/steam/apps/9999/header.jpg") {
				t.Fatalf("fallback cover missing: %v", g)
			}
		}
	}
	if !found || len(bundleGames) != 2 {
		t.Fatalf("bundle detail=%v", bundleGames)
	}
	// 已在关注里的游戏再加入捆绑包补充：计入 bundled 分组且状态不重复新增。
	res2, e := p.SupplementBundle(ctx, []int64{220})
	if e != nil || res2["exists"] != 1 {
		t.Fatalf("existing supplement=%v err=%v", res2, e)
	}
	detail, _ = p.GroupDetail(ctx, "bundle")
	if detail["count"] != 3 {
		t.Fatalf("bundle group should include existing game, count=%v", detail["count"])
	}
	var n int
	if e := db.QueryRow(`SELECT count(*) FROM monitor_sources WHERE target_type='game' AND source='bundle' AND active=1`).Scan(&n); e != nil || n != 3 {
		t.Fatalf("bundle sources=%d err=%v", n, e)
	}
}

func TestRemoveFromPoolClearsGroupMembershipAndBundleSource(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedGroupFixture(t, p)
	if _, e := p.SupplementBundle(ctx, []int64{620}); e != nil {
		t.Fatal(e)
	}
	if _, e := p.Remove(ctx, []int64{620}, "pool_removed"); e != nil {
		t.Fatal(e)
	}
	var sources int
	if e := db.QueryRow(`SELECT count(*) FROM monitor_sources WHERE target_type='game' AND target_id=620 AND source='bundle' AND active=1`).Scan(&sources); e != nil || sources != 0 {
		t.Fatalf("bundle source still active: %d err=%v", sources, e)
	}
}

func TestShareExportPreviewAndImportGroup(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedGroupFixture(t, p)
	if _, e := p.Monitor.Apply(ctx, "game", []int64{220, 620}, monitoring.Change{Sources: map[int64][]string{220: {"discovery"}, 620: {"discovery"}}, AddOnly: true}); e != nil {
		t.Fatal(e)
	}
	shared, e := p.ShareGroup(ctx, "sniff", "分享测试号")
	if e != nil {
		t.Fatal(e)
	}
	payload := shared["payload"].(string)
	share, e := parseGroupShare(payload)
	if e != nil {
		t.Fatal(e)
	}
	if share.Sharer.Name != "分享测试号" || len(share.Games) != 2 || share.Games[0].AppID != 220 || share.Games[0].NameCn != "传送门 2" {
		t.Fatalf("share body=%+v", share)
	}
	if share.Games[1].NameCn != "旧名字" {
		t.Fatalf("share names=%+v", share.Games)
	}

	// 篡改名称后签名必须被拒绝。
	tampered := strings.Replace(payload, "旧名字", "被篡改的中文名", 1)
	if _, e := p.PreviewGroupImport(ctx, tampered); e == nil || !strings.Contains(e.Error(), "签名校验失败") {
		t.Fatalf("tampered share not rejected: %v", e)
	}

	preview, e := p.PreviewGroupImport(ctx, payload)
	if e != nil {
		t.Fatal(e)
	}
	if preview["gameCount"] != 2 || preview["nameChangeCount"] != 0 || preview["groupName"] != "自动嗅探 (2)" || preview["existingCount"] != 2 {
		t.Fatalf("preview=%v", preview)
	}
	// 给 620 一个不同旧名，验证新旧名对照。
	if _, e := db.Exec(`UPDATE games SET name_cn='本地旧名' WHERE appid=620`); e != nil {
		t.Fatal(e)
	}
	preview, e = p.PreviewGroupImport(ctx, payload)
	if e != nil {
		t.Fatal(e)
	}
	if preview["nameChangeCount"] != 1 {
		t.Fatalf("expected only 620 changed, preview=%v", preview)
	}
	changes := preview["nameChanges"].([]map[string]any)
	if len(changes) != 1 || changes[0]["appid"].(int64) != 620 || changes[0]["oldName"] != "本地旧名" || changes[0]["newName"] != "旧名字" {
		t.Fatalf("name changes=%v", changes)
	}

	var crawlTouched []int64
	if _, e := db.Exec(`UPDATE games SET smart_score=0.01 WHERE appid=620`); e != nil {
		t.Fatal(e)
	}
	p.OnAdded = func(_ context.Context, ids []int64) (bool, error) {
		crawlTouched = append(crawlTouched, ids...)
		return false, nil
	}
	imported, e := p.ImportGroup(ctx, payload, "", true)
	if e != nil {
		t.Fatal(e)
	}
	gid := imported["groupId"].(int64)
	if imported["groupName"] != "自动嗅探 (2)" || imported["gameCount"] != 2 || imported["namesApplied"] != 1 || imported["existed"] != 2 {
		t.Fatalf("import=%v", imported)
	}
	if len(crawlTouched) != 0 {
		t.Fatalf("already active games should not re-crawl: %v", crawlTouched)
	}
	var nameCn, source string
	if e := db.QueryRow(`SELECT name_cn,name_cn_source FROM games WHERE appid=620`).Scan(&nameCn, &source); e != nil || nameCn != "旧名字" || source != "share" {
		t.Fatalf("name after import=%q source=%q err=%v", nameCn, source, e)
	}
	var sharedScore float64
	if e := db.QueryRow(`SELECT smart_score FROM games WHERE appid=620`).Scan(&sharedScore); e != nil || sharedScore <= 0.34 {
		t.Fatalf("分享写入中文名后应重算智能分，实际 %v (%v)", sharedScore, e)
	}
	detail, e := p.GroupDetail(ctx, "分享测试号")
	if e == nil {
		t.Fatalf("shared group should be addressed by numeric id, not name: %v", detail)
	}
	detail, e = p.GroupDetail(ctx, strconv.FormatInt(gid, 10))
	if e != nil {
		t.Fatal(e)
	}
	if detail["count"] != 2 || detail["sharerName"] != "分享测试号" || detail["verified"] != true {
		t.Fatalf("shared detail=%v", detail)
	}
	// 已在关注（discovery）的游戏也新增了 share 来源，因此仍可在分享分组里看到。
	var shareSources int
	if e := db.QueryRow(`SELECT count(*) FROM monitor_sources WHERE target_type='game' AND source=? AND active=1`, shareSourceName(gid)).Scan(&shareSources); e != nil || shareSources != 2 {
		t.Fatalf("share sources=%d err=%v", shareSources, e)
	}

	// 同名再次导入自动加序号。
	again, e := p.ImportGroup(ctx, payload, "", false)
	if e != nil {
		t.Fatal(e)
	}
	if again["groupName"] != "自动嗅探 (3)" {
		t.Fatalf("duplicate name=%v", again["groupName"])
	}

	// 重命名与删除。
	key := strconv.FormatInt(gid, 10)
	renamed, e := p.RenameGroup(ctx, key, "自定义分组名")
	if e != nil || renamed["name"] != "自定义分组名" {
		t.Fatalf("rename=%v err=%v", renamed, e)
	}
	if _, e := p.RenameGroup(ctx, "sniff", "x"); e == nil {
		t.Fatal("system group rename must be rejected")
	}
	if _, e := p.DeleteGroup(ctx, key); e != nil {
		t.Fatal(e)
	}
	if _, e := p.GroupDetail(ctx, key); e != errGroupMissing {
		t.Fatalf("deleted group still resolvable: %v", e)
	}
	// discovery 来源仍在，所以游戏仍在关注；仅 share 来源被摘除。
	var states map[int64]string
	states, e = p.Monitor.States(ctx, "game", []int64{220, 620})
	if e != nil || states[220] != "active" || states[620] != "active" {
		t.Fatalf("states after delete=%v err=%v", states, e)
	}
}

func TestImportGroupAddsNewGamesAndRemovesMembershipOnPoolRemove(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedGroupFixture(t, p)
	// 走本机身份导出，再清空关注来源与分组，模拟另一台机器导入。
	if _, e := p.Monitor.Apply(ctx, "game", []int64{220, 620}, monitoring.Change{Sources: map[int64][]string{220: {"discovery"}, 620: {"discovery"}}, AddOnly: true}); e != nil {
		t.Fatal(e)
	}
	shared, e := p.ShareGroup(ctx, "sniff", "分享者甲")
	if e != nil {
		t.Fatal(e)
	}
	// 清空本机来源与已有分组，让导入面对干净状态。
	if _, e := p.Monitor.Apply(ctx, "game", []int64{220}, monitoring.Change{Sources: map[int64][]string{}, Managed: []string{"discovery"}}); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`DELETE FROM follow_groups`); e != nil {
		t.Fatal(e)
	}
	imported, e := p.ImportGroup(ctx, shared["payload"].(string), "自定义名称", false)
	if e != nil {
		t.Fatal(e)
	}
	gid := imported["groupId"].(int64)
	if imported["added"] != 1 || imported["existed"] != 1 || imported["groupName"] != "自定义名称" {
		t.Fatalf("import fresh=%v", imported)
	}
	key := strconv.FormatInt(gid, 10)
	// 从关注移除其中一款，分享分组与来源同步收敛。
	if _, e := p.Remove(ctx, []int64{220}, "pool_removed"); e != nil {
		t.Fatal(e)
	}
	detail, e := p.GroupDetail(ctx, key)
	if e != nil {
		t.Fatal(e)
	}
	if detail["count"] != 1 || detail["games"].([]map[string]any)[0]["appid"].(int64) != 620 {
		t.Fatalf("group after pool remove=%v", detail)
	}
	var items int
	if e := db.QueryRow(`SELECT count(*) FROM follow_group_items WHERE group_id=?`, gid).Scan(&items); e != nil || items != 1 {
		t.Fatalf("group items=%d err=%v", items, e)
	}
	// 分享空分组应被拒绝。
	if _, e := p.ShareGroup(ctx, "bundle", ""); e == nil {
		t.Fatal("empty bundle group share must be rejected")
	}
	if _, e := p.ShareGroup(ctx, key, ""); e != nil {
		t.Fatalf("re-share shared group failed: %v", e)
	}
	payload := shared["payload"].(string)
	var parsed GroupShare
	if e := json.Unmarshal([]byte(payload), &parsed); e != nil || parsed.Format != groupShareFormat {
		t.Fatalf("payload format invalid: %v %+v", e, parsed)
	}
}
