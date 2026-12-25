package wishlist

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"holdexar/server-go/internal/monitoring"
)

func seedAuthoringGames(t *testing.T, db *sql.DB) {
	t.Helper()
	rows := []struct {
		appid                          int64
		name, nameEn, nameCn, gameType any
		adult                          bool
		positive, reviews              int
		release                        string
		smart                          float64
		price, original, discount      int64
		tags                           []int
		noPrice                        bool
	}{
		{1001, "AAA One", "AAA One", "热门大作", nil, false, 9200, 20000, "2020-01-01", 5, 19800, 19800, 0, []int{19, 1685}, false},
		{1002, "Indie Gem", "Indie Gem", "独立精品", nil, false, 9600, 3000, "2024-05-01", 3, 3800, 7600, 50, []int{492, 19}, false},
		{1003, "DLC Thing", "DLC Thing", nil, "DLC", false, 9500, 5000, "2021-01-01", 9, 1000, 1000, 90, []int{19}, false},
		{1004, "Adult Game", "Adult Game", nil, nil, true, 9600, 8000, "2022-01-01", 9, 2000, 5000, 60, []int{19}, false},
		{1005, "Coop Deal", "Coop Deal", "联机折扣", nil, false, 8200, 600, "2023-01-01", 2, 1200, 1500, 50, []int{1685, 492}, false},
		{1006, "No Price", "No Price", nil, nil, false, 9900, 9000, "2020-01-01", 8, 0, 0, 0, []int{19}, true},
	}
	for _, r := range rows {
		if _, e := db.Exec(`INSERT INTO games(appid,name,name_en,name_cn,name_cn_source,type,header_image,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,smart_score,is_adult,is_visual_novel,release_date,removed_strikes,positive_rate,positive_reviews,review_count,view_count)
 VALUES(?,?,?,?,?,?,?,0,0,0,0,0,0,0,?,?,0,?,0,?,0,?,0)`,
			r.appid, r.name, r.nameEn, r.nameCn, "community", r.gameType, "", r.smart, r.adult, r.release, r.positive, r.reviews); e != nil {
			t.Fatalf("seed game %d: %v", r.appid, e)
		}
		if !r.noPrice {
			if _, e := db.Exec(`INSERT INTO game_current_prices(appid,region_code,currency,price,original_price,discount_percent,price_status,fail_count,cny_fen,updated_at)
 VALUES(?,'CN','CNY',?,?,?,'ok',0,?,'2026-12-18 10:00:00.000000')`, r.appid, r.price, r.original, r.discount, r.price); e != nil {
				t.Fatalf("seed price %d: %v", r.appid, e)
			}
		}
		for _, tag := range r.tags {
			if _, e := db.Exec(`INSERT OR IGNORE INTO game_tags(appid,tagid,weight) VALUES(?,?,1)`, r.appid, tag); e != nil {
				t.Fatal(e)
			}
		}
	}
	for _, tag := range []struct {
		id     int
		zh, en string
	}{{19, "动作", "Action"}, {492, "独立", "Indie"}, {1685, "合作", "Co-op"}} {
		if _, e := db.Exec(`INSERT OR IGNORE INTO tags(tagid,name_zh,name_en) VALUES(?,?,?)`, tag.id, tag.zh, tag.en); e != nil {
			t.Fatal(e)
		}
	}
}

func TestCustomGroupAuthoringAndSharing(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedAuthoringGames(t, db)

	created, e := p.CreateGroup(ctx, " 3A  大作 ")
	if e != nil {
		t.Fatal(e)
	}
	gid := created["id"].(string)
	if created["name"] != "3A 大作" || created["kind"] != "custom" {
		t.Fatalf("created=%v", created)
	}
	for _, bad := range []string{"", "   ", string(make([]rune, 61))} {
		if _, e := p.CreateGroup(ctx, bad); e == nil {
			t.Fatalf("invalid name %q accepted", bad)
		}
	}
	if _, e := p.CreateGroup(ctx, "3A 大作"); e == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, e := p.CreateGroup(ctx, "自动嗅探"); e == nil {
		t.Fatal("reserved system name accepted")
	}
	if _, e := p.CreateGroup(ctx, "我的第二组"); e != nil {
		t.Fatal(e)
	}

	groups, e := p.Groups(ctx)
	if e != nil {
		t.Fatal(e)
	}
	foundCustom := false
	for _, g := range groups["groups"].([]map[string]any) {
		if g["id"] == gid {
			foundCustom = g["kind"] == "custom" && g["name"] == "3A 大作" && g["system"] == false && g["count"] == 0
		}
	}
	if !foundCustom {
		t.Fatalf("custom group missing from list: %v", groups["groups"])
	}

	add, e := p.AddGroupItems(ctx, gid, []int64{1001, 1002, 9999, 1001})
	if e != nil {
		t.Fatal(e)
	}
	if add["added"] != 2 || add["exists"] != 0 || add["invalid"] != 1 || add["total"] != 3 {
		t.Fatalf("add=%v", add)
	}
	again, _ := p.AddGroupItems(ctx, gid, []int64{1001, 1003})
	if again["added"] != 1 || again["exists"] != 1 {
		t.Fatalf("second add=%v", again)
	}
	var monitorSources int
	if e := db.QueryRow(`SELECT count(*) FROM monitor_sources WHERE target_type='game' AND target_id IN (1001,1002,1003)`).Scan(&monitorSources); e != nil || monitorSources != 0 {
		t.Fatalf("custom group should not touch monitoring: %d err=%v", monitorSources, e)
	}
	detail, e := p.GroupDetail(ctx, gid)
	if e != nil {
		t.Fatal(e)
	}
	if detail["count"] != 3 || detail["kind"] != "custom" || detail["system"] != false {
		t.Fatalf("detail=%v", detail)
	}
	names := map[int64]string{}
	for _, raw := range detail["games"].([]map[string]any) {
		g := raw
		names[g["appid"].(int64)] = g["name"].(string)
		if g["headerImage"] == "" {
			t.Fatal("cover fallback missing")
		}
	}
	if names[1001] != "热门大作" || names[1002] != "独立精品" || names[1003] != "DLC Thing" {
		t.Fatalf("names=%v", names)
	}

	// 重命名为已存在名称被拒；正常改名成功。
	if _, e := p.RenameGroup(ctx, gid, "我的第二组"); e == nil {
		t.Fatal("rename to existing name accepted")
	}
	if _, e := p.RenameGroup(ctx, gid, "3A大作"); e != nil {
		t.Fatal(e)
	}

	// 分享自定义分组：分组名随分享走，分享者名单独作为署名。
	shared, e := p.ShareGroup(ctx, gid, "作者甲")
	if e != nil {
		t.Fatal(e)
	}
	share, e := parseGroupShare(shared["payload"].(string))
	if e != nil {
		t.Fatal(e)
	}
	if share.Group.Name != "3A大作" || share.Sharer.Name != "作者甲" || len(share.Games) != 3 {
		t.Fatalf("custom share=%+v", share)
	}
	preview, e := p.PreviewGroupImport(ctx, shared["payload"].(string))
	if e != nil {
		t.Fatal(e)
	}
	if preview["groupName"] != "3A大作 (2)" {
		t.Fatalf("preview default name should follow shared group name: %v", preview)
	}
	imported, e := p.ImportGroup(ctx, shared["payload"].(string), "", false)
	if e != nil {
		t.Fatal(e)
	}
	if imported["groupName"] != "3A大作 (2)" || imported["added"] != 3 {
		t.Fatalf("imported=%v", imported)
	}
	importedKey := strconv.FormatInt(imported["groupId"].(int64), 10)
	importedDetail, e := p.GroupDetail(ctx, importedKey)
	if e != nil {
		t.Fatal(e)
	}
	if importedDetail["name"] != "3A大作 (2)" || importedDetail["sharerName"] != "作者甲" || importedDetail["kind"] != "shared" {
		t.Fatalf("imported detail=%v", importedDetail)
	}
	// 再次导入同名分组自动加序号。
	dup, _ := p.ImportGroup(ctx, shared["payload"].(string), "", false)
	if dup["groupName"] != "3A大作 (3)" {
		t.Fatalf("duplicate import name=%v", dup["groupName"])
	}

	// 从关注移除游戏只清分享分组条目，不影响自建分组清单。
	if _, e := p.Monitor.Apply(ctx, "game", []int64{1002}, monitoring.Change{Sources: map[int64][]string{1002: {"discovery"}}, AddOnly: true}); e != nil {
		t.Fatal(e)
	}
	if _, e := p.Remove(ctx, []int64{1002}, "pool_removed"); e != nil {
		t.Fatal(e)
	}
	detail, _ = p.GroupDetail(ctx, gid)
	if detail["count"] != 3 {
		t.Fatalf("pool removal must not touch custom group items: %v", detail)
	}
	importedDetail, _ = p.GroupDetail(ctx, importedKey)
	if importedDetail["count"] != 2 {
		t.Fatalf("pool removal should remove from shared group: %v", importedDetail)
	}

	// 批量移除 / 清空。
	removed, e := p.RemoveGroupItems(ctx, gid, []int64{1001, 8888})
	if e != nil || removed["removed"] != 1 || removed["missing"] != 1 {
		t.Fatalf("remove=%v err=%v", removed, e)
	}
	cleared, e := p.ClearGroupItems(ctx, gid)
	if e != nil || cleared["removed"] != 2 {
		t.Fatalf("clear=%v err=%v", cleared, e)
	}
	detail, _ = p.GroupDetail(ctx, gid)
	if detail["count"] != 0 {
		t.Fatalf("after clear count=%v", detail["count"])
	}

	// 非自建分组不可编辑；系统分组不可改名。
	if _, e := p.AddGroupItems(ctx, importedKey, []int64{1001}); e == nil {
		t.Fatal("shared group items must be immutable")
	}
	if _, e := p.RenameGroup(ctx, "sniff", "x"); e == nil {
		t.Fatal("system group rename must be rejected")
	}

	// 删除自建分组只删分组与清单。
	deleted, e := p.DeleteGroup(ctx, gid)
	if e != nil || deleted["removed"] != true {
		t.Fatalf("delete=%v err=%v", deleted, e)
	}
	if _, e := p.GroupDetail(ctx, gid); e != errGroupMissing {
		t.Fatalf("deleted group still present: %v", e)
	}
}

func TestDraftGroupFiltersAndOrdering(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedAuthoringGames(t, db)
	// 1002 标记为已拥有，用于验证排除已拥有。
	if _, e := db.Exec(`INSERT INTO wishlist_items(steamid,appid,added_at,active,owned,manual,wishlisted,manual_pool,excluded,board_pool) VALUES('s',1002,'2026-01-01 00:00:00.000000',1,1,0,0,0,0,0)`); e != nil {
		t.Fatal(e)
	}

	draft := func(req groupDraftRequest) []groupDraftGame {
		t.Helper()
		res, e := p.DraftGroup(ctx, req)
		if e != nil {
			t.Fatal(e)
		}
		return res["items"].([]groupDraftGame)
	}

	all := draft(groupDraftRequest{Limit: 10})
	if len(all) != 3 || all[0].AppID != 1001 || all[1].AppID != 1002 || all[2].AppID != 1005 {
		t.Fatalf("default draft=%+v", all)
	}
	for _, g := range all {
		if g.AppID == 1003 || g.AppID == 1004 || g.AppID == 1006 {
			t.Fatalf("excluded game leaked: %+v", g)
		}
	}
	if all[0].Name != "热门大作" || all[0].PriceFen == nil || *all[0].PriceFen != 19800 || all[0].PositiveRate == nil || *all[0].PositiveRate != 92 || all[0].ReviewCount != 20000 {
		t.Fatalf("draft item fields=%+v", all[0])
	}

	limited := draft(groupDraftRequest{Limit: 2})
	if len(limited) != 2 || limited[0].AppID != 1001 || limited[1].AppID != 1002 {
		t.Fatalf("limited=%+v", limited)
	}

	anyAction := draft(groupDraftRequest{Tags: []int64{19}, TagMode: "any", Limit: 10})
	if len(anyAction) != 2 || anyAction[0].AppID != 1001 || anyAction[1].AppID != 1002 {
		t.Fatalf("tag any=%+v", anyAction)
	}
	allTags := draft(groupDraftRequest{Tags: []int64{19, 492}, TagMode: "all", Limit: 10})
	if len(allTags) != 1 || allTags[0].AppID != 1002 {
		t.Fatalf("tag all=%+v", allTags)
	}
	anyTags := draft(groupDraftRequest{Tags: []int64{19, 492}, TagMode: "any", Limit: 10})
	if len(anyTags) != 3 {
		t.Fatalf("tag any multi=%+v", anyTags)
	}

	deals := draft(groupDraftRequest{OnlyDiscounted: true, MinDiscount: 50, MinRating: 90, MinReviews: 1000, Limit: 10})
	if len(deals) != 1 || deals[0].AppID != 1002 {
		t.Fatalf("deals=%+v", deals)
	}
	budget := draft(groupDraftRequest{MaxPriceFen: int64Ptr(1500), Limit: 10})
	if len(budget) != 1 || budget[0].AppID != 1005 {
		t.Fatalf("budget=%+v", budget)
	}
	notOwned := draft(groupDraftRequest{ExcludeOwned: true, Limit: 10})
	if len(notOwned) != 2 || notOwned[0].AppID != 1001 || notOwned[1].AppID != 1005 {
		t.Fatalf("exclude owned=%+v", notOwned)
	}
	byPrice := draft(groupDraftRequest{Sort: "price", Limit: 10})
	if byPrice[0].AppID != 1005 || byPrice[1].AppID != 1002 || byPrice[2].AppID != 1001 {
		t.Fatalf("price order=%+v", byPrice)
	}
	byDiscount := draft(groupDraftRequest{Sort: "discount", Limit: 10})
	if byDiscount[0].AppID != 1002 || byDiscount[1].AppID != 1005 || byDiscount[2].AppID != 1001 {
		t.Fatalf("discount order=%+v", byDiscount)
	}
	byRating := draft(groupDraftRequest{Sort: "rating", Limit: 10})
	if byRating[0].AppID != 1002 || byRating[1].AppID != 1001 || byRating[2].AppID != 1005 {
		t.Fatalf("rating order=%+v", byRating)
	}
	if none := draft(groupDraftRequest{Tags: []int64{99999}, Limit: 10}); len(none) != 0 {
		t.Fatalf("unknown tag should return empty: %+v", none)
	}

	bad := []groupDraftRequest{
		{Limit: 101},
		{MinRating: 101},
		{MinDiscount: -1},
		{Tags: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9}},
		{Tags: []int64{1}, TagMode: "bad"},
		{Sort: "bad"},
		{MinPriceFen: int64Ptr(2000), MaxPriceFen: int64Ptr(1000)},
	}
	for i, req := range bad {
		if _, e := p.DraftGroup(ctx, req); e == nil {
			t.Fatalf("invalid draft request %d accepted: %+v", i, req)
		}
	}

	// total 统计包含符合条件但未返回的数量。
	res, e := p.DraftGroup(ctx, groupDraftRequest{Limit: 1})
	if e != nil || res["total"] != int64(3) {
		t.Fatalf("total=%v err=%v", res["total"], e)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestGroupSyncAndCustomNameShare(t *testing.T) {
	p, db := poolFixture(t)
	seedAuthoringGames(t, db)

	mux := http.NewServeMux()
	p.RegisterGroups(mux)
	call := func(method, path, body string, want int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s => %d %s", method, path, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if len(rec.Body.Bytes()) > 0 {
			if e := json.Unmarshal(rec.Body.Bytes(), &out); e != nil {
				t.Fatal(e)
			}
		}
		return out
	}

	created := call("POST", "/api/v1/pool/groups", `{"name":"冬促精选","appids":[1001,1002,999999]}`, 200)
	gid := created["id"].(string)
	if created["added"].(float64) != 2 || created["invalid"].(float64) != 1 {
		t.Fatalf("create with items=%v", created)
	}

	replaced := call("PUT", "/api/v1/pool/groups/"+gid+"/items", `{"appids":[1002,1005]}`, 200)
	if replaced["count"].(float64) != 2 || replaced["added"].(float64) != 1 || replaced["removed"].(float64) != 1 {
		t.Fatalf("replace items=%v", replaced)
	}
	call("PUT", "/api/v1/pool/groups/sniff/items", `{"appids":[1001]}`, 404)

	// 分享已有分组时自定义对外显示的分组名称。
	override := call("POST", "/api/v1/pool/groups/"+gid+"/share", `{"sharerName":"榜单作者","groupName":"2026 冬促必买单"}`, 200)
	if override["groupName"] != "2026 冬促必买单" {
		t.Fatalf("override groupName=%v", override)
	}
	preview := call("POST", "/api/v1/pool/groups/import/preview",
		fmt.Sprintf(`{"payload":%q}`, override["payload"].(string)), 200)
	if preview["groupName"] != "2026 冬促必买单" {
		t.Fatalf("preview override name=%v", preview)
	}

	// 直接按 AppID 集合生成签名分组（无需先存库），接收方预览与导入应显示自定义名称。
	direct := call("POST", "/api/v1/pool/groups/share",
		`{"groupName":"乌克兰低价独立榜","sharerName":"榜单作者","appids":[1005,1001,1005]}`, 200)
	if direct["groupName"] != "乌克兰低价独立榜" || direct["gameCount"].(float64) != 2 {
		t.Fatalf("direct share=%v", direct)
	}
	directPreview := call("POST", "/api/v1/pool/groups/import/preview",
		fmt.Sprintf(`{"payload":%q}`, direct["payload"].(string)), 200)
	if directPreview["groupName"] != "乌克兰低价独立榜" || directPreview["gameCount"].(float64) != 2 {
		t.Fatalf("direct preview=%v", directPreview)
	}
	imported := call("POST", "/api/v1/pool/groups/import",
		fmt.Sprintf(`{"payload":%q,"groupName":"","applyNames":false}`, direct["payload"].(string)), 200)
	if imported["groupName"] != "乌克兰低价独立榜" {
		t.Fatalf("imported groupName=%v", imported)
	}
	// 非法空名称或空列表拒绝。
	call("POST", "/api/v1/pool/groups/share", `{"groupName":"","appids":[1001]}`, 400)
	call("POST", "/api/v1/pool/groups/share", `{"groupName":"空榜","appids":[]}`, 400)
}
