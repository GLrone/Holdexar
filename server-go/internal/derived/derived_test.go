package derived

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

var cmpNow = time.Date(2026, 10, 31, 12, 30, 45, 123456000, time.FixedZone("UTC+8", 8*3600))

var testTables = []string{
	`CREATE TABLE games (
	appid BIGINT NOT NULL, name VARCHAR(512) NOT NULL, name_en VARCHAR(512),
	name_cn VARCHAR(512), name_cn_source VARCHAR(20),
	type VARCHAR(20), series_id VARCHAR(100), hl_flag INTEGER NOT NULL,
	pp_flag INTEGER NOT NULL, pp_changed_at DATETIME, min_cny_fen BIGINT,
	diff_fen INTEGER NOT NULL, smart_score FLOAT, is_adult BOOLEAN NOT NULL,
	is_visual_novel BOOLEAN NOT NULL, release_date VARCHAR(50),
	positive_rate INTEGER, positive_reviews INTEGER NOT NULL,
	review_count INTEGER NOT NULL, created_at DATETIME, updated_at DATETIME,
	PRIMARY KEY (appid))`,
	`CREATE TABLE game_current_prices (
	appid BIGINT NOT NULL, region_code VARCHAR(10) NOT NULL, currency VARCHAR(10),
	price BIGINT, original_price BIGINT, discount_percent INTEGER NOT NULL,
	sub_id INTEGER, price_status VARCHAR(20) NOT NULL, fail_count INTEGER NOT NULL,
	cny_fen BIGINT, attempt_outcome VARCHAR(10), updated_at DATETIME,
	PRIMARY KEY (appid, region_code))`,
	`CREATE TABLE game_price_history (
	id INTEGER NOT NULL, appid BIGINT NOT NULL, region_code VARCHAR(10) NOT NULL,
	currency VARCHAR(10), price BIGINT, original_price BIGINT,
	discount_percent INTEGER NOT NULL, sub_id INTEGER, is_gold BOOLEAN NOT NULL,
	version_suffix VARCHAR(100), is_bundle BOOLEAN NOT NULL,
	price_status VARCHAR(20) NOT NULL, cny_fen BIGINT, product_unknown BOOLEAN DEFAULT '0' NOT NULL,
	snapshot_at DATETIME, PRIMARY KEY (id))`,
	`CREATE TABLE app_settings (
	key VARCHAR(64) NOT NULL, value_json JSON, updated_at DATETIME,
	PRIMARY KEY (key))`,
}

func newDerivedDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "derived.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	for _, ddl := range testTables {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
	}
	return db
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("执行 %s 失败: %v", q, err)
	}
}

func insertGame(t *testing.T, db *sql.DB, appid int64, release *string, pr, rc int64) {
	t.Helper()
	mustExec(t, db, `INSERT INTO games (appid, name, type, hl_flag, pp_flag, diff_fen,
		is_adult, is_visual_novel, release_date, positive_rate, positive_reviews,
		review_count) VALUES (?, ?, 'GAME', 0, 0, 0, 0, 0, ?, ?, 0, ?)`,
		appid, fmt.Sprintf("游戏%d", appid), release, pr, rc)
}

func insertCN(t *testing.T, db *sql.DB, id *int64, appid int64, price int64, discount int64, snaps ...[3]int64) {
	t.Helper()
	mustExec(t, db, `INSERT INTO game_current_prices (appid, region_code, currency, price,
		original_price, discount_percent, sub_id, price_status, fail_count, cny_fen,
		attempt_outcome, updated_at) VALUES (?, 'CN', 'CNY', ?, ?, ?, 0, 'ok', 0, ?, 'success', ?)`,
		appid, price, snaps[len(snaps)-1][2], discount, price, cmpNow)
	for _, s := range snaps {
		*id++
		mustExec(t, db, `INSERT INTO game_price_history (id, appid, region_code, currency,
			price, original_price, discount_percent, sub_id, is_gold, is_bundle,
			price_status, cny_fen, snapshot_at) VALUES (?, ?, 'CN', 'CNY', ?, ?, 0, 0, 0, 0,
			'ok', ?, ?)`,
			*id, appid, s[1], s[2], s[1], cmpNow.Add(-time.Duration(s[0])*24*time.Hour))
	}
}

func insertRegion(t *testing.T, db *sql.DB, appid int64, region string, price int64, fen int64) {
	t.Helper()
	mustExec(t, db, `INSERT INTO game_current_prices (appid, region_code, currency, price,
		original_price, discount_percent, sub_id, price_status, fail_count, cny_fen,
		attempt_outcome, updated_at) VALUES (?, ?, 'USD', ?, ?, 0, 0, 'ok', 0, ?, 'success', ?)`,
		appid, region, price, price, fen, cmpNow)
}

func i64(v int64) *int64    { return &v }
func strp(s string) *string { return &s }

func TestUpdatePriceDerivedNilAllAndEmptyNoop(t *testing.T) {
	db := newDerivedDB(t)
	insertGame(t, db, 1, nil, 9000, 100)
	insertRegion(t, db, 1, "US", 100, 725)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if count, err := UpdatePriceDerived(context.Background(), conn, []int64{}, Options{Now: cmpNow}); err != nil || count != 0 {
		t.Fatalf("empty update=%d, %v", count, err)
	}
	var minimum sql.NullInt64
	if err := conn.QueryRowContext(context.Background(), "SELECT min_cny_fen FROM games WHERE appid=1").Scan(&minimum); err != nil || minimum.Valid {
		t.Fatalf("empty update changed minimum: %v, %v", minimum, err)
	}
	if count, err := UpdatePriceDerived(context.Background(), conn, nil, Options{Now: cmpNow}); err != nil || count != 1 {
		t.Fatalf("all update=%d, %v", count, err)
	}
	if err := conn.QueryRowContext(context.Background(), "SELECT min_cny_fen FROM games WHERE appid=1").Scan(&minimum); err != nil || !minimum.Valid || minimum.Int64 != 725 {
		t.Fatalf("all update minimum: %v, %v", minimum, err)
	}
}

func TestSaveScoreBoundaries(t *testing.T) {
	cases := []struct {
		in   *int64
		want float64
	}{
		{nil, 0}, {i64(0), 0}, {i64(-500), 0},
		{i64(200000), 1.0},
		{i64(2000000), 1.0},
	}
	for _, c := range cases {
		if got := SaveScore(c.in); math.Abs(got-c.want) > 1e-12 {
			t.Fatalf("SaveScore(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	want20 := math.Log(2) / math.Log(11)
	if got := SaveScore(i64(2000)); math.Abs(got-want20) > 1e-12 {
		t.Fatalf("SaveScore(¥20) = %v, want %v", got, want20)
	}
}

func TestQualityScoreBoundaries(t *testing.T) {
	if got := QualityScore(nil, i64(100), nil, cmpNow); got != 0.5 {
		t.Fatalf("好评率缺失应为 0.5，实际 %v", got)
	}
	if got := QualityScore(i64(5000), i64(10), nil, cmpNow); math.Abs(got-0.5) > 1e-12 {
		t.Fatalf("50%% 好评应为 0.5，实际 %v", got)
	}
	if got := QualityScore(i64(10000), i64(1000000), nil, cmpNow); got < 0.99 {
		t.Fatalf("十万级满好评应趋近 1，实际 %v", got)
	}
	if got := QualityScore(nil, i64(0), nil, cmpNow); math.Abs(got-0.5) > 1e-12 {
		t.Fatalf("零评价无日期应为 0.5，实际 %v", got)
	}
	if got := QualityScore(nil, i64(0), strp("2030-01-01"), cmpNow); math.Abs(got-0.5) > 1e-12 {
		t.Fatalf("未来日期应为 0.5，实际 %v", got)
	}
	if got := QualityScore(nil, i64(0), strp("not-a-date"), cmpNow); math.Abs(got-0.5) > 1e-12 {
		t.Fatalf("不可解析日期应为 0.5，实际 %v", got)
	}
	wantAge := 730.0 / 365.25 / 2.0
	want := 0.20 + 0.30*math.Exp(-wantAge)
	if got := QualityScore(nil, i64(0), strp("2024-10-31"), cmpNow); math.Abs(got-want) > 1e-12 {
		t.Fatalf("两年零评价应 ≈ %v，实际 %v", want, got)
	}
	if got := QualityScore(nil, i64(0), strp("2000-01-01"), cmpNow); got > 0.21 {
		t.Fatalf("远古零评价应近地板，实际 %v", got)
	}
}

func TestTimingAndFamiliarityBoundaries(t *testing.T) {
	if got := TimingScore(i64(1), nil); got != 0 {
		t.Fatalf("无折扣应 0，实际 %v", got)
	}
	if got := TimingScore(i64(1), i64(0)); got != 0 {
		t.Fatalf("折扣 0 应 0，实际 %v", got)
	}
	for flag, want := range map[int64]float64{1: 1.00, 2: 0.75, 0: 0.35, 3: 0.35} {
		if got := TimingScore(i64(flag), i64(50)); got != want {
			t.Fatalf("TimingScore(hl=%d) = %v, want %v", flag, got, want)
		}
	}
	if got := FamiliarityScore(i64(0)); got != 0 {
		t.Fatalf("零评测熟悉度应 0，实际 %v", got)
	}
	if got := FamiliarityScore(i64(100000)); math.Abs(got-1.0) > 1e-12 {
		t.Fatalf("10 万评测应满分，实际 %v", got)
	}
	if got := FamiliarityScore(i64(999999999)); got != 1.0 {
		t.Fatalf("超上限应封顶 1.0，实际 %v", got)
	}
}

func TestSmartScoreWeightedSum(t *testing.T) {
	got := SmartScore(i64(0), nil, i64(0), i64(0), i64(0), nil, "", "", cmpNow)
	if math.Abs(got-0.34) > 1e-12 {
		t.Fatalf("全零无中文名应 0.34，实际 %v", got)
	}
	full := SmartScore(i64(200000), i64(10000), i64(100000), i64(1), i64(90), strp("2026-10-01"), "", "", cmpNow)
	wantFull := QualityWeightedScore(QualityScore(i64(10000), i64(100000), strp("2026-10-01"), cmpNow), 1, 1, 1)
	if math.Abs(full-wantFull) > 1e-12 || full < 1.06 || full > 1.084 {
		t.Fatalf("全满无中文名应 ≈ %v（上限 1.08），实际 %v", wantFull, full)
	}
	withCN := SmartScore(i64(200000), i64(10000), i64(100000), i64(1), i64(90), strp("2026-10-01"), "赛博朋克 2077", "", cmpNow)
	if math.Abs(withCN-(full+0.003)) > 1e-12 {
		t.Fatalf("有中文名应加 0.003，实际 %v", withCN)
	}
	mixed := SmartScore(i64(200000), i64(10000), i64(100000), i64(1), i64(90), strp("2026-10-01"), "真・三国无双７ with 猛将传", "", cmpNow)
	if math.Abs(mixed-withCN) > 1e-12 {
		t.Fatalf("中英日汉字混排标题应算有中文名，实际 %v", mixed)
	}
}

func TestHasChineseName(t *testing.T) {
	cases := []struct {
		name, nameCN string
		want         bool
	}{
		{"赛博朋克 2077", "", true},
		{"", "黑神话：悟空", true},
		{"ELDEN RING", "艾尔登法环", true},
		{"真・三国无双７ with 猛将传", "", true},
		{"A列車で行こう8", "", true},
		{"3DMark", "3DMark", false},
		{"Portal 2", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		if got := HasChineseName(c.name, c.nameCN); got != c.want {
			t.Fatalf("HasChineseName(%q, %q) = %v，want %v", c.name, c.nameCN, got, c.want)
		}
	}
}

func TestQualityWeightedScoreDemotesMediocreDeals(t *testing.T) {
	// 原价神作（97%/20 万评）应高于平庸新史低（70%/1 千评，省 ¥80、新史低）
	masterpiece := SmartScore(i64(0), i64(9700), i64(200000), i64(0), i64(0), strp("2020-01-01"), "", "", cmpNow)
	mediocreDeal := SmartScore(i64(8000), i64(7000), i64(1000), i64(1), i64(50), strp("2020-01-01"), "", "", cmpNow)
	if masterpiece <= mediocreDeal {
		t.Fatalf("原价神作 %v 应高于平庸新史低 %v", masterpiece, mediocreDeal)
	}
	// 有中文名只加固定小分，不改变名次方向
	withCN := SmartScore(i64(0), i64(9700), i64(200000), i64(0), i64(0), strp("2020-01-01"), "原价神作", "", cmpNow)
	if math.Abs(withCN-masterpiece-0.003) > 1e-12 {
		t.Fatalf("中文名加分应恒为 0.003，实际差 %v", withCN-masterpiece)
	}
}

func runDerived(t *testing.T, db *sql.DB, ids []int64, opts Options) {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("取连接失败: %v", err)
	}
	defer conn.Close()
	if _, err := UpdatePriceDerived(context.Background(), conn, ids, opts); err != nil {
		t.Fatalf("派生执行失败: %v", err)
	}
}

func gameCols(t *testing.T, db *sql.DB, appid int64) (hl, pp int64, changed any, minFen, diff int64, score float64) {
	t.Helper()
	err := db.QueryRow(`SELECT hl_flag, pp_flag, CAST(pp_changed_at AS TEXT),
		COALESCE(min_cny_fen, -1), diff_fen, COALESCE(smart_score, -1)
		FROM games WHERE appid = ?`, appid).
		Scan(&hl, &pp, &changed, &minFen, &diff, &score)
	if err != nil {
		t.Fatalf("读派生列失败: %v", err)
	}
	return
}

func TestPriceHistoryLowMatrix(t *testing.T) {
	db := newDerivedDB(t)
	prev := SetClock(func() time.Time { return cmpNow })
	t.Cleanup(func() { SetClock(prev) })

	var hid int64
	days := func(d int64) string {
		return cmpNow.Add(-time.Duration(d) * 24 * time.Hour).Format("2006-01-02")
	}

	insertGame(t, db, 2001, strp(days(400)), 8000, 500)
	insertCN(t, db, &hid, 2001, 5000, 50, [3]int64{40, 6000, 6000}, [3]int64{10, 5000, 5000})
	insertRegion(t, db, 2001, "US", 999, 999)

	insertGame(t, db, 2002, strp(days(700)), 8000, 500)
	insertCN(t, db, &hid, 2002, 3000, 50,
		[3]int64{60, 3000, 3000}, [3]int64{50, 3000, 3000}, [3]int64{10, 3000, 3000})

	insertGame(t, db, 2003, strp(days(400)), 8000, 500)
	insertCN(t, db, &hid, 2003, 4000, 0, [3]int64{40, 5000, 4000}, [3]int64{10, 4000, 4000})

	insertGame(t, db, 2004, strp(days(400)), 8000, 500)
	insertCN(t, db, &hid, 2004, 3000, 0, [3]int64{40, 2900, 2900}, [3]int64{10, 3000, 3000})

	insertGame(t, db, 2005, strp(days(400)), 8000, 500)
	mustExec(t, db, `INSERT INTO game_current_prices (appid, region_code, currency, price,
		original_price, discount_percent, sub_id, price_status, fail_count, cny_fen,
		attempt_outcome, updated_at) VALUES (2005, 'CN', 'CNY', NULL, NULL, 0, 0,
		'missing', 1, NULL, 'failed', ?)`, cmpNow)
	insertRegion(t, db, 2005, "JP", 1500, 800)

	insertGame(t, db, 2006, strp(days(400)), 8000, 500)
	insertCN(t, db, &hid, 2006, 19900, 0, [3]int64{10, 19900, 19900})

	runDerived(t, db, []int64{2001, 2002, 2003, 2004, 2005, 2006}, Options{Now: cmpNow, History: true})

	if hl, pp, changed, minFen, diff, _ := gameCols(t, db, 2001); hl != 1 || pp != 1 ||
		changed == nil || minFen != 999 || diff != 5000-999 {
		t.Fatalf("2001 应为 新史低+永降+有最低价：hl=%d pp=%d changed=%v min=%d diff=%d",
			hl, pp, changed, minFen, diff)
	}
	if hl, _, _, _, _, _ := gameCols(t, db, 2002); hl != 2 {
		t.Fatalf("2002 应为平史低 2，实际 %d", hl)
	}
	if hl, pp, changed, _, _, _ := gameCols(t, db, 2003); hl != 1 || pp != 0 || changed != nil {
		t.Fatalf("2003 应为史低 1 + 无调价：hl=%d pp=%d changed=%v", hl, pp, changed)
	}
	if hl, pp, _, _, _, _ := gameCols(t, db, 2004); hl != 0 || pp != 2 {
		t.Fatalf("2004 应为非史低 0 + 永涨 2：hl=%d pp=%d", hl, pp)
	}
	if hl, _, _, minFen, diff, _ := gameCols(t, db, 2005); hl != 0 || minFen != 800 || diff != 0 {
		t.Fatalf("2005 无国区价：hl=%d min=%d diff=%d", hl, minFen, diff)
	}
	if _, _, changed, minFen, diff, _ := gameCols(t, db, 2006); changed != nil || minFen != -1 || diff != 0 {
		t.Fatalf("2006 无外区价：changed=%v min=%d diff=%d", changed, minFen, diff)
	}
	_, _, _, _, _, s1 := gameCols(t, db, 2001)
	_, _, _, _, _, s3 := gameCols(t, db, 2003)
	if s1 <= s3 || s1 <= 0 {
		t.Fatalf("评分应 s1(史低+差价) > s3(无折扣) 且为正: %v vs %v", s1, s3)
	}
}

func TestPriceSnapshotNonHistoryKeepsFlags(t *testing.T) {
	db := newDerivedDB(t)
	prev := SetClock(func() time.Time { return cmpNow })
	t.Cleanup(func() { SetClock(prev) })

	insertGame(t, db, 3001, strp("2024-01-01"), 0, 0)
	mustExec(t, db, `UPDATE games SET hl_flag = 2 WHERE appid = 3001`)
	mustExec(t, db, `INSERT INTO game_current_prices (appid, region_code, currency, price,
		original_price, discount_percent, sub_id, price_status, fail_count, cny_fen,
		attempt_outcome, updated_at) VALUES (3001, 'CN', 'CNY', 8800, 9900, 0, 0, 'ok',
		0, 8800, 'success', ?)`, cmpNow)

	runDerived(t, db, []int64{3001}, Options{Now: cmpNow, History: false})
	if hl, _, _, _, diff, _ := gameCols(t, db, 3001); hl != 2 || diff != 0 {
		t.Fatalf("非历史口径应保留 hl 并只刷新分差：hl=%d diff=%d", hl, diff)
	}
}

func TestIsSameSeriesRules(t *testing.T) {
	cases := []struct {
		n1, e1, n2, e2 string
		want           bool
	}{
		{"传送门", "Portal", "传送门 2", "Portal 2", true},
		{"巫师 3：狂猎", "The Witcher 3: Wild Hunt", "巫师", "The Witcher", true},
		{"使命召唤：二战", "Call of Duty: WWII", "使命召唤：先锋", "Call of Duty: Vanguard", true},
		{"FIFA 22", "FIFA 22", "FIFA 23", "FIFA 23", true},
		{"辐射4", "", "辐射：新维加斯", "", true},
		{"塞尔达传说", "The Legend of Zelda", "塞尔达传说", "The Legend of Zelda: TotK", true},
		{"NBA 2K25", "NBA 2K25", "NBA 2K26", "NBA 2K26", true},
		{"赛博朋克2077", "Cyberpunk 2077", "巫师 3", "The Witcher 3", false},
		{"空洞骑士", "Hollow Knight", "丝之歌", "Hollow Knight: Silksong", true},
		{"星露谷物语", "Stardew Valley", "牧场物语", "Story of Seasons", false},
		{"Call of Juarez", "", "Call of Duty", "", false},
		{"Portal", "", "Portal 2", "Portal 2", true},
	}
	for _, c := range cases {
		var e1, e2 *string
		if c.e1 != "" {
			e1 = strp(c.e1)
		}
		if c.e2 != "" {
			e2 = strp(c.e2)
		}
		if got := isSameSeries(c.n1, e1, c.n2, e2); got != c.want {
			t.Fatalf("isSameSeries(%q, %q, %q, %q) = %v, want %v", c.n1, c.e1, c.n2, c.e2, got, c.want)
		}
	}
}

func TestBuildClustersAndSeriesName(t *testing.T) {
	rows := []SeriesRow{
		{AppID: 400, Name: strp("传送门"), NameEn: strp("Portal")},
		{AppID: 401, Name: strp("传送门 2"), NameEn: strp("Portal 2")},
		{AppID: 402, Name: strp("星露谷物语"), NameEn: strp("Stardew Valley")},
		{AppID: 403, Name: strp("巫师"), NameEn: strp("The Witcher")},
		{AppID: 404, Name: strp("巫师 3：狂猎"), NameEn: strp("The Witcher 3: Wild Hunt")},
	}
	clusters := buildClusters(rows, nil)
	if len(clusters) != 2 {
		t.Fatalf("应聚出 2 簇，实际 %d: %+v", len(clusters), clusters)
	}
	byName := map[string][]int64{}
	for _, c := range clusters {
		byName[c.name] = c.ids
	}
	if ids := byName["Portal"]; len(ids) != 2 || ids[0] != 400 || ids[1] != 401 {
		t.Fatalf("Portal 簇成员不符: %v", byName)
	}
	if ids := byName["Witcher"]; len(ids) != 2 {
		t.Fatalf("Witcher 簇成员不符: %v", byName)
	}
}

func TestRefreshSeriesIncremental(t *testing.T) {
	db := newDerivedDB(t)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("取连接失败: %v", err)
	}
	defer conn.Close()

	insert := func(appid int64, name, en string) {
		mustExec(t, db, `INSERT INTO games (appid, name, name_en, type, hl_flag, pp_flag,
			diff_fen, is_adult, is_visual_novel, positive_reviews, review_count)
			VALUES (?, ?, ?, 'GAME', 0, 0, 0, 0, 0, 0, 0)`, appid, name, en)
	}
	insert(5001, "传送门", "Portal")
	insert(5002, "传送门 2", "Portal 2")

	if n, err := RefreshSeries(ctx, conn, map[int64]string{5001: "", 5002: ""}, nil); err != nil || n != 2 {
		t.Fatalf("首轮应更新 2 行: n=%d err=%v", n, err)
	}
	for appid, want := range map[int64]any{5001: "Portal", 5002: "Portal"} {
		var got any
		if err := db.QueryRow("SELECT series_id FROM games WHERE appid=?", appid).Scan(&got); err != nil || got != want {
			t.Fatalf("appid %d series_id = %v (%v)，want %v", appid, got, err, want)
		}
	}
	var version string
	if err := db.QueryRow(
		"SELECT value_json FROM app_settings WHERE key='games.derived_inputs'").Scan(&version); err != nil || version != `{"series": {}}` {
		t.Fatalf("版本应存 {\"series\": {}}: %q (%v)", version, err)
	}

	insert(5003, "星露谷物语", "Stardew Valley")
	if _, err := RefreshSeries(ctx, conn, map[int64]string{5001: "Portal"}, nil); err != nil {
		t.Fatalf("增量刷新失败: %v", err)
	}
	var sid any
	if err := db.QueryRow("SELECT series_id FROM games WHERE appid=5003").Scan(&sid); err != nil || sid != nil {
		t.Fatalf("未受影响行应保持未计算 NULL: %v (%v)", sid, err)
	}

	insert(5004, "传送门 3", "Portal 3")
	if _, err := RefreshSeries(ctx, conn, map[int64]string{5004: ""}, nil); err != nil {
		t.Fatalf("增量刷新失败: %v", err)
	}
	if err := db.QueryRow("SELECT series_id FROM games WHERE appid=5004").Scan(&sid); err != nil || sid != "Portal" {
		t.Fatalf("新邻居应并入 Portal 簇: %v (%v)", sid, err)
	}

	mustExec(t, db, `UPDATE games SET type='DLC', series_id='Portal' WHERE appid=5002`)
	if _, err := RefreshSeries(ctx, conn, map[int64]string{}, nil); err != nil {
		t.Fatalf("清系刷新失败: %v", err)
	}
	if err := db.QueryRow("SELECT series_id FROM games WHERE appid=5002").Scan(&sid); err != nil || sid != "" {
		t.Fatalf("DLC 行应清空系列: %v (%v)", sid, err)
	}
}

func TestSchemaCapabilitiesFollowDDLAndPropagateQueryErrors(t *testing.T) {
	db := newDerivedDB(t)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	features, err := readSchemaCapabilities(ctx, conn)
	if err != nil || features.historyLowState {
		t.Fatalf("expected history_low_state absent, got (%+v, %v)", features, err)
	}
	mustExec(t, db, `ALTER TABLE games ADD COLUMN history_low_state VARCHAR(24)`)
	features, err = readSchemaCapabilities(ctx, conn)
	if err != nil || !features.historyLowState {
		t.Fatalf("expected history_low_state present, got (%+v, %v)", features, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := readSchemaCapabilities(canceled, conn); err == nil {
		t.Fatal("expected error from canceled context on warm cache")
	}
	if _, err := priceSnapshot(canceled, conn, []int64{1}, cmpNow, false); err == nil {
		t.Fatal("expected schema check error propagation in priceSnapshot")
	}
}

func TestSchemaCapabilitiesAreIsolatedAndRollBackWithDDL(t *testing.T) {
	ctx := context.Background()
	openConn := func() *sql.Conn {
		conn, err := newDerivedDB(t).Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	dbA, dbB := openConn(), openConn()
	check := func(conn *sql.Conn, want schemaCapabilities) {
		t.Helper()
		got, err := readSchemaCapabilities(ctx, conn)
		if err != nil || got != want {
			t.Fatalf("schema capabilities=%+v err=%v want %+v", got, err, want)
		}
	}
	exec := func(conn *sql.Conn, query string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	scanInt := func(conn *sql.Conn, query string) int {
		t.Helper()
		var got int
		if err := conn.QueryRowContext(ctx, query).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	check(dbA, schemaCapabilities{})
	check(dbB, schemaCapabilities{})
	exec(dbA, "BEGIN IMMEDIATE")
	exec(dbA, "ALTER TABLE games ADD COLUMN history_low_state TEXT")
	check(dbA, schemaCapabilities{historyLowState: true})
	reused := scanInt(dbA, "PRAGMA schema_version")
	exec(dbA, "ROLLBACK")
	exec(dbA, "CREATE TABLE game_sub_catalog(appid INTEGER)")
	exec(dbB, "CREATE TABLE edition_overrides(appid INTEGER)")
	if scanInt(dbA, "PRAGMA schema_version") != reused || scanInt(dbB, "PRAGMA schema_version") != reused {
		t.Fatal("fixture did not reuse the same schema version across rollback and databases")
	}
	check(dbA, schemaCapabilities{subCatalog: true})
	check(dbB, schemaCapabilities{editionOverride: true})
	before := scanInt(dbA, "SELECT total_changes()")
	check(dbA, schemaCapabilities{subCatalog: true})
	check(dbA, schemaCapabilities{subCatalog: true})
	if got := scanInt(dbA, "SELECT total_changes()"); got != before {
		t.Fatalf("warm cache wrote %d rows", got-before)
	}
}

func TestDerivedSingleSubHistoryLowAndLowestExcludesNonStandard(t *testing.T) {
	db := newDerivedDB(t)
	prev := SetClock(func() time.Time { return cmpNow })
	t.Cleanup(func() { SetClock(prev) })
	mustExec(t, db, `CREATE TABLE game_sub_catalog (
		appid BIGINT NOT NULL, sub_id INTEGER NOT NULL, edition_key VARCHAR(80) NOT NULL DEFAULT '',
		is_bundle BOOLEAN NOT NULL DEFAULT 0, is_upgrade BOOLEAN NOT NULL DEFAULT 0,
		PRIMARY KEY (appid, sub_id))`)

	insertGame(t, db, 9101, strp("2025-01-01"), 9000, 1000)
	// Current CN selling sub=100 at 15000 (50% off from 30000); unlabelled other sub=200 at 9000 must NOT poison hl_flag!
	mustExec(t, db, `INSERT INTO game_current_prices (appid, region_code, currency, price, original_price, discount_percent, sub_id, price_status, fail_count, cny_fen, attempt_outcome, updated_at) VALUES
		(9101, 'CN', 'CNY', 15000, 30000, 50, 100, 'ok', 0, 15000, 'success', ?),
		(9101, 'JP', 'JPY', 500, 500, 0, 300, 'ok', 0, 240, 'success', ?),
		(9101, 'US', 'USD', 1000, 1000, 0, 100, 'ok', 0, 7250, 'success', ?)`, cmpNow, cmpNow, cmpNow)
	mustExec(t, db, `INSERT INTO game_sub_catalog (appid, sub_id, edition_key, is_bundle, is_upgrade) VALUES
		(9101, 100, 'standard', 0, 0),
		(9101, 300, 'upgrade', 0, 1)`)
	mustExec(t, db, `INSERT INTO game_price_history (id, appid, region_code, currency, price, original_price, discount_percent, sub_id, is_gold, is_bundle, price_status, cny_fen, snapshot_at) VALUES
		(1, 9101, 'CN', 'CNY', 30000, 30000, 0, 100, 0, 0, 'ok', 30000, ?),
		(2, 9101, 'CN', 'CNY', 15000, 30000, 50, 100, 0, 0, 'ok', 15000, ?),
		(3, 9101, 'CN', 'CNY', 9000, 9000, 0, 200, 0, 0, 'ok', 9000, ?)`,
		cmpNow.Add(-40*24*time.Hour), cmpNow.Add(-5*24*time.Hour), cmpNow.Add(-20*24*time.Hour))

	runDerived(t, db, []int64{9101}, Options{Now: cmpNow, History: true})
	hl, _, _, minFen, _, _ := gameCols(t, db, 9101)
	if hl != 1 {
		t.Fatalf("sub=200 leaked into sub=100 hl_flag check: hl=%d want 1", hl)
	}
	if minFen != 7250 {
		t.Fatalf("lowest should exclude JP upgrade sub=300 (240) and pick US 7250, got %d", minFen)
	}
}

func TestHistoryLowStatePreservedAcrossLightRefresh(t *testing.T) {
	db := newDerivedDB(t)
	prev := SetClock(func() time.Time { return cmpNow })
	t.Cleanup(func() { SetClock(prev) })
	mustExec(t, db, `ALTER TABLE games ADD COLUMN history_low_state VARCHAR(24)`)
	var hid int64
	insertGame(t, db, 9201, strp("2025-01-01"), 9000, 1000)
	insertRegion(t, db, 9201, "US", 100, 725)
	insertCN(t, db, &hid, 9201, 5000, 50, [3]int64{40, 6000, 6000}, [3]int64{20, 5500, 5500}, [3]int64{10, 5000, 5000})
	runDerived(t, db, []int64{9201}, Options{Now: cmpNow, History: true})
	readState := func() string {
		var state sql.NullString
		if err := db.QueryRow("SELECT history_low_state FROM games WHERE appid=9201").Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state.String
	}
	if got := readState(); got != "recorded_low" {
		t.Fatalf("带历史刷新应写入 recorded_low，got %q", got)
	}
	runDerived(t, db, []int64{9201}, Options{Now: cmpNow, History: false})
	if got := readState(); got != "recorded_low" {
		t.Fatalf("轻量刷新不得把已记录的史低态清零，got %q", got)
	}
}

func TestPriceSnapshotCountsImportedPriceRows(t *testing.T) {
	db := newDerivedDB(t)
	prev := SetClock(func() time.Time { return cmpNow })
	t.Cleanup(func() { SetClock(prev) })

	insertGame(t, db, 9301, strp("2025-01-01"), 9800, 912354)
	mustExec(t, db, `INSERT INTO game_current_prices (appid, region_code, currency, price, original_price, discount_percent, sub_id, price_status, fail_count, cny_fen, attempt_outcome, updated_at) VALUES
		(9301, 'CN', 'CNY', 2880, 2880, 0, 0, 'ok', 0, 2880, 'imported', ?),
		(9301, 'IN', 'INR', 28700, 28700, 0, 0, 'ok', 0, 2066, 'imported', ?),
		(9301, 'UA', 'UAH', 13700, 13700, 0, 0, 'ok', 0, 2038, 'imported', ?)`, cmpNow, cmpNow, cmpNow)

	runDerived(t, db, []int64{9301}, Options{Now: cmpNow})

	_, _, _, minFen, diff, score := gameCols(t, db, 9301)
	if minFen != 2038 || diff != 842 {
		t.Fatalf("导入价格应参与最低价与差价: min=%d diff=%d, want 2038/842", minFen, diff)
	}
	release := "2025-01-01"
	pr, rc, hl, disc := int64(9800), int64(912354), int64(0), int64(0)
	want := SmartScore(&diff, &pr, &rc, &hl, &disc, &release, "游戏9301", "", cmpNow)
	if math.Abs(score-want) > 1e-9 {
		t.Fatalf("smart_score=%v want %v", score, want)
	}
}
