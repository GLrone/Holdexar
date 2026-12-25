package dbwriter

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

var testDDL = []string{
	`CREATE TABLE games (
	appid BIGINT NOT NULL,
	name VARCHAR(512) NOT NULL,
	name_en VARCHAR(512),
	type VARCHAR(20),
	header_image VARCHAR(1024),
	store_url VARCHAR(1024),
	chinese_support VARCHAR(50),
	family_sharing BOOLEAN NOT NULL,
	trading_cards BOOLEAN NOT NULL,
	xgp_tier VARCHAR(50),
	is_epic BOOLEAN NOT NULL,
	epic_date VARCHAR(100),
	is_hb BOOLEAN NOT NULL,
	hb_data VARCHAR(100),
	bundle_count INTEGER,
	series_id VARCHAR(100),
	hl_flag INTEGER NOT NULL,
	pp_flag INTEGER NOT NULL,
	pp_changed_at DATETIME,
	min_cny_fen BIGINT,
	diff_fen INTEGER NOT NULL,
	smart_score FLOAT,
	is_adult BOOLEAN NOT NULL,
	is_visual_novel BOOLEAN NOT NULL,
	release_date VARCHAR(50),
	removed_at DATETIME,
	removed_strikes INTEGER NOT NULL,
	free_kind VARCHAR(10),
	promo_end_at BIGINT,
	developers JSON,
	publishers JSON,
	positive_rate INTEGER,
	positive_reviews INTEGER NOT NULL,
	review_count INTEGER NOT NULL,
	view_count INTEGER NOT NULL,
	created_at DATETIME,
	updated_at DATETIME,
	PRIMARY KEY (appid)
)`,
	`CREATE TABLE game_current_prices (
	appid BIGINT NOT NULL,
	region_code VARCHAR(10) NOT NULL,
	currency VARCHAR(10),
	price BIGINT,
	original_price BIGINT,
	discount_percent INTEGER NOT NULL,
	sub_id INTEGER,
	price_status VARCHAR(20) NOT NULL,
	fail_count INTEGER NOT NULL,
	cny_fen BIGINT,
	discount_end_ts INTEGER,
	attempt_outcome VARCHAR(10),
	steam_answer VARCHAR(12),
	last_success_at DATETIME,
	updated_at DATETIME,
	observed_sub_ids TEXT,
	PRIMARY KEY (appid, region_code)
)`,
	`CREATE TABLE game_price_history (
	id INTEGER NOT NULL,
	appid BIGINT NOT NULL,
	region_code VARCHAR(10) NOT NULL,
	currency VARCHAR(10),
	price BIGINT,
	original_price BIGINT,
	discount_percent INTEGER NOT NULL,
	sub_id INTEGER,
	is_gold BOOLEAN NOT NULL,
	version_suffix VARCHAR(100),
	is_bundle BOOLEAN NOT NULL,
	price_status VARCHAR(20) NOT NULL,
	cny_fen BIGINT,
	discount_end_ts INTEGER,
	discount_desc VARCHAR(60),
	bundle_id INTEGER,
	bundle_discount_pct INTEGER,
	steam_event_key VARCHAR(60),
	source VARCHAR(20) DEFAULT 'steam' NOT NULL,
	product_unknown BOOLEAN DEFAULT '0' NOT NULL,
	snapshot_at DATETIME,
	PRIMARY KEY (id)
)`,
	`CREATE UNIQUE INDEX ux_gph_snapshot ON game_price_history (
appid, region_code, snapshot_at, COALESCE(sub_id, -1),
COALESCE(price, 0), COALESCE(is_gold, 0))`,
	`CREATE INDEX ix_gph_snapshot_at ON game_price_history(snapshot_at)`,
	`CREATE TABLE app_settings (
	key VARCHAR(64) NOT NULL,
	value_json JSON,
	updated_at DATETIME,
	PRIMARY KEY (key)
)`,
	`CREATE TABLE bundle_region_prices (
	id INTEGER NOT NULL,
	bundle_id INTEGER NOT NULL,
	region_code VARCHAR(10) NOT NULL,
	currency VARCHAR(10),
	price BIGINT,
	original_price BIGINT,
	discount_percent INTEGER NOT NULL,
	bundle_base_discount INTEGER NOT NULL,
	price_status VARCHAR(20) NOT NULL,
	cny_fen BIGINT,
	discount_end_ts INTEGER,
	app_ids JSON,
	crawled_at DATETIME,
	PRIMARY KEY (id)
)`,
	`CREATE TABLE bundles (
	id INTEGER NOT NULL,
	bundle_id INTEGER NOT NULL,
	name VARCHAR(512) NOT NULL,
	must_purchase_as_set INTEGER NOT NULL,
	item_kind INTEGER NOT NULL,
	header_image VARCHAR(1024),
	is_lowest BOOLEAN NOT NULL,
	min_cny_fen BIGINT,
	diff_fen INTEGER DEFAULT '0' NOT NULL,
	smart_score FLOAT,
	url VARCHAR(1024),
	app_ids JSON,
	view_count INTEGER NOT NULL,
	updated_at DATETIME,
	PRIMARY KEY (id),
	UNIQUE (bundle_id)
)`,
	`CREATE TABLE fx_rates (
	currency_code VARCHAR(10) NOT NULL,
	rate_to_cny REAL NOT NULL,
	fetched_at DATETIME,
	PRIMARY KEY (currency_code)
)`,
}

func newTestWriter(t *testing.T) (*Writer, *sql.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	for _, ddl := range testDDL {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
	}
	gate := store.NewWriteGate(db, dbPath)
	return NewWriter(db, gate), db
}

func testNow() time.Time {
	return time.Date(2026, 10, 31, 12, 30, 45, 123456000, BeijingLoc)
}

func strPtr(s string) *string { return &s }
func i64Ptr(i int64) *int64   { return &i }
func boolPtr(b bool) *bool    { return &b }
func gameData(appid int64, name string) GameData {
	return gameDataAt(appid, name, testNow())
}

func gameDataAt(appid int64, name string, at time.Time) GameData {
	n := at
	return GameData{
		AppID: appid, Name: strPtr(name), NameEn: strPtr(name),
		Type: strPtr("GAME"), HeaderImage: strPtr("h.jpg"),
		FamilySharing: boolPtr(false), TradingCards: boolPtr(false),
		IsAdult: boolPtr(false), IsVisualNovel: boolPtr(false),
		ReleaseDate:  strPtr("2024-01-01"),
		Developers:   []any{"Dev One", "Dev Two"},
		Publishers:   []any{"Pub One"},
		PositiveRate: i64Ptr(8000), PositiveReviews: i64Ptr(80), ReviewCount: i64Ptr(100),
		CreatedAt: &n, UpdatedAt: &n,
	}
}

func priceRow(appid int64, region string, price int64) PriceRow {
	return PriceRow{
		AppID: appid, RegionCode: strPtr(region), Currency: strPtr("USD"),
		Price: i64Ptr(price), OriginalPrice: i64Ptr(price), DiscountPercent: i64Ptr(0),
		SubID: i64Ptr(0), IsGold: boolPtr(false), IsBundle: boolPtr(false),
		PriceStatus: strPtr("ok"),
	}
}

func dumpRows(t *testing.T, db *sql.DB, query string) []map[string]any {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("dump 查询失败: %v", err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("取列名失败: %v", err)
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("dump 扫描失败: %v", err)
		}
		m := map[string]any{}
		for i, c := range cols {
			m[c] = vals[i]
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("dump 遍历失败: %v", err)
	}
	return out
}

func dumpCurrent(t *testing.T, db *sql.DB) []map[string]any {
	return dumpRows(t, db, `SELECT appid, region_code, currency, price, original_price,
discount_percent, sub_id, price_status, fail_count, cny_fen, discount_end_ts,
attempt_outcome, steam_answer, CAST(last_success_at AS TEXT) AS last_success_at,
CAST(updated_at AS TEXT) AS updated_at FROM game_current_prices ORDER BY appid, region_code`)
}

func dumpHistory(t *testing.T, db *sql.DB) []map[string]any {
	return dumpRows(t, db, `SELECT id, appid, region_code, currency, price, original_price,
discount_percent, sub_id, is_gold, version_suffix, is_bundle, price_status, cny_fen,
discount_end_ts, discount_desc, bundle_id, bundle_discount_pct, steam_event_key,
source, CAST(snapshot_at AS TEXT) AS snapshot_at
FROM game_price_history ORDER BY id`)
}

func dumpGameCol(t *testing.T, db *sql.DB, appid int64, col string) any {
	t.Helper()
	var v any
	if err := db.QueryRow("SELECT "+col+" FROM games WHERE appid=?", appid).Scan(&v); err != nil {
		t.Fatalf("读 games %s 失败: %v", col, err)
	}
	return v
}

func runBatch(t *testing.T, w *Writer, entries []BatchEntry) []bool {
	t.Helper()
	results, err := w.UpsertTaskBatch(context.Background(), entries)
	if err != nil {
		t.Fatalf("批量写失败: %v", err)
	}
	return results
}

func TestReplayKeepsRowIdentity(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"USD": 7.25}
	w.EventKey = func(time.Time) *string { return strPtr("seasonal_fixture") }

	p := priceRow(1001, "CN", 19900)
	p.DiscountDesc = strPtr("首个折扣")
	results := runBatch(t, w, []BatchEntry{{Game: gameData(1001, "游戏甲"), Prices: []PriceRow{p}}})
	if !results[0] {
		t.Fatal("首写应成功")
	}
	first := dumpHistory(t, db)
	if len(first) != 1 {
		t.Fatalf("应落 1 行历史，实际 %d", len(first))
	}
	origID := first[0]["id"]

	p2 := p
	p2.DiscountPercent = i64Ptr(10)
	p2.DiscountDesc = nil
	p2.BundleID = i64Ptr(77)
	w.EventKey = func(time.Time) *string { return strPtr("revised_fixture") }
	runBatch(t, w, []BatchEntry{{Game: gameData(1001, "游戏甲"), Prices: []PriceRow{p2}}})

	second := dumpHistory(t, db)
	if len(second) != 1 {
		t.Fatalf("重放不得新增历史行，实际 %d", len(second))
	}
	if second[0]["id"] != origID {
		t.Fatalf("重放必须保留原行 ID：旧 %v 新 %v", origID, second[0]["id"])
	}
	if second[0]["discount_percent"] != int64(10) {
		t.Fatalf("重放应更新折扣比例，实际 %v", second[0]["discount_percent"])
	}
	if second[0]["discount_desc"] != "首个折扣" {
		t.Fatalf("促销描述 nil 应保留旧值，实际 %v", second[0]["discount_desc"])
	}
	if second[0]["bundle_id"] != int64(77) {
		t.Fatalf("重放应更新 bundle_id，实际 %v", second[0]["bundle_id"])
	}
	if second[0]["steam_event_key"] != "seasonal_fixture" {
		t.Fatalf("重放改写已记录的活动标签：%v", second[0]["steam_event_key"])
	}
}

func TestFailedAttemptKeepsLastGoodPrice(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"USD": 7.25}

	runBatch(t, w, []BatchEntry{{Game: gameData(1002, "游戏乙"), Prices: []PriceRow{priceRow(1002, "CN", 19900)}}})
	before := dumpCurrent(t, db)
	if len(before) != 1 {
		t.Fatalf("应落 1 行现价，实际 %d", len(before))
	}

	w.Now = func() time.Time { return testNow().Add(time.Hour) }
	bad := priceRow(1002, "CN", 0)
	bad.Price = nil
	runBatch(t, w, []BatchEntry{{Game: gameDataAt(1002, "游戏乙", testNow().Add(time.Hour)), Prices: []PriceRow{bad}}})

	after := dumpCurrent(t, db)[0]
	if after["price"] != int64(19900) {
		t.Fatalf("失败观察必须保留旧价，实际 %v", after["price"])
	}
	if after["last_success_at"] != "2026-10-31 12:30:45.123456" {
		t.Fatalf("最近成功时刻不得回退，实际 %v", after["last_success_at"])
	}
	if after["updated_at"] != "2026-10-31 13:30:45.123456" {
		t.Fatalf("尝试时刻应推进，实际 %v", after["updated_at"])
	}
	if after["attempt_outcome"] != "failed" {
		t.Fatalf("应盖失败章，实际 %v", after["attempt_outcome"])
	}
	if after["steam_answer"] != nil {
		t.Fatalf("失败章应清答复，实际 %v", after["steam_answer"])
	}
	if after["fail_count"] != int64(1) {
		t.Fatalf("真实缺价应递增欠账，实际 %v", after["fail_count"])
	}
	if after["price_status"] != "missing" {
		t.Fatalf("一次缺价应为 missing，实际 %v", after["price_status"])
	}
}

func TestMissingFiveTimesTurnsBlocked(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"CNY": 1.0}

	bad := priceRow(1003, "CN", 0)
	bad.Price = nil
	entries := []BatchEntry{{Game: gameData(1003, "游戏丙"), Prices: []PriceRow{bad}}}
	for i := 1; i <= 5; i++ {
		runBatch(t, w, entries)
		row := dumpCurrent(t, db)[0]
		if got := row["fail_count"]; got != int64(i) {
			t.Fatalf("第 %d 轮 fail_count 应为 %d，实际 %v", i, i, got)
		}
		wantStatus := "missing"
		if i >= missingMaxRetries {
			wantStatus = "blocked"
		}
		if row["price_status"] != wantStatus {
			t.Fatalf("第 %d 轮状态应为 %s，实际 %v", i, wantStatus, row["price_status"])
		}
	}
}

func TestFreeKindGrouping(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"CNY": 1.0}

	promo := priceRow(2001, "CN", 0)
	promo.OriginalPrice = i64Ptr(100000)
	promo.PromoEndTS = i64Ptr(1800000000)
	f2p := priceRow(2002, "CN", 0)
	f2p.OriginalPrice = i64Ptr(0)
	runBatch(t, w, []BatchEntry{
		{Game: gameData(2001, "赠送游戏"), Prices: []PriceRow{promo}},
		{Game: gameData(2002, "免费游戏"), Prices: []PriceRow{f2p}},
		{Game: gameData(2003, "付费游戏"), Prices: []PriceRow{priceRow(2003, "CN", 59900)}},
	})
	if got := dumpGameCol(t, db, 2001, "free_kind"); got != "promo" {
		t.Fatalf("限时赠送应标 promo，实际 %v", got)
	}
	if got := dumpGameCol(t, db, 2001, "promo_end_at"); got != int64(1800000000) {
		t.Fatalf("赠送结束时刻应随行落库，实际 %v", got)
	}
	if got := dumpGameCol(t, db, 2002, "free_kind"); got != "f2p" {
		t.Fatalf("永久免费应标 f2p，实际 %v", got)
	}
	if got := dumpGameCol(t, db, 2003, "free_kind"); got != nil {
		t.Fatalf("付费游戏不应有免费标记，实际 %v", got)
	}
	hist := dumpHistory(t, db)
	if len(hist) != 2 {
		t.Fatalf("赠送与付费各落一行历史，实际 %+v", hist)
	}
	seen := map[int64]bool{}
	for _, h := range hist {
		seen[h["appid"].(int64)] = true
	}
	if !seen[2001] || !seen[2003] || seen[2002] {
		t.Fatalf("历史行集应为 {2001, 2003}，实际 %+v", hist)
	}

	locked := priceRow(2001, "CN", 0)
	locked.Price = nil
	locked.PriceStatus = strPtr("locked")
	paidAgain := priceRow(2001+3, "CN", 59900)
	runBatch(t, w, []BatchEntry{{
		Game:   gameData(2004, "再赠送"),
		Prices: []PriceRow{func() PriceRow { p := priceRow(2004, "CN", 0); p.OriginalPrice = i64Ptr(500); return p }()},
	}})
	if got := dumpGameCol(t, db, 2004, "free_kind"); got != "promo" {
		t.Fatalf("预置 promo 失败，实际 %v", got)
	}
	runBatch(t, w, []BatchEntry{
		{Game: gameData(2001, "赠送游戏"), Prices: []PriceRow{locked}},
		{Game: gameData(2004, "再赠送"), Prices: []PriceRow{paidAgain}},
	})
	if got := dumpGameCol(t, db, 2001, "free_kind"); got != "promo" {
		t.Fatalf("纯 locked 响应不得洗掉免费态，实际 %v", got)
	}
	if got := dumpGameCol(t, db, 2004, "free_kind"); got != nil {
		t.Fatalf("CN 付费行应显式清标记，实际 %v", got)
	}
}

func TestChunkRollbackNoPartialBatch(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"USD": 7.25}

	broken := gameData(3002, "坏行")
	broken.Name = nil
	results, err := w.UpsertTaskBatch(context.Background(), []BatchEntry{
		{Game: gameData(3001, "好行"), Prices: []PriceRow{priceRow(3001, "CN", 19900)}},
		{Game: broken, Prices: []PriceRow{priceRow(3002, "CN", 9900)}},
	})
	if err != nil {
		t.Fatalf("段体失败应经逐款回退吸收，不应上抛: %v", err)
	}
	if !results[0] || results[1] {
		t.Fatalf("坏款应隔离失败，好款应落库，实际 %v", results)
	}
	var games, prices, history int
	if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM games), (SELECT COUNT(*) FROM game_current_prices), (SELECT COUNT(*) FROM game_price_history)").Scan(&games, &prices, &history); err != nil {
		t.Fatal(err)
	}
	if games != 1 || prices != 1 || history != 1 {
		t.Fatalf("好款应完整落库：games=%d prices=%d history=%d", games, prices, history)
	}
	var name string
	if err := db.QueryRow("SELECT name FROM games WHERE appid=3001").Scan(&name); err != nil || name != "好行" {
		t.Fatalf("落库行不符: %q %v", name, err)
	}
}

func TestVersionSuffixBackfill(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"USD": 7.25}

	first := priceRow(4001, "CN", 19900)
	first.VersionSuffix = strPtr("Deluxe Edition")
	runBatch(t, w, []BatchEntry{{Game: gameData(4001, "版本游戏"), Prices: []PriceRow{first}}})

	w.Now = func() time.Time { return testNow().Add(time.Hour) }
	second := priceRow(4001, "CN", 25900)
	second.VersionSuffix = nil
	runBatch(t, w, []BatchEntry{{Game: gameDataAt(4001, "版本游戏", testNow().Add(time.Hour)), Prices: []PriceRow{second}}})

	hist := dumpHistory(t, db)
	if len(hist) != 2 {
		t.Fatalf("应落 2 行历史，实际 %d", len(hist))
	}
	if hist[1]["version_suffix"] != "Deluxe Edition" {
		t.Fatalf("丢名行应回填同 sub 历史名，实际 %v", hist[1]["version_suffix"])
	}
}

func TestOkRegionsClearFailCount(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"CNY": 1.0}

	bad := priceRow(5001, "CN", 0)
	bad.Price = nil
	entries := []BatchEntry{{Game: gameData(5001, "游戏丁"), Prices: []PriceRow{bad}}}
	runBatch(t, w, entries)
	runBatch(t, w, entries)
	if got := dumpCurrent(t, db)[0]["fail_count"]; got != int64(2) {
		t.Fatalf("预置欠账失败，实际 %v", got)
	}

	w.Now = func() time.Time { return testNow().Add(2 * time.Hour) }
	runBatch(t, w, []BatchEntry{{Game: gameDataAt(5001, "游戏丁", testNow().Add(2*time.Hour)), Prices: []PriceRow{priceRow(5001, "CN", 19900)}}})
	row := dumpCurrent(t, db)[0]
	if row["fail_count"] != int64(0) {
		t.Fatalf("补抓成功应清欠账，实际 %v", row["fail_count"])
	}
	if row["price_status"] != "ok" || row["attempt_outcome"] != "success" {
		t.Fatalf("应回到成功态，实际 %v / %v", row["price_status"], row["attempt_outcome"])
	}
	if row["last_success_at"] != "2026-10-31 14:30:45.123456" {
		t.Fatalf("成功观察应推进最近成功时刻，实际 %v", row["last_success_at"])
	}
}

func TestMarkRegionStatusMissingBatch(t *testing.T) {
	w, db := newTestWriter(t)
	w.Now = testNow
	w.FxRates = map[string]float64{"USD": 7.25}

	runBatch(t, w, []BatchEntry{{Game: gameData(6001, "游戏戊"), Prices: []PriceRow{priceRow(6001, "CN", 19900)}}})

	w.Now = func() time.Time { return testNow().Add(time.Hour) }
	n, err := w.MarkRegionStatusMissingBatch(context.Background(), []RegionPair{
		{AppID: 6001, RegionCode: "cn"},
		{AppID: 6001, RegionCode: "CN"},
		{AppID: 6002, RegionCode: "US"},
	})
	if err != nil {
		t.Fatalf("批量记缺失失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("去重后应写 2 行，实际 %d", n)
	}
	rows := dumpCurrent(t, db)
	byKey := map[string]map[string]any{}
	for _, r := range rows {
		byKey[r["region_code"].(string)] = r
	}
	cn := byKey["CN"]
	if cn["price"] != int64(19900) {
		t.Fatalf("失败章必须保留旧价，实际 %v", cn["price"])
	}
	if cn["fail_count"] != int64(0) {
		t.Fatalf("传输类失败不消耗补抓预算，实际 %v", cn["fail_count"])
	}
	if cn["attempt_outcome"] != "failed" || cn["steam_answer"] != nil {
		t.Fatalf("应盖失败章清答复，实际 %v / %v", cn["attempt_outcome"], cn["steam_answer"])
	}
	if cn["updated_at"] != "2026-10-31 13:30:45.123456" {
		t.Fatalf("失败章应刷新时刻，实际 %v", cn["updated_at"])
	}
	us := byKey["US"]
	if us["price"] != nil || us["fail_count"] != int64(1) || us["price_status"] != "missing" {
		t.Fatalf("新账行形状不符，实际 %+v", us)
	}
}

func TestMarshalJSONOrNull(t *testing.T) {
	cases := []struct {
		in   []any
		want string
	}{
		{nil, "null"},
		{[]any{}, "[]"},
		{[]any{"Valve", "Indie"}, `["Valve","Indie"]`},
		{[]any{nil, true, int64(3)}, `[null,true,3]`},
		{[]any{"a\"b\\c\n"}, `["a\"b\\c\n"]`},
	}
	for _, c := range cases {
		if got := marshalJSONOrNull(c.in); got != c.want {
			t.Fatalf("marshalJSONOrNull(%v) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestPlanPriceRowsSnapTupleDedupByValue(t *testing.T) {
	w, db := newTestWriter(t)
	now := testNow()
	w.Now = func() time.Time { return now }
	w.FxRates = map[string]float64{"CNY": 1.0}

	makeRow := func(orig int64, suffix string) PriceRow {
		return PriceRow{
			AppID: 2002, RegionCode: strPtr("cn"), Currency: strPtr("CNY"),
			Price: i64Ptr(5800), OriginalPrice: i64Ptr(orig), DiscountPercent: i64Ptr(26),
			SubID: i64Ptr(123), IsGold: boolPtr(false), VersionSuffix: strPtr(suffix),
			IsBundle: boolPtr(false), PriceStatus: strPtr("ok"),
		}
	}

	runBatch(t, w, []BatchEntry{{Game: gameDataAt(2002, "Dedup-2002", now), Prices: []PriceRow{makeRow(7800, "Deluxe")}}})
	if got := len(dumpHistory(t, db)); got != 1 {
		t.Fatalf("首写应产生 1 行历史，实际 %d", got)
	}

	now = now.Add(time.Hour)
	runBatch(t, w, []BatchEntry{{Game: gameDataAt(2002, "Dedup-2002", now), Prices: []PriceRow{makeRow(7800, "Deluxe")}}})
	if got := len(dumpHistory(t, db)); got != 1 {
		t.Fatalf("指针不同但值相同的原价与版本后缀不得产生重复历史，实际 %d", got)
	}

	now = now.Add(time.Hour)
	runBatch(t, w, []BatchEntry{{Game: gameDataAt(2002, "Dedup-2002", now), Prices: []PriceRow{makeRow(7800, "Ultimate")}}})
	if got := len(dumpHistory(t, db)); got != 2 {
		t.Fatalf("版本后缀变化后应新增 1 行历史，实际 %d", got)
	}
}

func TestBaselinesFollowEachRegionalSteamPurchase(t *testing.T) {
	w, db := newTestWriter(t)
	now := testNow()
	standard, deluxe := priceRow(620, "US", 1000), priceRow(620, "US", 2000)
	standard.SubID, deluxe.SubID = i64Ptr(400), i64Ptr(444)
	deluxe.VersionSuffix = strPtr("Deluxe")
	foreign := deluxe
	foreign.RegionCode, foreign.Currency, foreign.Price = strPtr("CN"), strPtr("CNY"), i64Ptr(10000)
	check := func(want int) {
		t.Helper()
		if !runBatch(t, w, []BatchEntry{{Game: gameDataAt(620, "Game", now), Prices: []PriceRow{standard, deluxe, foreign}}})[0] {
			t.Fatal("write")
		}
		var got int
		if err := db.QueryRow(`SELECT count(*) FROM game_price_history WHERE source='steam'`).Scan(&got); err != nil || got != want {
			t.Fatalf("wanted %d Steam changes, got %d (%v)", want, got, err)
		}
		now = now.Add(time.Hour)
	}
	check(3)
	standard.Price = i64Ptr(900)
	check(4)
	check(4)
	if _, err := db.Exec(`INSERT INTO game_price_history(appid,region_code,currency,price,discount_percent,sub_id,is_gold,is_bundle,price_status,source,snapshot_at) VALUES (620,'US','USD',400,80,444,0,0,'ok','community',?)`, FormatNaive(now.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	check(4)
	deluxe.Price = i64Ptr(1800)
	check(5)
	check(5)
}

func TestPlanPriceRowsPicksLowestMSRPStandardAndWritesCatalog(t *testing.T) {
	w, db := newTestWriter(t)
	if _, err := db.Exec(`CREATE TABLE game_sub_catalog (
		appid BIGINT NOT NULL, sub_id INTEGER NOT NULL, raw_name VARCHAR(255),
		edition_key VARCHAR(80) NOT NULL DEFAULT '', edition_label VARCHAR(100),
		region_variant VARCHAR(40), is_gold BOOLEAN NOT NULL DEFAULT '0',
		is_bundle BOOLEAN NOT NULL DEFAULT '0', is_upgrade BOOLEAN NOT NULL DEFAULT '0',
		source VARCHAR(20) NOT NULL DEFAULT 'steam', last_seen_at DATETIME, updated_at DATETIME,
		PRIMARY KEY (appid, sub_id))`); err != nil {
		t.Fatal(err)
	}
	w.Now = testNow
	w.FxRates = map[string]float64{"CNY": 1.0}

	hi := priceRow(777, "CN", 57800)
	hi.OriginalPrice = i64Ptr(57800)
	hi.SubID = i64Ptr(9001)
	lo := priceRow(777, "CN", 34800)
	lo.OriginalPrice = i64Ptr(34800)
	lo.SubID = i64Ptr(9999)
	up := priceRow(777, "CN", 6800)
	up.OriginalPrice = i64Ptr(6800)
	up.SubID = i64Ptr(8001)
	up.VersionSuffix = strPtr("Digital Deluxe Edition Upgrade")
	up.IsUpgrade = boolPtr(true)
	up.EditionKey = strPtr("custom:digital_deluxe_edition_upgrade")

	runBatch(t, w, []BatchEntry{{
		Game:   gameData(777, "DQ Test"),
		Prices: []PriceRow{up, hi, lo},
	}})

	cur := dumpCurrent(t, db)
	if len(cur) != 1 || cur[0]["sub_id"] != int64(9999) || cur[0]["price"] != int64(34800) {
		t.Fatalf("expected lower MSRP base edition sub 9999, got %+v", cur)
	}
	var catCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_sub_catalog WHERE appid=777`).Scan(&catCount); err != nil || catCount != 3 {
		t.Fatalf("expected 3 catalog rows, got %d err=%v", catCount, err)
	}
}

func TestContentOnlyPackageCannotSupplyFallbackPrice(t *testing.T) {
	w, _ := newTestWriter(t)
	addon := priceRow(777, "CN", 7840)
	addon.SubID = i64Ptr(8001)
	addon.IsUpgrade = boolPtr(true)
	addon.EditionKey = strPtr("addon")
	cur, _, cat, ok, _ := w.planPriceRows([]PriceRow{addon}, baseline{}, testNow(), nil)
	if len(cur) != 1 || cur[0].price != nil || cur[0].status != "missing" || ok["CN"] || len(cat) != 1 || !cat[0].isUpgrade {
		t.Fatalf("current=%+v catalog=%+v", cur, cat)
	}
}

func readDataVersion(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var v int64
	if err := db.QueryRow("PRAGMA data_version").Scan(&v); err != nil {
		t.Fatalf("PRAGMA data_version failed: %v", err)
	}
	return v
}

func TestUpsertBatchWithAuxSingleWriteGateAndCommit(t *testing.T) {
	db, _, w := openFreshInvariantDB(t)
	ctx := context.Background()

	if _, err := db.Exec(`INSERT INTO games (appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES (8002, 'KeepOld', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO game_current_prices (appid, region_code, discount_percent, price_status, fail_count, updated_at)
		VALUES (8003, 'US', 0, 'missing', 1, '2026-01-01 00:00:00')`); err != nil {
		t.Fatal(err)
	}

	gateCalls := 0
	w.onWriteGate = func() { gateCalls++ }
	v0 := readDataVersion(t, db)

	entries := []BatchEntry{
		{Game: gameData(8001, "BatchGame"), Prices: []PriceRow{priceRow(8001, "CN", 19900)}},
	}
	aux := AuxBatch{
		Types:        map[int64]string{8002: "dlc"},
		ClearMissing: []RegionPair{{AppID: 8003, RegionCode: "us"}},
		Tags:         map[int64][][2]int64{8001: {{492, 100}}},
		Discoveries:  []BundleDiscovery{{BundleID: 9901, Name: "TestBundle", MPS: 1, ItemKind: 2, AppIDs: []int64{8001}}},
		Missing:      []RegionPair{{AppID: 8004, RegionCode: "jp"}},
	}

	results, auxRes, err := w.UpsertBatchWithAux(ctx, entries, aux)
	if err != nil {
		t.Fatalf("UpsertBatchWithAux failed: %v", err)
	}
	if auxRes.WriteErr != nil || auxRes.TagsErr != nil || auxRes.BundleErr != nil || auxRes.MissingErr != nil {
		t.Fatalf("unexpected aux errors: %+v", auxRes)
	}
	if len(results) != 1 || !results[0] {
		t.Fatalf("results=%v", results)
	}
	v1 := readDataVersion(t, db)
	if gateCalls != 1 || v1-v0 != 1 {
		t.Fatalf("expected 1 WriteGate acquisition and 1 COMMIT, got gateCalls=%d data_version_delta=%d", gateCalls, v1-v0)
	}

	var cnt int
	if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8001 AND region_code='CN' AND price=19900").Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("entry price missing: cnt=%d err=%v", cnt, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM games WHERE appid=8002 AND type='DLC'").Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("aux type missing: cnt=%d err=%v", cnt, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8003 AND region_code='US'").Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("aux clearMissing failed: cnt=%d err=%v", cnt, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM game_tags WHERE appid=8001 AND tagid=492").Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("aux tags missing: cnt=%d err=%v", cnt, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM bundles WHERE bundle_id=9901").Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("aux bundle missing: cnt=%d err=%v", cnt, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8004 AND region_code='JP' AND price_status='missing'").Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("aux missing row missing: cnt=%d err=%v", cnt, err)
	}
}

func TestUpsertBatchWithAuxMultiChunkCombinesFinalChunkAndAux(t *testing.T) {
	db, _, w := openFreshInvariantDB(t)
	ctx := context.Background()

	entries := make([]BatchEntry, 0, batchWriteChunk+3)
	for i := 0; i < batchWriteChunk+3; i++ {
		id := int64(9000 + i)
		entries = append(entries, BatchEntry{
			Game:   gameData(id, "ChunkGame"),
			Prices: []PriceRow{priceRow(id, "CN", 1000)},
		})
	}

	gateCalls := 0
	seenChunk1Committed := false
	w.onWriteGate = func() {
		gateCalls++
		if gateCalls == 2 {
			var gamesCnt, bundleCnt int
			if err := db.QueryRow("SELECT COUNT(*) FROM games WHERE appid >= 9000").Scan(&gamesCnt); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM bundles WHERE bundle_id=9902").Scan(&bundleCnt); err != nil {
				t.Fatal(err)
			}
			seenChunk1Committed = (gamesCnt == batchWriteChunk && bundleCnt == 0)
		}
	}
	v0 := readDataVersion(t, db)

	results, auxRes, err := w.UpsertBatchWithAux(ctx, entries, AuxBatch{
		Discoveries: []BundleDiscovery{{BundleID: 9902, Name: "MultiChunkBundle", AppIDs: []int64{9000}}},
		Missing:     []RegionPair{{AppID: 9999, RegionCode: "US"}},
	})
	if err != nil {
		t.Fatalf("UpsertBatchWithAux failed: %v", err)
	}
	if auxRes.WriteErr != nil || auxRes.MissingErr != nil || auxRes.BundleErr != nil {
		t.Fatalf("unexpected aux errors: %+v", auxRes)
	}
	if len(results) != len(entries) {
		t.Fatalf("len(results)=%d want=%d", len(results), len(entries))
	}
	v1 := readDataVersion(t, db)
	if gateCalls != 2 || !seenChunk1Committed || v1 == v0 {
		t.Fatalf("expected 2 WriteGate acquisitions with chunk1 committed before chunk2+aux, got gateCalls=%d seenChunk1=%v dataVersion=(%d->%d)", gateCalls, seenChunk1Committed, v0, v1)
	}
	var gamesCnt, bundleCnt, missingCnt int
	if err := db.QueryRow("SELECT COUNT(*) FROM games WHERE appid >= 9000").Scan(&gamesCnt); err != nil || gamesCnt != len(entries) {
		t.Fatalf("gamesCnt=%d want=%d err=%v", gamesCnt, len(entries), err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM bundles WHERE bundle_id=9902").Scan(&bundleCnt); err != nil || bundleCnt != 1 {
		t.Fatalf("bundleCnt=%d err=%v", bundleCnt, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=9999 AND price_status='missing'").Scan(&missingCnt); err != nil || missingCnt != 1 {
		t.Fatalf("missingCnt=%d err=%v", missingCnt, err)
	}
}

func TestUpsertBatchWithAuxPreservesAuxResultIsolation(t *testing.T) {
	t.Run("tags_failure_isolated", func(t *testing.T) {
		db, _, w := openFreshInvariantDB(t)
		ctx := context.Background()
		if _, err := db.Exec(`CREATE TRIGGER hx_fail_tags BEFORE INSERT ON game_tags BEGIN SELECT RAISE(ABORT, 'tags fail'); END`); err != nil {
			t.Fatal(err)
		}
		gateCalls := 0
		w.onWriteGate = func() { gateCalls++ }
		results, auxRes, err := w.UpsertBatchWithAux(ctx,
			[]BatchEntry{{Game: gameData(8101, "G8101"), Prices: []PriceRow{priceRow(8101, "CN", 1200)}}},
			AuxBatch{
				Tags:        map[int64][][2]int64{8101: {{492, 100}}},
				Discoveries: []BundleDiscovery{{BundleID: 9911, Name: "B9911", AppIDs: []int64{8101}}},
				Missing:     []RegionPair{{AppID: 8102, RegionCode: "US"}},
			},
		)
		if err != nil || len(results) != 1 || !results[0] {
			t.Fatalf("entries should commit: results=%v err=%v", results, err)
		}
		if auxRes.TagsErr == nil || auxRes.WriteErr != nil || auxRes.BundleErr != nil || auxRes.MissingErr != nil {
			t.Fatalf("expected only TagsErr, got %+v", auxRes)
		}
		if gateCalls != 1 {
			t.Fatalf("gateCalls=%d want 1", gateCalls)
		}
		var cnt int
		if err := db.QueryRow("SELECT COUNT(*) FROM bundles WHERE bundle_id=9911").Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("bundle should commit despite tags failure: cnt=%d err=%v", cnt, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8102 AND price_status='missing'").Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("missing should commit despite tags failure: cnt=%d err=%v", cnt, err)
		}
	})

	t.Run("bundle_and_missing_failure_isolated", func(t *testing.T) {
		db, _, w := openFreshInvariantDB(t)
		ctx := context.Background()
		if _, err := db.Exec(`CREATE TRIGGER hx_fail_bundle BEFORE INSERT ON bundles BEGIN SELECT RAISE(ABORT, 'bundle fail'); END`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TRIGGER hx_fail_missing BEFORE INSERT ON game_current_prices WHEN NEW.appid=8202 BEGIN SELECT RAISE(ABORT, 'missing fail'); END`); err != nil {
			t.Fatal(err)
		}
		results, auxRes, err := w.UpsertBatchWithAux(ctx,
			[]BatchEntry{{Game: gameData(8201, "G8201"), Prices: []PriceRow{priceRow(8201, "CN", 1200)}}},
			AuxBatch{
				Tags:        map[int64][][2]int64{8201: {{492, 100}}},
				Discoveries: []BundleDiscovery{{BundleID: 9912, Name: "B9912", AppIDs: []int64{8201}}},
				Missing:     []RegionPair{{AppID: 8202, RegionCode: "US"}},
			},
		)
		if err != nil || len(results) != 1 || !results[0] {
			t.Fatalf("entries should commit: results=%v err=%v", results, err)
		}
		if auxRes.WriteErr != nil || auxRes.TagsErr != nil || auxRes.BundleErr == nil || auxRes.MissingErr == nil {
			t.Fatalf("expected BundleErr & MissingErr only, got %+v", auxRes)
		}
		var cnt int
		if err := db.QueryRow("SELECT COUNT(*) FROM game_tags WHERE appid=8201 AND tagid=492").Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("tags should commit despite bundle/missing failure: cnt=%d err=%v", cnt, err)
		}
	})

	t.Run("aux_core_failure_keeps_entries", func(t *testing.T) {
		db, _, w := openFreshInvariantDB(t)
		ctx := context.Background()
		if _, err := db.Exec(`CREATE TRIGGER hx_fail_nongame BEFORE INSERT ON games WHEN NEW.appid=8302 BEGIN SELECT RAISE(ABORT, 'core aux fail'); END`); err != nil {
			t.Fatal(err)
		}
		results, auxRes, err := w.UpsertBatchWithAux(ctx,
			[]BatchEntry{{Game: gameData(8301, "G8301"), Prices: []PriceRow{priceRow(8301, "CN", 1200)}}},
			AuxBatch{
				Types:   map[int64]string{8302: "dlc"},
				Missing: []RegionPair{{AppID: 8303, RegionCode: "US"}},
			},
		)
		if err != nil || len(results) != 1 || !results[0] {
			t.Fatalf("entries should still commit on aux core failure: results=%v err=%v", results, err)
		}
		if auxRes.WriteErr == nil || auxRes.MissingErr == nil {
			t.Fatalf("expected WriteErr and MissingErr when aux core fails, got %+v", auxRes)
		}
		var cnt int
		if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8301").Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("entry price should remain committed: cnt=%d err=%v", cnt, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8303").Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("missing should not run after core failure: cnt=%d err=%v", cnt, err)
		}
	})

	t.Run("slowpath_fallback_preserves_aux", func(t *testing.T) {
		db, _, w := openFreshInvariantDB(t)
		ctx := context.Background()
		broken := gameData(8402, "Bad")
		broken.Name = nil
		gateCalls := 0
		w.onWriteGate = func() { gateCalls++ }

		results, auxRes, err := w.UpsertBatchWithAux(ctx,
			[]BatchEntry{
				{Game: gameData(8401, "Good"), Prices: []PriceRow{priceRow(8401, "CN", 1200)}},
				{Game: broken, Prices: []PriceRow{priceRow(8402, "CN", 900)}},
			},
			AuxBatch{
				Discoveries: []BundleDiscovery{{BundleID: 9914, Name: "SlowBundle", AppIDs: []int64{8401}}},
				Missing:     []RegionPair{{AppID: 8403, RegionCode: "US"}},
			},
		)
		if err != nil {
			t.Fatalf("slowpath fallback should absorb entry failure: %v", err)
		}
		if len(results) != 2 || !results[0] || results[1] {
			t.Fatalf("unexpected results=%v", results)
		}
		if auxRes.WriteErr != nil || auxRes.BundleErr != nil || auxRes.MissingErr != nil {
			t.Fatalf("unexpected aux errors=%+v", auxRes)
		}
		// 1 failed fast-path attempt + 1 slow-path attempt that also commits aux.
		if gateCalls != 2 {
			t.Fatalf("expected 2 WriteGate calls (fast fail + slow+aux), got %d", gateCalls)
		}
		var cnt int
		if err := db.QueryRow("SELECT COUNT(*) FROM bundles WHERE bundle_id=9914").Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("bundle missing after slowpath+aux: cnt=%d err=%v", cnt, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE appid=8403 AND price_status='missing'").Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("missing row missing after slowpath+aux: cnt=%d err=%v", cnt, err)
		}
	})
}

func TestAuxNoPriceIncrementsFailCountAndBlocksAfterMaxRetries(t *testing.T) {
	w, db := newTestWriter(t)
	now := testNow()
	w.Now = func() time.Time { return now }
	w.FxRates = map[string]float64{"CNY": 1.0}
	ctx := context.Background()

	runBatch(t, w, []BatchEntry{{Game: gameData(6102, "已有价格游戏"), Prices: []PriceRow{priceRow(6102, "CN", 19900)}}})

	for i := 1; i <= missingMaxRetries+1; i++ {
		now = now.Add(time.Minute)
		auxRes := w.CommitAuxBatch(ctx, AuxBatch{
			NoPrice: []RegionPair{
				{AppID: 6101, RegionCode: "cn"},
				{AppID: 6102, RegionCode: "cn"},
			},
			Missing: []RegionPair{
				{AppID: 6103, RegionCode: "cn"},
			},
		})
		if auxRes.WriteErr != nil || auxRes.MissingErr != nil {
			t.Fatalf("round %d unexpected aux error: %+v", i, auxRes)
		}

		var st6101, st6102, st6103 string
		var fc6101, fc6102, fc6103 int64
		if err := db.QueryRow(`SELECT price_status, fail_count FROM game_current_prices WHERE appid=6101 AND region_code='CN'`).Scan(&st6101, &fc6101); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT price_status, fail_count FROM game_current_prices WHERE appid=6102 AND region_code='CN'`).Scan(&st6102, &fc6102); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT price_status, fail_count FROM game_current_prices WHERE appid=6103 AND region_code='CN'`).Scan(&st6103, &fc6103); err != nil {
			t.Fatal(err)
		}

		wantStatus := "missing"
		if i >= missingMaxRetries {
			wantStatus = "blocked"
		}
		if fc6101 != int64(i) || st6101 != wantStatus {
			t.Fatalf("round %d appid=6101 got (%s, %d), want (%s, %d)", i, st6101, fc6101, wantStatus, i)
		}
		if fc6102 != int64(i) || st6102 != wantStatus {
			t.Fatalf("round %d appid=6102 got (%s, %d), want (%s, %d)", i, st6102, fc6102, wantStatus, i)
		}
		if fc6103 != 1 || st6103 != "missing" {
			t.Fatalf("round %d transport failure appid=6103 got (%s, %d), want (missing, 1)", i, st6103, fc6103)
		}
	}

	var price6102 int64
	var lastSuccess string
	if err := db.QueryRow(`SELECT price, CAST(last_success_at AS TEXT) FROM game_current_prices WHERE appid=6102 AND region_code='CN'`).Scan(&price6102, &lastSuccess); err != nil {
		t.Fatal(err)
	}
	if price6102 != 19900 || lastSuccess != "2026-10-31 12:30:45.123456" {
		t.Fatalf("expected existing price and last_success_at preserved, got price=%d last_success_at=%s", price6102, lastSuccess)
	}
}

func TestBundleOnlyMissingIncrementsFailCountAndBlocksAfterMaxRetries(t *testing.T) {
	w, db := newTestWriter(t)
	now := testNow()
	w.Now = func() time.Time { return now }
	w.FxRates = map[string]float64{"CNY": 1.0}

	subBundle := int64(888)
	bTrue := true
	cn := "CN"
	cny := "CNY"
	okStatus := "ok"
	pCN := int64(1990)
	entries := []BatchEntry{{
		Game: gameData(6104, "仅捆绑包游戏"),
		Prices: []PriceRow{{
			AppID: 6104, RegionCode: &cn, Currency: &cny,
			Price: &pCN, OriginalPrice: &pCN, SubID: &subBundle,
			IsBundle: &bTrue, PriceStatus: &okStatus,
		}},
	}}

	for i := 1; i <= missingMaxRetries+1; i++ {
		now = now.Add(time.Minute)
		runBatch(t, w, entries)
		row := dumpCurrent(t, db)[0]
		wantStatus := "missing"
		if i >= missingMaxRetries {
			wantStatus = "blocked"
		}
		if row["fail_count"] != int64(i) || row["price_status"] != wantStatus || row["attempt_outcome"] != "success" || row["steam_answer"] != "no_options" {
			t.Fatalf("round %d got (%v, %v, %v, %v), want (%d, %s, success, no_options)",
				i, row["fail_count"], row["price_status"], row["attempt_outcome"], row["steam_answer"], i, wantStatus)
		}
	}
}

func TestFailedCrawlPreservesObservedSubIDsAndNoOptionsClears(t *testing.T) {
	ctx := context.Background()
	w, db := newTestWriter(t)
	now := testNow()
	w.Now = func() time.Time { return now }
	w.FxRates = map[string]float64{"CNY": 1.0}

	ok := priceRow(7101, "CN", 9900)
	ok.Currency = strPtr("CNY")
	ok.SubID = i64Ptr(12345)
	ok.SteamAnswer = strPtr("ok")
	runBatch(t, w, []BatchEntry{{Game: gameData(7101, "Obs"), Prices: []PriceRow{ok}}})

	readObs := func() string {
		t.Helper()
		var obs string
		if err := db.QueryRow(`SELECT COALESCE(observed_sub_ids,'') FROM game_current_prices WHERE appid=7101 AND region_code='CN'`).Scan(&obs); err != nil {
			t.Fatal(err)
		}
		return obs
	}
	if got := readObs(); got != "[12345]" {
		t.Fatalf("initial observed_sub_ids=%q, want [12345]", got)
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Failed currentUpsertSQL must keep [12345]
	if err := upsertCurrentPrices(ctx, conn, []currentRow{{
		observedSubs:   "[]",
		appid:          7101,
		region:         "CN",
		currency:       "CNY",
		status:         "missing",
		attemptOutcome: "failed",
		updatedAt:      FormatNaive(now),
	}}); err != nil {
		t.Fatal(err)
	}
	if got := readObs(); got != "[12345]" {
		t.Fatalf("after failed upsert observed_sub_ids=%q, want [12345]", got)
	}

	// markMissingBatch, markNoPriceBatch, bumpMissingLedger must keep [12345]
	if err := markMissingBatch(ctx, conn, []missingKey{{7101, "CN"}}, FormatNaive(now)); err != nil {
		t.Fatal(err)
	}
	if got := readObs(); got != "[12345]" {
		t.Fatalf("after markMissingBatch observed_sub_ids=%q, want [12345]", got)
	}
	if err := markNoPriceBatch(ctx, conn, []missingKey{{7101, "CN"}}, FormatNaive(now)); err != nil {
		t.Fatal(err)
	}
	if got := readObs(); got != "[12345]" {
		t.Fatalf("after markNoPriceBatch observed_sub_ids=%q, want [12345]", got)
	}
	if err := bumpMissingLedger(ctx, conn, []int64{7101}, map[string]bool{"CN": true}); err != nil {
		t.Fatal(err)
	}
	if got := readObs(); got != "[12345]" {
		t.Fatalf("after bumpMissingLedger observed_sub_ids=%q, want [12345]", got)
	}

	// bumpNoOptionsLedger (steam confirmed no_options) clears to []
	if err := bumpNoOptionsLedger(ctx, conn, []int64{7101}, map[string]bool{"CN": true}); err != nil {
		t.Fatal(err)
	}
	if got := readObs(); got != "[]" {
		t.Fatalf("after bumpNoOptionsLedger observed_sub_ids=%q, want []", got)
	}
}
