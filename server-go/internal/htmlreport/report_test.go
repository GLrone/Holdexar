package htmlreport

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	stmts := []string{
		`CREATE TABLE crawl_regions (code TEXT PRIMARY KEY, name TEXT, currency TEXT, enabled INTEGER, sort INTEGER)`,
		`CREATE TABLE fx_rates (currency_code TEXT PRIMARY KEY, rate_to_cny REAL)`,
		`CREATE TABLE catalog_removals (appid INTEGER PRIMARY KEY, reason TEXT)`,
		`CREATE TABLE games (
			appid INTEGER PRIMARY KEY, name TEXT, name_cn TEXT, name_en TEXT, type TEXT,
			positive_rate INTEGER, review_count INTEGER, hl_flag INTEGER, pp_flag INTEGER, pp_changed_at TEXT,
			family_sharing INTEGER, trading_cards INTEGER, hb_data TEXT, epic_date TEXT, xgp_tier TEXT,
			release_date TEXT, smart_score REAL, series_id TEXT, bundle_count INTEGER, header_image TEXT,
			is_imported INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE game_current_prices (
			appid INTEGER, region_code TEXT, currency TEXT, price INTEGER, discount_percent INTEGER,
			sub_id INTEGER, price_status TEXT, cny_fen INTEGER, discount_end_ts INTEGER, attempt_outcome TEXT
		)`,
		`CREATE TABLE bundles (
			bundle_id INTEGER PRIMARY KEY, name TEXT, must_purchase_as_set INTEGER, item_kind INTEGER,
			header_image TEXT, app_ids TEXT, diff_fen INTEGER, smart_score REAL
		)`,
		`CREATE TABLE bundle_region_prices (
			bundle_id INTEGER, region_code TEXT, currency TEXT, price INTEGER,
			discount_percent INTEGER, price_status TEXT, cny_fen INTEGER,
			bundle_base_discount INTEGER NOT NULL, app_ids TEXT
		)`,
		`INSERT INTO crawl_regions VALUES ('cn','中国','CNY',1,0),('ua','乌克兰','UAH',1,1),('us','美国','USD',0,2)`,
		`INSERT INTO fx_rates VALUES ('UAH',0.17),('USD',7.25)`,
		`INSERT INTO games VALUES
			(413150,'星露谷物语','星露谷物语','Stardew Valley','GAME',9800,600000,1,0,NULL,1,1,'','','','2016-02-26',95.0,'',0,'',0),
			(1245620,'艾尔登</script>法环','','ELDEN RING','GAME',9300,500000,0,0,NULL,1,0,'','','','2022-02-25',90.0,'',0,'',0),
			(999999,'已下架游戏','','Removed','GAME',8000,100,0,0,NULL,0,0,'','','','2020-01-01',10.0,'',0,'',0)`,
		`INSERT INTO catalog_removals VALUES (999999,'user')`,
		`INSERT INTO game_current_prices VALUES
			(413150,'CN','CNY',4800,20,1001,'ok',4800,0,'success'),
			(413150,'UA','UAH',14000,20,1002,'ok',2400,0,'success'),
			(413150,'US','USD',1499,20,1003,'ok',10868,0,'success'),
			(1245620,'CN','CNY',29800,0,2001,'ok',29800,0,'success'),
			(1245620,'UA','UAH',129900,0,2002,'ok',22000,0,'success')`,
		`INSERT INTO bundles VALUES (501,'独立神作包',1,1,'','[413150]',2400,88.0)`,
		`INSERT INTO bundle_region_prices VALUES
			(501,'CN','CNY',4800,25,'ok',4800,25,'[413150]'),
			(501,'UA','UAH',14000,25,'ok',2400,15,'["413150"]')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("建表/种子失败: %v", err)
		}
	}
	return db
}

func TestReportKeepsStoreSmartOrder(t *testing.T) {
	db := setupTestDB(t)
	for _, tc := range []struct {
		query string
		first int64
	}{
		{"UPDATE games SET smart_score=0.821", 1245620},
		{"UPDATE games SET smart_score=0.822 WHERE appid=413150", 413150},
		{"DELETE FROM game_current_prices WHERE appid=413150 AND region_code='CN'", 1245620},
	} {
		if _, err := db.Exec(tc.query); err != nil {
			t.Fatal(err)
		}
		rows, _, err := loadGames(context.Background(), db, map[string]bool{"cn": true, "ua": true}, nil, Options{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || rows[0].ID != tc.first {
			t.Fatalf("%s: want two games with %d first, got %+v", tc.query, tc.first, rows)
		}
	}
}

func TestCreateAndListHTMLReport(t *testing.T) {
	db := setupTestDB(t)
	dir := t.TempDir()

	res, err := Create(context.Background(), db, dir, Options{
		Title:          "我的分享报告 __REPORT_JS__",
		Userscript:     "// ==UserScript==\n// @version 1.4.3\n// ==/UserScript==\nconst tag = '</script>';",
		IncludeBundles: true,
		ExcludeDlc:     true,
		Top100:         []int64{1245620, 413150},
	})
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	if res.GameCount != 2 || res.BundleCount != 1 || res.RegionCount != 2 {
		t.Fatalf("统计异常: %+v", res)
	}

	entries, err := os.ReadDir(ExportDir(dir))
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".html") {
		t.Fatalf("导出目录应仅包含一个 HTML：%v, %v", entries, err)
	}
	raw, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatalf("读取报告失败: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, `id="holdexar-helper-userscript" type="text/plain">// ==UserScript==`) || !strings.Contains(text, `const tag = '<\/script>';`) || !strings.Contains(text, `id="installHelperBtn"`) {
		t.Fatal("内嵌助手或安装按钮缺失")
	}
	if !strings.Contains(text, "<title>我的分享报告 __REPORT_JS__</title>") || strings.Contains(text, "__REPORT_TITLE__") {
		t.Fatalf("报告标题替换不完整")
	}
	if strings.Contains(text, "艾尔登</script>法环") {
		t.Fatalf("未对内联 JSON 的 </script> 转义")
	}
	if !strings.Contains(text, `\u003c/script\u003e`) {
		t.Fatalf("期望 JSON 中包含安全转义的 script 标签")
	}
	if strings.Contains(text, "已下架游戏") {
		t.Fatalf("已下架游戏不应出现在导出报告中")
	}
	if strings.Contains(text, "设为主号") {
		t.Fatalf("账号主号应由拖动排序首项决定，不应出现设为主号按钮")
	}
	if !strings.Contains(text, `"dr":50`) {
		t.Fatalf("期望包含星露谷物语 50%% 折价比例")
	}
	for _, fragment := range []string{
		`"top100":[1245620,413150]`, `"ua":[2400,`, `,0,1002,14000]`, `"sub":true`,
		"STEAM_DATA_INIT", "STEAM_DATA_UPDATE", "FAVORITES_QUERY", "FAVORITES_UPDATE", "FAVORITES_RESPONSE",
		"STEAM_API_FETCH", "STEAM_API_RESPONSE", "API_KEY_INVALID", "AUTO_SYNC_USERDATA_REQUEST", "AUTO_SYNC_USERDATA_RESPONSE",
		"STEAM_FETCH_TOP100", "STEAM_TOP100_RESPONSE", "STEAMPY_REQUEST", "STEAMPY_RESPONSE", "STEAMCICI_RESPONSE",
		"EPIC_PRICE_REQUEST", "EPIC_PRICE_RESPONSE", "STEAM_ADD_TO_CART_REQUEST", "STEAM_ADD_TO_CART_RESPONSE",
		"LOAD_PACKAGE_DATA", "SAVE_PACKAGE_DATA", "PACKAGE_DATA_LOADED", "STEAM_FAMILY_GROUP_UPDATED", "STEAM_FAMILY_REFRESH_REQUEST",
		"friend-row role-primary", "friend-role primary", "friend-role family", "sync-modal-btn self", "sync-modal-btn family", "sync-family-btn",
		"thirdparty-section", "epic-price-section", "gifting-popup-section",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("导出缺少 %s", fragment)
		}
	}

	items := List(dir)
	if len(items) != 1 || items[0].Name != res.Name {
		t.Fatalf("List 结果异常: %+v", items)
	}

	resDisc, err := Create(context.Background(), db, dir, Options{
		OnlyDiscounted: true,
		IncludeBundles: false,
	})
	if err != nil {
		t.Fatalf("OnlyDiscounted Create 失败: %v", err)
	}
	if resDisc.GameCount != 1 || resDisc.BundleCount != 0 {
		t.Fatalf("仅打折/不含捆绑包统计异常: %+v", resDisc)
	}
}

func TestExportBundleMembersOutsideGameList(t *testing.T) {
	db := setupTestDB(t)
	if _, err := db.Exec(`
		UPDATE bundles SET must_purchase_as_set = 0, item_kind = 0 WHERE bundle_id = 501;
		UPDATE games SET type = 'DLC', header_image = 'https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/1245620/art/header.jpg' WHERE appid = 1245620;
		UPDATE bundle_region_prices SET app_ids = '[413150,"1245620",1245620]' WHERE region_code = 'UA';
		INSERT INTO bundle_region_prices VALUES (501,'US','USD',1999,0,'ok',14500,0,'[999999]');
	`); err != nil {
		t.Fatal(err)
	}
	res, err := Create(context.Background(), db, t.TempDir(), Options{
		IncludeBundles: true, ExcludeDlc: true, OnlyDiscounted: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	_, tail, found := strings.Cut(string(raw), `id="holdexar-report-data" type="application/json">`)
	if !found {
		t.Fatal("missing inline report data")
	}
	body, _, _ := strings.Cut(tail, "</script>")
	var data reportPayload
	if err := json.Unmarshal([]byte(body), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Games) != 1 || data.Games[0].ID != 413150 || len(data.BundleGames) != 1 || data.BundleGames[0].ID != 1245620 || !strings.HasSuffix(data.BundleGames[0].HeaderImage, "/art/header.jpg") {
		t.Fatalf("unexpected game and member projections: %+v %+v", data.Games, data.BundleGames)
	}
	b := data.Bundles[0]
	if len(b.AppIDs) != 2 || b.AppIDs[1] != 1245620 || len(b.Prices) != 2 {
		t.Fatalf("unexpected bundle projection: %+v", b)
	}
	if ua := b.Prices["ua"]; ua.BaseDiscount != 15 || ua.Currency != "UAH" || len(ua.AppIDs) != 3 ||
		len(b.Prices["cn"].AppIDs) != 1 || data.BundleGames[0].Prices["ua"][4] != float64(129900) {
		t.Fatalf("unexpected region and member prices: %+v %+v", b.Prices, data.BundleGames)
	}
}

func TestSafeReportPath(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"", "../a.html", "a/b.html", `a\b.html`, "a:b.html", "CON.html", "a.hxexport", ".html"} {
		if _, err := SafeReportPath(dir, bad); err == nil {
			t.Fatalf("非法路径 %q 未被拦截", bad)
		}
	}
	for _, good := range []string{"holdexar-report-20261214-120000.html", "2026 夏促比价报告.html", "夏促_v2.html"} {
		if _, err := SafeReportPath(dir, good); err != nil {
			t.Fatalf("合法路径 %q 被误拒: %v", good, err)
		}
	}
}

func TestCustomFileNameAndTitleFallback(t *testing.T) {
	db := setupTestDB(t)
	dir := t.TempDir()

	res1, err := Create(context.Background(), db, dir, Options{
		FileName: "2026 夏促比价",
		Title:    "页面标题",
	})
	if err != nil {
		t.Fatalf("Create with FileName failed: %v", err)
	}
	if res1.Name != "2026 夏促比价.html" {
		t.Fatalf("expected custom filename, got %q", res1.Name)
	}

	res2, err := Create(context.Background(), db, dir, Options{
		FileName: "2026 夏促比价.html",
	})
	if err != nil {
		t.Fatalf("duplicate Create failed: %v", err)
	}
	if res2.Name != "2026 夏促比价-1.html" {
		t.Fatalf("expected dedup filename, got %q", res2.Name)
	}

	res3, err := Create(context.Background(), db, dir, Options{
		Title: "冬促推荐清单",
	})
	if err != nil {
		t.Fatalf("Create with Title fallback failed: %v", err)
	}
	if res3.Name != "冬促推荐清单.html" {
		t.Fatalf("expected title fallback filename, got %q", res3.Name)
	}
}
