package wishlist

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"holdexar/server-go/internal/monitoring"
)

func seedSharePriceFixture(t *testing.T, p *Pool) {
	t.Helper()
	db := p.DB
	seedGroupFixture(t, p)
	stmts := []string{
		`UPDATE games SET hl_flag=1, history_low_state='recorded_low' WHERE appid=220`,
		`UPDATE games SET hl_flag=3, history_low_state='not_low' WHERE appid=620`,
		// 220：史低 3000 分（-50%），当前同价新史低。
		// 620：史低 2000 分（-60%），豪华版 900 分必须被标准版口径排除。
		// 400：当前在售 sub=300 只认 300 链内历史，旧包 sub=299 的 500 分不得混入。
		`INSERT INTO game_price_history(appid,region_code,currency,price,original_price,discount_percent,sub_id,is_gold,version_suffix,is_bundle,price_status,cny_fen,snapshot_at) VALUES
		 (220,'CN','CNY',6000,6000,0,100,0,'',0,'ok',6000,'2025-01-10 08:00:00'),
		 (220,'CN','CNY',3000,6000,50,100,0,'',0,'ok',3000,'2025-06-01 08:00:00'),
		 (220,'CN','CNY',4500,6000,25,100,0,'',0,'ok',4500,'2025-03-01 08:00:00'),
		 (620,'CN','CNY',2000,5000,60,200,0,'',0,'ok',2000,'2025-02-01 08:00:00'),
		 (620,'CN','CNY',2500,5000,50,200,0,'',0,'ok',2500,'2025-05-01 08:00:00'),
		 (620,'CN','CNY',900,5000,82,201,0,'Deluxe Edition',0,'ok',900,'2025-04-01 08:00:00'),
		 (400,'CN','CNY',4000,4000,0,300,0,'',0,'ok',4000,'2025-01-01 08:00:00'),
		 (400,'CN','CNY',3500,4000,12,300,0,'',0,'ok',3500,'2025-03-01 08:00:00'),
		 (400,'CN','CNY',500,4000,90,299,0,'',0,'ok',500,'2025-02-01 08:00:00')`,
		`INSERT INTO game_current_prices(appid,region_code,currency,price,original_price,discount_percent,sub_id,price_status,fail_count,cny_fen,updated_at) VALUES
		 (220,'CN','CNY',3000,6000,50,100,'ok',0,3000,'2025-06-02 08:00:00'),
		 (620,'CN','CNY',2500,5000,40,200,'ok',0,2500,'2025-06-02 08:00:00'),
		 (400,'CN','CNY',3500,4000,12,300,'ok',0,3500,'2025-06-02 08:00:00')`,
	}
	for _, s := range stmts {
		if _, e := db.Exec(s); e != nil {
			t.Fatal(e)
		}
	}
}

func shareTestInt(t *testing.T, label string, got *int64, want int64) {
	t.Helper()
	if got == nil || *got != want {
		var shown any = nil
		if got != nil {
			shown = *got
		}
		t.Fatalf("%s = %v, want %d", label, shown, want)
	}
}

func TestShareGroupIncludesHistoryLowPriceAndDiscount(t *testing.T) {
	p, db := poolFixture(t)
	ctx := context.Background()
	seedSharePriceFixture(t, p)
	if _, e := p.Monitor.Apply(ctx, "game", []int64{220, 400, 620}, monitoring.Change{
		Sources: map[int64][]string{220: {"discovery"}, 400: {"discovery"}, 620: {"discovery"}}, AddOnly: true,
	}); e != nil {
		t.Fatal(e)
	}
	shared, e := p.ShareGroup(ctx, "sniff", "价格测试号")
	if e != nil {
		t.Fatal(e)
	}
	if shared["gameCount"] != 3 || shared["lowCount"] != 3 || shared["newLowCount"] != 1 {
		t.Fatalf("share summary=%v", shared)
	}
	payload := shared["payload"].(string)
	share, e := parseGroupShare(payload)
	if e != nil {
		t.Fatal(e)
	}
	if share.Version != 2 || groupShareVersion != 2 {
		t.Fatalf("share version=%d const=%d", share.Version, groupShareVersion)
	}
	byID := map[int64]GroupShareGame{}
	for _, g := range share.Games {
		byID[g.AppID] = g
	}
	g220 := byID[220]
	shareTestInt(t, "220 priceFen", g220.PriceFen, 3000)
	shareTestInt(t, "220 discount", g220.Discount, 50)
	shareTestInt(t, "220 historyLowFen", g220.HistoryLowFen, 3000)
	shareTestInt(t, "220 historyLowDiscount", g220.HistoryLowDiscount, 50)
	shareTestInt(t, "220 hlFlag", g220.HlFlag, 1)
	if g220.HistoryLowAt != "2025-06-01" || g220.HistoryLowState != "recorded_low" {
		t.Fatalf("220 low meta=%+v", g220)
	}
	g620 := byID[620]
	shareTestInt(t, "620 priceFen", g620.PriceFen, 2500)
	shareTestInt(t, "620 discount", g620.Discount, 40)
	shareTestInt(t, "620 historyLowFen", g620.HistoryLowFen, 2000)
	shareTestInt(t, "620 historyLowDiscount", g620.HistoryLowDiscount, 60)
	shareTestInt(t, "620 hlFlag", g620.HlFlag, 3)
	if g620.HistoryLowAt != "2025-02-01" || g620.HistoryLowState != "not_low" {
		t.Fatalf("620 low meta=%+v", g620)
	}
	g400 := byID[400]
	shareTestInt(t, "400 historyLowFen", g400.HistoryLowFen, 3500)
	shareTestInt(t, "400 historyLowDiscount", g400.HistoryLowDiscount, 12)
	if g400.HlFlag != nil {
		t.Fatalf("400 hlFlag should be omitted, got %v", *g400.HlFlag)
	}
	if shareGameIsNewLow(g620) || shareGameIsNewLow(g400) || !shareGameIsNewLow(g220) {
		t.Fatalf("new low detection wrong: 220=%v 400=%v 620=%v", shareGameIsNewLow(g220), shareGameIsNewLow(g400), shareGameIsNewLow(g620))
	}

	tampered := strings.Replace(payload, `"historyLowFen":3000`, `"historyLowFen":2000`, 1)
	if tampered == payload {
		t.Fatalf("payload missing historyLowFen: %s", payload)
	}
	if _, e := p.PreviewGroupImport(ctx, tampered); e == nil || !strings.Contains(e.Error(), "签名校验失败") {
		t.Fatalf("tampered price not rejected: %v", e)
	}

	preview, e := p.PreviewGroupImport(ctx, payload)
	if e != nil {
		t.Fatal(e)
	}
	if preview["lowCount"] != 3 || preview["newLowCount"] != 1 {
		t.Fatalf("preview summary=%v", preview)
	}

	imported, e := p.ImportGroup(ctx, payload, "", false)
	if e != nil {
		t.Fatal(e)
	}
	gid := imported["groupId"].(int64)
	var lowFen, lowDiscount, priceFen, discount, hlFlag sql.NullInt64
	var lowAt, lowState sql.NullString
	if e = db.QueryRow(`SELECT history_low_fen,history_low_discount,price_fen,discount,hl_flag,history_low_at,history_low_state FROM follow_group_items WHERE group_id=? AND appid=220`, gid).
		Scan(&lowFen, &lowDiscount, &priceFen, &discount, &hlFlag, &lowAt, &lowState); e != nil {
		t.Fatal(e)
	}
	if !lowFen.Valid || lowFen.Int64 != 3000 || lowDiscount.Int64 != 50 || priceFen.Int64 != 3000 || discount.Int64 != 50 || hlFlag.Int64 != 1 || lowAt.String != "2025-06-01" || lowState.String != "recorded_low" {
		t.Fatalf("stored snapshot=%v %v %v %v %v %q %q", lowFen, lowDiscount, priceFen, discount, hlFlag, lowAt.String, lowState.String)
	}

	key := strconv.FormatInt(gid, 10)
	detail, e := p.GroupDetail(ctx, key)
	if e != nil {
		t.Fatal(e)
	}
	detailGames := map[int64]map[string]any{}
	for _, g := range detail["games"].([]map[string]any) {
		detailGames[g["appid"].(int64)] = g
	}
	d220 := detailGames[220]
	if d220["historyLowFen"] != int64(3000) || d220["historyLowDiscount"] != int64(50) || d220["priceFen"] != int64(3000) ||
		d220["discount"] != int64(50) || d220["hlFlag"] != int64(1) || d220["historyLowAt"] != "2025-06-01" || d220["historyLowState"] != "recorded_low" {
		t.Fatalf("detail snapshot for 220=%v", d220)
	}

	// 清空本地价格与史低数据后，导入分组仍从分享快照展示史低（种子不依赖本地抓取）。
	for _, s := range []string{
		`DELETE FROM game_price_history`, `DELETE FROM game_current_prices`,
		`UPDATE games SET hl_flag=0, history_low_state=NULL WHERE appid=220`,
	} {
		if _, e = db.Exec(s); e != nil {
			t.Fatal(e)
		}
	}
	detail, e = p.GroupDetail(ctx, key)
	if e != nil {
		t.Fatal(e)
	}
	for _, g := range detail["games"].([]map[string]any) {
		if g["appid"].(int64) == 220 {
			if g["historyLowFen"] != int64(3000) || g["historyLowDiscount"] != int64(50) || g["priceFen"] != int64(3000) {
				t.Fatalf("snapshot lost after local price clear: %v", g)
			}
		}
	}

	// 再分享导入的分组：本地无价格时沿用快照中的史低信息。
	reshared, e := p.ShareGroup(ctx, key, "")
	if e != nil {
		t.Fatal(e)
	}
	again, e := parseGroupShare(reshared["payload"].(string))
	if e != nil {
		t.Fatal(e)
	}
	var g220Again *GroupShareGame
	for i := range again.Games {
		if again.Games[i].AppID == 220 {
			g220Again = &again.Games[i]
		}
	}
	if g220Again == nil {
		t.Fatalf("reshared payload missing 220: %+v", again.Games)
	}
	shareTestInt(t, "reshared historyLowFen", g220Again.HistoryLowFen, 3000)
	shareTestInt(t, "reshared historyLowDiscount", g220Again.HistoryLowDiscount, 50)
}

func signedSharePayload(t *testing.T, p *Pool, version int, games []GroupShareGame) string {
	t.Helper()
	ctx := context.Background()
	id, e := p.ensureIdentity(ctx)
	if e != nil {
		t.Fatal(e)
	}
	_, priv, e := p.shareKeyPair(id)
	if e != nil {
		t.Fatal(e)
	}
	body := groupShareBody{
		Format:  groupShareFormat,
		Version: version,
		Sharer: GroupShareSharer{
			ID: id.SharerID, Name: "旧版分享", PublicKey: id.PublicKey, Algorithm: "ed25519",
		},
		Group: GroupShareMeta{Name: "旧版分组", Kind: "custom", UpdatedAt: p.formatShareTime(p.now())},
		Games: games,
	}
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	sig := ed25519.Sign(priv, raw)
	payload, e := json.Marshal(GroupShare{groupShareBody: body, Signature: base64.RawURLEncoding.EncodeToString(sig)})
	if e != nil {
		t.Fatal(e)
	}
	return string(payload)
}

func TestParseGroupShareKeepsLegacyVersionAndValidatesPriceFields(t *testing.T) {
	p, _ := poolFixture(t)
	ctx := context.Background()
	seedGroupFixture(t, p)

	legacy := signedSharePayload(t, p, 1, []GroupShareGame{{AppID: 220, NameCn: "传送门 2"}, {AppID: 620}})
	preview, e := p.PreviewGroupImport(ctx, legacy)
	if e != nil {
		t.Fatalf("legacy v1 share rejected: %v", e)
	}
	if preview["gameCount"] != 2 || preview["lowCount"] != 0 || preview["newLowCount"] != 0 {
		t.Fatalf("legacy preview=%v", preview)
	}
	parsed, e := parseGroupShare(legacy)
	if e != nil || parsed.Version != 1 || parsed.Games[0].HistoryLowFen != nil {
		t.Fatalf("legacy parse=%+v err=%v", parsed, e)
	}

	badDiscount := int64(150)
	bad := signedSharePayload(t, p, groupShareVersion, []GroupShareGame{{AppID: 220, HistoryLowDiscount: &badDiscount}})
	if _, e := p.PreviewGroupImport(ctx, bad); e == nil || !strings.Contains(e.Error(), "史低折扣") {
		t.Fatalf("bad low discount not rejected: %v", e)
	}
	badFen := int64(-1)
	bad = signedSharePayload(t, p, groupShareVersion, []GroupShareGame{{AppID: 220, HistoryLowFen: &badFen}})
	if _, e := p.PreviewGroupImport(ctx, bad); e == nil || !strings.Contains(e.Error(), "史低价格") {
		t.Fatalf("bad low price not rejected: %v", e)
	}
	bad = signedSharePayload(t, p, groupShareVersion, []GroupShareGame{{AppID: 220, HistoryLowAt: "2025-13-40"}})
	if _, e := p.PreviewGroupImport(ctx, bad); e == nil || !strings.Contains(e.Error(), "史低时间") {
		t.Fatalf("bad low date not rejected: %v", e)
	}
	future := signedSharePayload(t, p, 3, []GroupShareGame{{AppID: 220}})
	if _, e := p.PreviewGroupImport(ctx, future); e == nil || !strings.Contains(e.Error(), "版本不受支持") {
		t.Fatalf("unsupported version not rejected: %v", e)
	}
}
