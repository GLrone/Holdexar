package games

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const testSchema = `
CREATE TABLE games (
  appid INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  name_cn TEXT,
  name_en TEXT,
  history_low_state TEXT,
  type TEXT,
  header_image TEXT,
  store_url TEXT,
  chinese_support TEXT,
  family_sharing INTEGER NOT NULL DEFAULT 0,
  trading_cards INTEGER NOT NULL DEFAULT 0,
  xgp_tier TEXT,
  is_epic INTEGER NOT NULL DEFAULT 0,
  epic_date TEXT,
  is_hb INTEGER NOT NULL DEFAULT 0,
  hb_data TEXT,
  bundle_count INTEGER,
  series_id TEXT,
  hl_flag INTEGER NOT NULL DEFAULT 0,
  pp_flag INTEGER NOT NULL DEFAULT 0,
  pp_changed_at TEXT,
  min_cny_fen INTEGER,
  diff_fen INTEGER NOT NULL DEFAULT 0,
  smart_score REAL,
  is_adult INTEGER NOT NULL DEFAULT 0,
  is_visual_novel INTEGER NOT NULL DEFAULT 0,
  release_date TEXT,
  removed_at TEXT,
  free_kind TEXT,
  promo_end_at INTEGER,
  developers TEXT,
  publishers TEXT,
  positive_rate INTEGER,
  positive_reviews INTEGER NOT NULL DEFAULT 0,
  review_count INTEGER NOT NULL DEFAULT 0,
  metacritic_score INTEGER,
  metacritic_url TEXT,
  metacritic_user_score INTEGER,
  metacritic_user_verdict TEXT,
  metacritic_user_url TEXT,
  opencritic_score INTEGER,
  opencritic_verdict TEXT,
  opencritic_url TEXT,
  ratings_updated_at TEXT,
  view_count INTEGER NOT NULL DEFAULT 0,
  created_at TEXT,
  updated_at TEXT,
  is_imported INTEGER NOT NULL DEFAULT 0,
  imported_source TEXT NOT NULL DEFAULT '',
  imported_at TEXT
);
CREATE TABLE game_current_prices (
  appid INTEGER NOT NULL,
  region_code TEXT NOT NULL,
  currency TEXT,
  price INTEGER,
  original_price INTEGER,
  discount_percent INTEGER NOT NULL DEFAULT 0,
  sub_id INTEGER,
  price_status TEXT NOT NULL DEFAULT 'ok',
  fail_count INTEGER NOT NULL DEFAULT 0,
  cny_fen INTEGER,
  discount_end_ts INTEGER,
  attempt_outcome TEXT,
  steam_answer TEXT,
  last_success_at TEXT,
  updated_at TEXT,
  PRIMARY KEY (appid, region_code)
);
CREATE TABLE catalog_removals (appid INTEGER PRIMARY KEY, reason TEXT, removed_at TEXT);
CREATE VIRTUAL TABLE games_name_fts USING fts5(appid UNINDEXED, name_bi);
CREATE TABLE game_aliases (appid INTEGER PRIMARY KEY, aliases TEXT);
CREATE TABLE bundles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  bundle_id INTEGER NOT NULL UNIQUE,
  name TEXT NOT NULL,
  must_purchase_as_set INTEGER NOT NULL DEFAULT -1,
  item_kind INTEGER NOT NULL DEFAULT -1,
  header_image TEXT,
  min_cny_fen INTEGER,
  diff_fen INTEGER NOT NULL DEFAULT 0,
  url TEXT,
  app_ids TEXT
);
CREATE TABLE bundle_region_prices (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  bundle_id INTEGER NOT NULL,
  region_code TEXT NOT NULL,
  currency TEXT,
  price INTEGER,
  original_price INTEGER,
  discount_percent INTEGER NOT NULL DEFAULT 0,
  bundle_base_discount INTEGER NOT NULL DEFAULT 0,
  price_status TEXT NOT NULL DEFAULT 'ok',
  cny_fen INTEGER,
  discount_end_ts INTEGER,
  app_ids TEXT,
  crawled_at TEXT
);
CREATE TABLE game_tags (appid INTEGER NOT NULL, tagid INTEGER NOT NULL, weight INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (appid, tagid)) WITHOUT ROWID;
CREATE TABLE tags (tagid INTEGER PRIMARY KEY, name_zh TEXT, name_en TEXT, updated_at TEXT);
CREATE TABLE game_price_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  appid INTEGER NOT NULL,
  region_code TEXT NOT NULL,
  currency TEXT,
  price INTEGER,
  original_price INTEGER,
  discount_percent INTEGER NOT NULL DEFAULT 0,
  sub_id INTEGER,
  is_gold INTEGER NOT NULL DEFAULT 0,
  version_suffix TEXT,
  price_status TEXT NOT NULL DEFAULT 'ok',
  cny_fen INTEGER,
  snapshot_at TEXT
);
CREATE TABLE crawl_regions (
  code TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  currency TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  sort INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT
);
CREATE TABLE fx_rates (currency_code TEXT PRIMARY KEY, rate_to_cny REAL NOT NULL DEFAULT 1.0, fetched_at TEXT);
CREATE TABLE crawl_jobs (id INTEGER PRIMARY KEY, status TEXT, cycle_id INTEGER, stats_json TEXT);
CREATE TABLE price_cycles (id INTEGER PRIMARY KEY, status TEXT);
CREATE TABLE monitor_sources (target_type TEXT NOT NULL, target_id TEXT NOT NULL, source TEXT NOT NULL, active INTEGER NOT NULL DEFAULT 1);
CREATE TABLE wishlist_items (appid INTEGER NOT NULL, wishlisted INTEGER NOT NULL DEFAULT 0, active INTEGER NOT NULL DEFAULT 1);
`

func newTestHandler(t *testing.T) (*httptest.Server, *sql.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	for _, stmt := range []string{testSchema} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
	}
	seed(t, db)

	mux := http.NewServeMux()
	Register(mux, db, nil, Options{})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, db
}

func seed(t *testing.T, db *sql.DB) {
	t.Helper()
	ins := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("种子写入失败: %v", err)
		}
	}
	ins(`INSERT INTO games (appid, name, name_en, type, release_date, positive_rate, positive_reviews,
		review_count, hl_flag, min_cny_fen, diff_fen, updated_at) VALUES
		(900001, '只狼：影逝二度', 'Sekiro: Shadows Die Twice', 'GAME', '2019-03-22', 9600, 450000, 500000, 2, 43000, 16700, '2026-10-30 10:00:00'),
		(900002, 'Hollow Knight', '空洞骑士', 'GAME', '2017-02-24', 9700, 300000, 320000, 0, NULL, 0, '2026-10-30 10:00:00'),
		(900003, '星露谷物语', 'Stardew Valley', 'GAME', '2016-02-26', 9800, 220000, 250000, 0, 2918, 1882, '2026-10-30 10:00:00'),
		(900004, '只狼外传', NULL, 'GAME', '2020-01-01', 8000, 1000, 1200, 0, NULL, 0, '2026-10-30 10:00:00')`)

	ins(`INSERT INTO game_current_prices (appid, region_code, currency, price, discount_percent,
		price_status, cny_fen, attempt_outcome, last_success_at, updated_at) VALUES
		(900001, 'CN', 'CNY', 26800, 0, 'ok', 26800, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00'),
		(900001, 'US', 'USD', 5999, 0, 'ok', 43493, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00'),
		(900002, 'CN', 'CNY', 4800, 0, 'ok', 4800, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00'),
		(900003, 'CN', 'CNY', 4800, 0, 'ok', 4800, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00'),
		(900003, 'JP', 'JPY', 60800, 0, 'ok', NULL, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00'),
		(900003, 'US', 'USD', NULL, 0, 'missing', NULL, 'failed', NULL, '2026-10-30 09:00:00'),
		(900004, 'CN', 'CNY', 19800, 0, 'ok', 19800, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00')`)

	ins(`INSERT INTO catalog_removals (appid, reason) VALUES (900004, 'user')`)

	ins(`INSERT INTO games_name_fts (appid, name_bi) SELECT appid, name_bigram(name, name_en) FROM games`)

	ins(`INSERT INTO crawl_regions (code, name, currency, enabled, sort) VALUES
		('cn', '中国', 'CNY', 1, 0), ('us', '美国', 'USD', 1, 1), ('jp', '日本', 'JPY', 1, 2)`)
	ins(`INSERT INTO fx_rates (currency_code, rate_to_cny) VALUES ('JPY', 0.048), ('USD', 7.25)`)

	ins(`INSERT INTO game_tags (appid, tagid, weight) VALUES
		(900003, 100, 500), (900003, 200, 300), (900003, 300, 100)`)
	ins(`INSERT INTO tags (tagid, name_zh, name_en) VALUES
		(100, '动作', 'Action'), (200, NULL, 'Souls-like'), (300, NULL, NULL)`)

	ins(`INSERT INTO game_price_history (appid, region_code, version_suffix, is_gold, sub_id) VALUES
		(900003, 'cn', '标准版', 0, 1), (900003, 'cn', '黄金版', 1, 2), (900003, 'us', '标准版', 0, 1)`)

	ins(`INSERT INTO bundles (bundle_id, name, must_purchase_as_set, item_kind, min_cny_fen, diff_fen, app_ids)
		VALUES (501, '星露Bundle', 1, 0, 3800, 200, '[900003]')`)
	ins(`INSERT INTO bundle_region_prices (bundle_id, region_code, currency, price, cny_fen) VALUES
		(501, 'CN', 'CNY', 4000, 4000), (501, 'US', 'USD', 3800, 3800)`)
}

func getJSON(t *testing.T, srv *httptest.Server, path string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatalf("请求失败 %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("响应读取失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("响应解析失败 %s: %v", body, err)
	}
	return resp.StatusCode, m
}

func TestSearchCatalogFTS(t *testing.T) {
	_, db := newTestHandler(t)
	ctx := context.Background()

	for _, tc := range []struct {
		term  string
		appid int64
	}{
		{"只狼", 900001},
		{"影逝二度", 900001},
		{"sekiro", 900001},
		{"hollow", 900002},
		{"星露", 900003},
		{"stardew", 900003},
	} {
		out, err := SearchCatalog(ctx, db, tc.term, 5)
		if err != nil {
			t.Fatalf("检索 %q 失败: %v", tc.term, err)
		}
		if len(out) != 1 || out[0]["appid"].(int64) != tc.appid {
			t.Fatalf("检索 %q 命中异常: %v", tc.term, out)
		}
	}
}

func TestSearchCatalogLikeFallback(t *testing.T) {
	_, db := newTestHandler(t)
	ctx := context.Background()

	out, err := SearchCatalog(ctx, db, "狼", 5)
	if err != nil {
		t.Fatalf("检索单字失败: %v", err)
	}
	if len(out) != 1 || out[0]["appid"].(int64) != 900001 {
		t.Fatalf("LIKE 兜底命中异常: %v", out)
	}

	out, err = SearchCatalog(ctx, db, "！！！", 5)
	if err != nil {
		t.Fatalf("纯标点检索失败: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("纯标点应无命中: %v", out)
	}

	if out, _ = SearchCatalog(ctx, db, "只狼", 0); len(out) != 0 {
		t.Fatalf("limit=0 应返回空: %v", out)
	}
}

func TestSearchCatalogShape(t *testing.T) {
	_, db := newTestHandler(t)
	ctx := context.Background()
	out, err := SearchCatalog(ctx, db, "只狼", 5)
	if err != nil || len(out) != 1 {
		t.Fatalf("检索失败: %v %v", out, err)
	}
	row := out[0]
	base, ok := row["basePriceFen"].(*int64)
	if !ok || base == nil || *base != 26800 {
		t.Fatalf("basePriceFen 应为 cny_fen 26800: %v", row["basePriceFen"])
	}
	rate, ok := row["positiveRate"].(*pyFloat)
	if !ok || rate == nil || *rate != 96.0 {
		t.Fatalf("positiveRate 应为 0-1 口径 96: %v", row["positiveRate"])
	}
	if row["discount"].(int64) != 0 || row["reviewCount"].(int64) != 500000 {
		t.Fatalf("discount/reviewCount 异常: %v", row)
	}
	if _, ok := row["nameEn"]; !ok {
		t.Fatal("nameEn 键必须存在")
	}
}

func TestListDefault(t *testing.T) {
	srv, _ := newTestHandler(t)
	status, body := getJSON(t, srv, "/api/v1/games")
	if status != 200 {
		t.Fatalf("状态码 %d: %v", status, body)
	}
	if body["total"].(float64) != 3 || body["hasMore"].(bool) != false {
		t.Fatalf("total/hasMore 异常: %v", body)
	}
	if body["nextCursor"] != nil {
		t.Fatalf("无更多时 nextCursor 应为 null: %v", body["nextCursor"])
	}
	items, ok := body["items"].([]any)
	if !ok || len(items) != 3 {
		t.Fatalf("items 异常: %v", body["items"])
	}
	wantOrder := []float64{900001, 900003, 900002}
	for i, it := range items {
		if it.(map[string]any)["appid"].(float64) != wantOrder[i] {
			t.Fatalf("排序第 %d 位应为 %v: %v", i, wantOrder[i], it)
		}
	}

	first := items[0].(map[string]any)
	if first["basePriceFen"].(float64) != 26800 || first["savingsFen"].(float64) != 16700 {
		t.Fatalf("首项价格字段异常: %v", first)
	}
	if first["discountLabel"].(string) != "" {
		t.Fatalf("无折扣时 discountLabel 应为空串: %v", first["discountLabel"])
	}
	matrix, ok := first["priceMatrix"].(map[string]any)
	if !ok {
		t.Fatalf("priceMatrix 缺失: %v", first)
	}
	cn, ok := matrix["CN"].([]any)
	if !ok || len(cn) != 5 || cn[0].(string) != "¥268.00" || cn[1].(float64) != 26800 ||
		cn[2].(float64) != 26800 || cn[3].(float64) != 0 || cn[4].(bool) != false {
		t.Fatalf("CN 矩阵元组异常: %v", cn)
	}
	if _, ok := matrix["US"].([]any); !ok {
		t.Fatalf("US 矩阵缺失: %v", matrix)
	}
	unavail, ok := first["unavailableRegions"].([]any)
	if !ok || len(unavail) != 0 {
		t.Fatalf("unavailableRegions 应为空数组: %v", first["unavailableRegions"])
	}
	pd, ok := first["priceData"].(map[string]any)
	if !ok {
		t.Fatalf("priceData 缺失: %v", first)
	}
	cov, ok := pd["coverage"].(map[string]any)
	if !ok {
		t.Fatalf("coverage 缺失: %v", pd)
	}
	if cov["expectedUnits"].(float64) != 3 || cov["success"].(float64) != 2 ||
		cov["notAttempted"].(float64) != 1 || cov["coverage"].(float64) != 0.6667 {
		t.Fatalf("覆盖数值异常: %v", cov)
	}
	if pd["observedAt"].(string) != "2026-10-30T09:00:00" {
		t.Fatalf("observedAt 应为 isoformat 形态: %v", pd["observedAt"])
	}
	third := items[2].(map[string]any)
	pd3 := third["priceData"].(map[string]any)
	if _, ok := pd3["coverage"]; !ok {
		t.Fatal("coverage 键必须存在（启用区非空时为数值对象）")
	}
	if _, ok := pd3["regions"]; !ok {
		t.Fatal("priceData.regions 键必须存在")
	}
}

func TestListPagination(t *testing.T) {
	srv, _ := newTestHandler(t)
	status, p1 := getJSON(t, srv, "/api/v1/games?limit=2")
	if status != 200 || p1["hasMore"].(bool) != true {
		t.Fatalf("第一页 hasMore 异常: %v", p1)
	}
	cursor, ok := p1["nextCursor"].(string)
	if !ok || cursor == "" {
		t.Fatalf("第一页应有游标: %v", p1["nextCursor"])
	}
	raw, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil || string(raw) != `{"offset": 2}` {
		t.Fatalf("游标 JSON 序列化格式不符合预期: %s (%v)", raw, err)
	}

	status, p2 := getJSON(t, srv, "/api/v1/games?limit=2&after="+cursor)
	if status != 200 {
		t.Fatalf("第二页状态码 %d", status)
	}
	items, ok := p2["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("第二页应剩 1 条: %v", p2["items"])
	}
	if p2["hasMore"].(bool) != false || p2["nextCursor"] != nil {
		t.Fatalf("第二页应为末页: hasMore=%v nextCursor=%v", p2["hasMore"], p2["nextCursor"])
	}
	if items[0].(map[string]any)["appid"].(float64) != 900002 {
		t.Fatalf("第二页应为排序末位: %v", items[0])
	}

	_, p3 := getJSON(t, srv, "/api/v1/games?limit=2&after=%21%21%21")
	if p3["total"].(float64) != 3 {
		t.Fatalf("坏游标应从 0 起: %v", p3)
	}
}

func TestListQ(t *testing.T) {
	srv, _ := newTestHandler(t)
	_, body := getJSON(t, srv, "/api/v1/games?q=Sekiro")
	items := body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["appid"].(float64) != 900001 {
		t.Fatalf("q=Sekiro 应只命中 900001: %v", items)
	}
	_, body = getJSON(t, srv, "/api/v1/games?removed=true")
	items = body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["appid"].(float64) != 900004 {
		t.Fatalf("removed=true 应只出已移除款: %v", items)
	}
}

func TestListSearchUsesIndexAndKeepsExactAndMetadataFallbacks(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`INSERT INTO games_name_fts(appid,name_bi) VALUES (900002,'indexalias');
		UPDATE games SET developers='Fixture Studio' WHERE appid=900001`); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]float64{
		"indexalias": 900002, "900003": 900003, "Souls-like": 900003, "Fixture+Studio": 900001, "%22": 0,
	} {
		status, body := getJSON(t, srv, "/api/v1/games?q="+query)
		items, _ := body["items"].([]any)
		if status != http.StatusOK || (want == 0 && len(items) != 0) ||
			(want != 0 && (len(items) != 1 || items[0].(map[string]any)["appid"] != want)) {
			t.Errorf("q=%s: status=%d, items=%v", query, status, items)
		}
	}
}

func TestListPriceDataIncludesUnsettledJobTargets(t *testing.T) {
	srv, db := newTestHandler(t)
	const target = `{"targets":{"appids":[900001],"regions":["CN","US"]},"targetStartedAt":"2026-10-30T09:30:00"}`
	if _, err := db.Exec(`INSERT INTO crawl_jobs(id,status,stats_json) VALUES (7,'failed',?);
		UPDATE game_current_prices SET updated_at='2026-10-30 10:00:00' WHERE appid=900001 AND region_code='CN'`, target); err != nil {
		t.Fatal(err)
	}
	status, body := getJSON(t, srv, "/api/v1/games?q=900001")
	if status != http.StatusOK || body["total"] != float64(1) {
		t.Fatalf("status=%d: %v", status, body)
	}
	item := body["items"].([]any)[0].(map[string]any)
	regions := item["priceData"].(map[string]any)["regions"].(map[string]any)
	if regions["US"].(map[string]any)["pending"] != true || regions["CN"].(map[string]any)["pending"] != false {
		t.Fatalf("wrong repair targets: %v", regions)
	}
}

func TestListPendingWithLargeSkipHistory(t *testing.T) {
	srv, db := newTestHandler(t)
	history := `{"targetStartedAt":"2026-10-30T09:30:00","skipUnits":[` +
		strings.Repeat(`"12345:HK",`, 50000) + `"900001:CN","900001:US"]}`
	if _, err := db.Exec(`INSERT INTO crawl_jobs(id,status,stats_json) VALUES
		(7,'failed','{"targetStartedAt":"2026-10-30T09:15:00","targets":{"appids":[900001],"regions":["CN","US"]}}'),
		(8,'done',?),
		(9,'interrupted','{"targetStartedAt":"2026-10-30T09:45:00","targets":{"tasks":[{"region":"us","appids":["900001"]}]}}')`, history); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/games?sort=smart&limit=40", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var page struct {
		Items []struct {
			AppID     int64
			PriceData struct {
				Regions map[string]struct{ Pending bool }
			}
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	for _, item := range page.Items {
		if item.AppID == 900001 {
			cn, ok := item.PriceData.Regions["CN"]
			if !ok || cn.Pending || !item.PriceData.Regions["US"].Pending {
				t.Fatalf("wrong pending prices: %+v", item.PriceData)
			}
			return
		}
	}
	t.Fatalf("game missing, status=%d", resp.StatusCode)
}

func TestDetailLinkedBundlesSkipMalformedAndNonMembers(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`INSERT INTO bundles(bundle_id,name,diff_fen,app_ids) VALUES
		(502,'Numeric match',300,'[900003.0,900003]'),(503,'Invalid JSON',400,'[900003,'),
		(504,'String match',500,'["900003"]'),(505,'Object match',600,'{"app":900003}'),
		(506,'Longer AppID',700,'[1900003]'),(507,'Exponent match',350,'[9.00003e5]')`); err != nil {
		t.Fatal(err)
	}
	status, body := getJSON(t, srv, "/api/v1/games/900003")
	items, _ := body["linkedBundles"].([]any)
	if status != http.StatusOK || len(items) != 3 || items[0].(map[string]any)["bundleId"] != float64(507) ||
		items[1].(map[string]any)["bundleId"] != float64(502) || items[2].(map[string]any)["bundleId"] != float64(501) {
		t.Fatalf("status=%d, bundles=%v", status, items)
	}
}

func TestListParamValidation(t *testing.T) {
	srv, _ := newTestHandler(t)
	longQ := strings.Repeat("x", 201)
	queries := []string{
		"limit=0",
		"limit=101",
		"limit=99999999999999999999",
		"limit=abc",
		"limit=",
		"minPrice=abc",
		"toleranceFen=-1",
		"minRating=101",
		"flag=bogus",
		"giftSender=abc",
		"diffType=bad",
		"onlyDiscounted=maybe",
		"hideOwned=maybe",
		"q=" + longQ,
		"region=abcdefg",
		"q=" + longQ + "&region=abcdefg&onlyDiscounted=maybe&toleranceFen=-1",
	}
	for _, query := range queries {
		status, body := getJSON(t, srv, "/api/v1/games?"+query)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("?%s 应 422: %d %v", query, status, body)
		}
		if detail, ok := body["detail"].(string); !ok || detail == "" {
			t.Fatalf("?%s detail 应为非空字符串: %v", query, body)
		}
	}

	resp, err := http.Get(srv.URL + "/api/v1/games?limit=0")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("422 响应应为 JSON: %v %q", err, raw)
	}
	if detail, ok := parsed["detail"].(string); resp.StatusCode != http.StatusUnprocessableEntity || !ok || detail == "" {
		t.Fatalf("422 形状不符: %s %q", resp.Status, raw)
	}
}

func TestListParamLaxAccepted(t *testing.T) {
	srv, _ := newTestHandler(t)
	for _, query := range []string{
		"limit=%205", "limit=1_0", "limit=5.0", "limit=%2B5", "limit=40",
		"onlyDiscounted=ON", "onlyDiscounted=yes", "onlyDiscounted=Y", "onlyDiscounted=1",
		"isLowest=0", "removed=OFF",
	} {
		status, body := getJSON(t, srv, "/api/v1/games?"+query)
		if status != http.StatusOK {
			t.Fatalf("?%s 应 200: %d %v", query, status, body)
		}
	}
}

func TestDetail(t *testing.T) {
	srv, _ := newTestHandler(t)
	status, d := getJSON(t, srv, "/api/v1/games/900003")
	if status != 200 {
		t.Fatalf("状态码 %d: %v", status, d)
	}
	if d["name"].(string) != "星露谷物语" || d["type"].(string) != "GAME" {
		t.Fatalf("基础字段异常: %v", d)
	}
	matrix := d["priceMatrix"].(map[string]any)
	jp, ok := matrix["JP"].([]any)
	if !ok || len(jp) != 4 || jp[0].(string) != "¥608" || jp[1].(float64) != 2918 ||
		jp[2].(float64) != 60800 || jp[3].(float64) != 0 {
		t.Fatalf("JP 矩阵（0 位小数币种 + 汇率折算）异常: %v", jp)
	}
	if _, ok := matrix["US"]; ok {
		t.Fatalf("missing 区不得进矩阵: %v", matrix)
	}
	unavail := d["unavailableRegions"].([]any)
	if len(unavail) != 1 || unavail[0].(string) != "US" {
		t.Fatalf("unavailableRegions 应为 [US]: %v", unavail)
	}
	if d["cnPriceCents"].(float64) != 4800 || d["cnCnyFen"].(float64) != 4800 {
		t.Fatalf("国区字段异常: %v", d)
	}
	if d["lowestCnyFen"].(float64) != 2918 || d["lowestRegionCode"].(string) != "jp" {
		t.Fatalf("最低区应为 jp: %v %v", d["lowestCnyFen"], d["lowestRegionCode"])
	}
	if d["savingsFen"].(float64) != 1882 || d["storeDataMissing"].(bool) != false {
		t.Fatalf("savingsFen/storeDataMissing 异常: %v", d)
	}

	tags := d["tags"].([]any)
	if len(tags) != 2 {
		t.Fatalf("应只留有名字的标签: %v", tags)
	}
	t0 := tags[0].(map[string]any)
	if t0["tagid"].(float64) != 100 || t0["name"].(string) != "动作" || t0["nameEn"].(string) != "Action" {
		t.Fatalf("标签 100 异常: %v", t0)
	}
	t1 := tags[1].(map[string]any)
	if t1["tagid"].(float64) != 200 || t1["name"] != nil || t1["nameEn"].(string) != "Souls-like" {
		t.Fatalf("标签 200（中文名缺失）异常: %v", t1)
	}

	versions := d["versions"].([]any)
	if len(versions) != 2 {
		t.Fatalf("版本应去重为 2: %v", versions)
	}
	goldSeen := false
	for _, v := range versions {
		vm := v.(map[string]any)
		if vm["suffix"].(string) == "黄金版" {
			goldSeen = vm["isGold"].(bool) && vm["subId"].(float64) == 2
		}
	}
	if !goldSeen {
		t.Fatalf("黄金版版本行异常: %v", versions)
	}

	bundles := d["linkedBundles"].([]any)
	if len(bundles) != 1 {
		t.Fatalf("关联捆绑包异常: %v", bundles)
	}
	b := bundles[0].(map[string]any)
	if b["bundleId"].(float64) != 501 || b["priceCny"].(float64) != 4000 ||
		b["lowestPriceFen"].(float64) != 3800 || b["lowestRegion"].(string) != "us" ||
		b["itemKind"].(float64) != 0 || b["mustPurchaseAsSet"].(float64) != 1 ||
		b["url"].(string) != "https://store.steampowered.com/bundle/501/" {
		t.Fatalf("捆绑包字段异常: %v", b)
	}
}

func TestDetailExcludesAddOnsFromVersions(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		CREATE TABLE game_sub_catalog (appid INTEGER, sub_id INTEGER, edition_key TEXT, edition_label TEXT, region_variant TEXT, is_gold INTEGER, is_upgrade INTEGER);
		INSERT INTO game_sub_catalog VALUES (900003, 3, 'addon', 'Deluxe Kit', NULL, 0, 1);
		INSERT INTO game_price_history (appid, region_code, version_suffix, is_gold, sub_id) VALUES (900003, 'CN', 'Deluxe Kit', 0, 3);
	`); err != nil {
		t.Fatal(err)
	}
	status, d := getJSON(t, srv, "/api/v1/games/900003")
	if status != 200 || len(d["versions"].([]any)) != 2 {
		t.Fatalf("status=%d versions=%v", status, d["versions"])
	}
}

func TestDetailNotFound(t *testing.T) {
	srv, _ := newTestHandler(t)
	status, d := getJSON(t, srv, "/api/v1/games/424242")
	if status != 404 {
		t.Fatalf("状态码 %d", status)
	}
	if d["detail"] != "游戏不存在" {
		t.Fatalf("404 文案不符: %v", d)
	}
}

func TestRankingFiltersBeforeLimit(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		INSERT INTO game_tags(appid,tagid,weight) VALUES(900001,100,400),(900002,200,300);
		UPDATE games SET release_date='2999-01-01' WHERE appid=900002;
		UPDATE games SET review_count = CASE appid WHEN 900001 THEN 4999 WHEN 900002 THEN 5001 ELSE 5000 END,
			family_sharing = (appid != 900001), trading_cards = (appid != 900002);
		UPDATE game_current_prices SET discount_percent = CASE WHEN appid=900003 THEN 75 ELSE 50 END WHERE region_code='CN';
		INSERT INTO game_current_prices(appid,region_code,currency,price,price_status,cny_fen)
		VALUES(900002,'UA','UAH',20000,'ok',2900),(900003,'UA','UAH',15000,'ok',1999)`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query        string
		total, first float64
	}{
		{"tag=100,200&tagMode=any&sort=reviews", 3, 900002},
		{"tag=100,200,100&tagMode=all", 1, 900003},
		{"minReviews=5000&maxReviews=5000&minRating=98&minDiscount=75", 1, 900003},
		{"onlyFamilySharing=true&onlyTradingCards=true", 1, 900003},
		{"region=ua&filterMode=cheaper&maxTargetPrice=1999", 1, 900003},
		{"region=ua&filterMode=cheaper&minReviews=5000&sort=rating", 2, 900003},
		{"minReviews=4999&sort=release", 2, 900001},
		{"minDiscount=76", 0, 0},
	} {
		status, body := getJSON(t, srv, "/api/v1/games?limit=1&"+tc.query)
		if status != 200 || body["total"] != tc.total || body["hasMore"] != (tc.total > 1) {
			t.Errorf("%s: status=%d total=%v more=%v", tc.query, status, body["total"], body["hasMore"])
			continue
		}
		items := body["items"].([]any)
		if tc.total > 0 && (len(items) != 1 || items[0].(map[string]any)["appid"] != tc.first) {
			t.Errorf("%s: expected %v first", tc.query, tc.first)
		}
	}
	for _, q := range []string{"tag=19,x", "tag=1,0", "tagMode=bad", "minDiscount=101", "maxTargetPrice=-1"} {
		if status, _ := getJSON(t, srv, "/api/v1/games?"+q); status != 422 {
			t.Errorf("%s: status=%d", q, status)
		}
	}
}

func TestRankByTopSellersKeepsBoardOrder(t *testing.T) {
	_, db := newTestHandler(t)
	mux := http.NewServeMux()
	Register(mux, db, nil, Options{BoardGet: func(_ context.Context, key string) ([]int64, error) {
		if key != "topsellers" {
			t.Errorf("wrong board %s", key)
		}
		return []int64{900004, 900002, 900001}, nil
	}})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	status, body := getJSON(t, srv, "/api/v1/games?sort=top100&minReviews=10000&limit=1")
	if status != 200 || body["total"] != float64(2) || body["items"].([]any)[0].(map[string]any)["appid"] != float64(900002) {
		t.Fatalf("board filter: %d %v", status, body["total"])
	}
}

func TestTagsEndpointAndTagFilterSort(t *testing.T) {
	srv, _ := newTestHandler(t)
	status, body := getJSON(t, srv, "/api/v1/games/tags")
	if status != 200 {
		t.Fatalf("GET /games/tags 状态码 %d: %v", status, body)
	}
	items, ok := body["items"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("GET /games/tags 应返回已命名标签: %v", body)
	}

	status, listBody := getJSON(t, srv, "/api/v1/games?tag=100&sort=tag")
	if status != 200 {
		t.Fatalf("GET /games?tag=100&sort=tag 状态码 %d: %v", status, listBody)
	}
	gamesList := listBody["items"].([]any)
	if len(gamesList) != 1 || gamesList[0].(map[string]any)["appid"].(float64) != 900003 {
		t.Fatalf("tag=100 过滤应仅命中 appid=900003: %v", gamesList)
	}

	status, priceBody := getJSON(t, srv, "/api/v1/games?sort=price_asc&region=us&filterMode=cheaper")
	if status != 200 {
		t.Fatalf("GET /games?sort=price_asc 状态码 %d: %v", status, priceBody)
	}
}

func TestListHideOwned(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`ALTER TABLE wishlist_items ADD COLUMN steamid TEXT NOT NULL DEFAULT '';
ALTER TABLE wishlist_items ADD COLUMN owned INTEGER NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS app_settings(key VARCHAR(100) PRIMARY KEY, value_json TEXT, updated_at DATETIME);
CREATE TABLE IF NOT EXISTS tracked_accounts(steamid VARCHAR(20) PRIMARY KEY, label VARCHAR(100), created_at DATETIME);`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tracked_accounts(steamid,label,created_at) VALUES('76561198000000001','主号','2026-01-01 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO wishlist_items(steamid,appid,wishlisted,owned,active) VALUES('76561198000000001',900001,0,1,1)`); err != nil {
		t.Fatal(err)
	}
	status, body := getJSON(t, srv, "/api/v1/games?hideOwned=true")
	if status != 200 {
		t.Fatalf("状态码 %d: %v", status, body)
	}
	if body["total"].(float64) != 2 {
		t.Fatalf("hideOwned 应过滤掉已拥有游戏 900001，实际 total=%v", body["total"])
	}
	for _, raw := range body["items"].([]any) {
		if raw.(map[string]any)["appid"].(float64) == 900001 {
			t.Fatalf("已拥有游戏 900001 不应出现在 hideOwned 结果中")
		}
	}
}

func TestParseStoredTimeAndFreshnessBeijing(t *testing.T) {
	parsed, ok := timeutil.ParseStored("2026-11-06 10:00:00.123456")
	if !ok {
		t.Fatal("parseStoredTime failed")
	}
	if _, off := parsed.Zone(); off != 8*3600 {
		t.Fatalf("parseStoredTime offset = %d, want %d", off, 8*3600)
	}
	nowUTC := time.Date(2026, 11, 6, 4, 0, 0, 123456000, time.UTC).In(timeutil.Beijing)
	stamp := "2026-11-06 10:00:00.123456"
	obs, age, bucket := freshnessOf(&stamp, nowUTC)
	if obs != "2026-11-06T10:00:00.123456" || age == nil || *age != 2 || bucket != "fresh" {
		t.Fatalf("freshness mismatch: obs=%v age=%v bucket=%v", obs, age, bucket)
	}
}

func TestSearchMultidimensionalG1(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`UPDATE games SET developers='["FromSoftware"]', publishers='["Activision"]', series_id='sekiro-series' WHERE appid=900001`); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"q=FromSoftware", "q=Activision", "q=sekiro-series", "q=900001"} {
		status, body := getJSON(t, srv, "/api/v1/games?"+query)
		if status != 200 {
			t.Fatalf("%s status=%d", query, status)
		}
		items := body["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["appid"].(float64) != 900001 {
			t.Fatalf("%s 应命中 900001: %v", query, items)
		}
	}
}

func TestMonitoredFollowFiltersG2(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		ALTER TABLE wishlist_items ADD COLUMN manual INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE wishlist_items ADD COLUMN manual_pool INTEGER NOT NULL DEFAULT 0;
		CREATE TABLE price_events (id INTEGER PRIMARY KEY AUTOINCREMENT, appid INTEGER NOT NULL, occurred_at TEXT);
		INSERT INTO wishlist_items (appid, wishlisted, active) VALUES (900001, 1, 1), (900003, 1, 1);
		INSERT INTO monitor_sources (target_type, target_id, source, active)
			VALUES ('game', 900003, 'favorite', 1), ('game', 900002, 'owned', 1),
			       ('game', 900002, 'manual', 0), ('bundle', 900002, 'favorite', 1);
		UPDATE game_current_prices SET discount_percent = 50 WHERE appid = 900001 AND region_code = 'CN';
		INSERT INTO price_events (appid, occurred_at) VALUES (900001, ?);
	`, timeutil.FormatMicro(timeutil.Now())); err != nil {
		t.Fatal(err)
	}

	status, body := getJSON(t, srv, "/api/v1/games?monitoredOnly=true")
	if status != 200 || body["total"].(float64) != 2 {
		t.Fatalf("monitoredOnly 应返回 2 项: status=%d body=%v", status, body)
	}
	for _, raw := range body["items"].([]any) {
		m := raw.(map[string]any)
		if m["appid"].(float64) == 900001 && m["hasHistory"].(bool) != false {
			t.Fatalf("900001 无历史应为 false: %v", m["hasHistory"])
		}
		if m["appid"].(float64) == 900003 && m["hasHistory"].(bool) != true {
			t.Fatalf("900003 有历史应为 true: %v", m["hasHistory"])
		}
	}

	for _, tc := range []struct {
		statusParam string
		wantAppid   float64
	}{
		{"dropped", 900001},
		{"hl", 900001},
		{"changed", 900001},
		{"history_missing", 900001},
	} {
		st, b := getJSON(t, srv, "/api/v1/games?monitoredOnly=true&followStatus="+tc.statusParam)
		if st != 200 {
			t.Fatalf("%s status=%d", tc.statusParam, st)
		}
		its := b["items"].([]any)
		if len(its) != 1 || its[0].(map[string]any)["appid"].(float64) != tc.wantAppid {
			t.Fatalf("followStatus=%s 异常: %v", tc.statusParam, its)
		}
	}
}

func TestDetailRegionLinkageG3(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		UPDATE game_current_prices SET sub_id=101 WHERE appid=900001 AND region_code='CN';
		UPDATE game_current_prices SET sub_id=101 WHERE appid=900001 AND region_code='US';
	`); err != nil {
		t.Fatal(err)
	}
	st, d := getJSON(t, srv, "/api/v1/games/900001")
	if st != 200 {
		t.Fatalf("status=%d", st)
	}
	linkage := d["regionLinkage"].(map[string]any)
	us := linkage["US"].(map[string]any)
	if us["consistency"] != "same_sub" || us["subId"].(float64) != 101 || us["updatedAt"] == nil {
		t.Fatalf("US regionLinkage 异常: %v", us)
	}
	st2, d2 := getJSON(t, srv, "/api/v1/games/900002")
	if st2 != 200 {
		t.Fatalf("status2=%d", st2)
	}
	cn2 := d2["regionLinkage"].(map[string]any)["CN"].(map[string]any)
	if cn2["consistency"] != "unverified" {
		t.Fatalf("无 sub_id 应为 unverified: %v", cn2)
	}
}

func TestListSortByDiffRate(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		INSERT INTO crawl_regions (code, name, currency, enabled, sort) VALUES ('ua', '乌克兰', 'UAH', 1, 3);
		UPDATE games SET diff_fen = 5000, min_cny_fen = 21800 WHERE appid = 900001;
		UPDATE games SET diff_fen = 2400, min_cny_fen = 2400 WHERE appid = 900003;
		INSERT INTO game_current_prices (appid, region_code, currency, price, discount_percent, price_status, cny_fen, attempt_outcome, last_success_at, updated_at) VALUES
			(900001, 'UA', 'UAH', 100000, 0, 'ok', 21800, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00'),
			(900003, 'UA', 'UAH', 10000, 0, 'ok', 2400, 'success', '2026-10-30 09:00:00', '2026-10-30 09:00:00');
	`); err != nil {
		t.Fatal(err)
	}

	// 全区模式：900003 省 ¥24（50%），900001 省 ¥50（18.7%），按比例 900003 应排第一
	st, b := getJSON(t, srv, "/api/v1/games?sort=diff_rate")
	if st != 200 {
		t.Fatalf("global diff_rate status=%d", st)
	}
	its := b["items"].([]any)
	if len(its) < 2 || its[0].(map[string]any)["appid"].(float64) != 900003 {
		t.Fatalf("全区折价比例排序异常，期望 900003 排第一: %v", its)
	}

	// 单区模式（UA）：900003 省 50% > 900001 省 18.7%，且 900001 有史低标记也不应压过更高比例
	st2, b2 := getJSON(t, srv, "/api/v1/games?region=ua&filterMode=cheaper&sort=diff_rate")
	if st2 != 200 {
		t.Fatalf("region diff_rate status=%d", st2)
	}
	its2 := b2["items"].([]any)
	if len(its2) < 2 || its2[0].(map[string]any)["appid"].(float64) != 900003 {
		t.Fatalf("单区折价比例排序异常，期望 900003 排第一: %v", its2)
	}
}

func TestSearchChineseExpandsSeriesWithoutPollution(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		INSERT INTO games (appid, name, name_en, name_cn, type, series_id, review_count) VALUES
			(810001, 'Resident Evil 4', 'Resident Evil 4', '生化危机4 重制版', 'GAME', 'Resident Evil', 10000),
			(810002, 'Resident Evil 2', 'Resident Evil 2', '生化危机2 重制版', 'GAME', 'Resident Evil', 9000),
			(810003, 'Resident Evil Zero HD', 'Resident Evil Zero HD', NULL, 'GAME', 'Resident Evil', 5000),
			(810004, 'Resident Evil Outbreak', 'Resident Evil Outbreak', NULL, 'GAME', '', 3000),
			(810010, 'Monster Hunter: World', 'Monster Hunter: World', '怪物猎人：世界', 'GAME', 'NORN9', 8000),
			(810011, 'Monster Hunter Wilds', 'Monster Hunter Wilds', NULL, 'GAME', '', 6000),
			(810012, 'NORN9: Var Commons', 'NORN9: Var Commons', NULL, 'GAME', 'NORN9', 1000);
		INSERT INTO game_current_prices (appid, region_code, currency, price, original_price, discount_percent, price_status, cny_fen) VALUES
			(810001, 'CN', 'CNY', 19800, 19800, 0, 'ok', 19800),
			(810002, 'CN', 'CNY', 19800, 19800, 0, 'ok', 19800),
			(810003, 'CN', 'CNY', 9900, 9900, 0, 'ok', 9900),
			(810004, 'CN', 'CNY', 8800, 8800, 0, 'ok', 8800),
			(810010, 'CN', 'CNY', 14800, 14800, 0, 'ok', 14800),
			(810011, 'CN', 'CNY', 36800, 36800, 0, 'ok', 36800),
			(810012, 'CN', 'CNY', 7000, 7000, 0, 'ok', 7000);
		INSERT INTO games_name_fts (rowid, appid, name_bi)
		SELECT appid, appid, name_bigram(COALESCE(name, '') || ' ' || COALESCE(name_en, ''), name_cn)
		FROM games WHERE appid >= 810001;
	`); err != nil {
		t.Fatal(err)
	}

	gotIDs := func(q string) map[int64]bool {
		t.Helper()
		st, body := getJSON(t, srv, "/api/v1/games?q="+q+"&sort=reviews")
		if st != 200 {
			t.Fatalf("q=%s status=%d body=%v", q, st, body)
		}
		out := map[int64]bool{}
		for _, item := range body["items"].([]any) {
			out[int64(item.(map[string]any)["appid"].(float64))] = true
		}
		return out
	}

	// 搜中文系列名应同时命中中文作品与同系列无中文名的英文作品（含未归组同前缀）
	re := gotIDs("生化危机")
	for _, want := range []int64{810001, 810002, 810003, 810004} {
		if !re[want] {
			t.Fatalf("搜生化危机应命中 %d，实际 %v", want, re)
		}
	}

	// 搜带数字的具体续作不向其他续作扩散
	re4 := gotIDs("生化危机4")
	if !re4[810001] || re4[810002] || re4[810003] {
		t.Fatalf("搜生化危机4不应扩散到其他续作，实际 %v", re4)
	}

	// 异常 series_id（NORN9）与英文名不符时被过滤，改按英文前缀补全同类英文作品
	mh := gotIDs("怪物猎人")
	if !mh[810010] || !mh[810011] || mh[810012] {
		t.Fatalf("搜怪物猎人应命中 810010/810011 且不串入 NORN9(810012)，实际 %v", mh)
	}
}
