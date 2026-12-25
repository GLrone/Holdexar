package derived

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"holdexar/server-go/internal/serieskey"
	"holdexar/server-go/internal/store"
)

const insertSeriesFixtureSQL = `INSERT INTO games (appid, name, name_en, type, series_id,
	family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult,
	is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
	SELECT appid, name, name_en, type, series_id, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0 FROM fixture`

func openSeriesFixture(t testing.TB, size int) *sql.DB {
	t.Helper()
	db, err := store.OpenWrite(filepath.Join(t.TempDir(), "series.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`WITH fixture(appid, name, name_en, type, series_id) AS (VALUES
		(1, '核心危机', 'Crisis Core Final Fantasy VII', 'GAME', NULL),
		(2, '最终幻想', 'Final Fantasy VIII', 'GAME', 'OldFantasy'),
		(3, '不相关', 'Unrelated Former Member', NULL, 'OldFantasy'),
		(4, '晨星计划：甲', 'Unrelated Morning', 'GAME', NULL),
		(5, '晨星计划：乙', 'Independent Evening', 'GAME', NULL),
		(6, '翻译甲', 'Orchard Lighthouse Expedition', 'GAME', NULL),
		(7, '另译乙', 'Birchard Lighthouse Expedition', 'GAME', NULL),
		(8, '特典', 'Special Demo', 'DEMO', 'PreviousOverride'),
		(9, '旧成员', 'Unrelated Previous Override Member', 'GAME', 'PreviousOverride'),
		(10, '任意', 'Unrelated Changed Identity', 'DLC', 'Retired'),
		(11, '传送门', 'Portal', 'GAME', 'Retired'),
		(12, '传送门二', 'Portal 2', 'GAME', 'Retired'),
		(13, '最终幻想特典', 'Final Fantasy Spin-Off', 'DEMO', 'Stray'),
		(14, '最终幻想其他', 'Final Fantasy Extras', 'DLC', 'Stray'),
		(15, '晨星计划：丙', 'Another Title', NULL, NULL),
		(16, '非游戏', 'Not a Game', 'DLC', 'Preserve'))
		` + insertSeriesFixtureSQL); err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if _, err := db.Exec(`WITH RECURSIVE ints(id) AS (
			SELECT 1000 UNION ALL SELECT id + 1 FROM ints WHERE id < ?),
			fixture AS (SELECT id AS appid, 'Game' || id AS name, NULL AS name_en,
				'GAME' AS type, NULL AS series_id FROM ints) `+insertSeriesFixtureSQL, 999+size); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestIndexedSeriesRefreshIncludesLegacyNeighborsAndGroups(t *testing.T) {
	db := openSeriesFixture(t, 2000)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	overrides := map[string][]int64{"Handpicked": {6, 8}, "Extras": {13}}
	changed := map[int64]string{1: "", 4: "", 6: "", 10: "Retired", 17: "OldFantasy"}
	if err := SaveInputVersion(ctx, conn, cmpNow, overrides); err != nil {
		t.Fatal(err)
	}
	affected, err := loadAffectedSeriesRows(ctx, conn, changed, overrides, seriesOverrideIDs(overrides))
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, row := range affected {
		ids = append(ids, row.AppID)
	}
	slices.Sort(ids)
	wantIDs := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 12, 13, 15}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("affected apps=%v, want %v", ids, wantIDs)
	}
	if _, err := RefreshSeries(ctx, conn, changed, overrides); err != nil {
		t.Fatal(err)
	}
	wantGroups := map[int64]any{1: "Extras", 2: "Extras", 3: "", 6: "Handpicked", 7: "Handpicked",
		8: "Handpicked", 9: "", 10: "", 11: "Portal", 12: "Portal", 13: "Extras",
		14: "Stray", 16: "Preserve", 1000: nil}
	for id, want := range wantGroups {
		var got any
		if err := conn.QueryRowContext(ctx, "SELECT series_id FROM games WHERE appid=?", id).Scan(&got); err != nil || got != want {
			t.Errorf("app %d series=%v err=%v want %v", id, got, err, want)
		}
	}
}

func TestSeriesCandidateQueryUsesAllBucketIndexes(t *testing.T) {
	db := openSeriesFixture(t, 1000)
	buckets := map[seriesBucket][]SeriesRow{
		{serieskey.EnglishFirst, "final"}: nil, {serieskey.EnglishSecond, "fantasy"}: nil, {serieskey.ChineseFirst, "晨星"}: nil,
	}
	for _, check := range []struct {
		cond string
		args []any
		want []string
	}{
		{cond: "series_id IN (" + jsonValuesSQL + ")", args: []any{`["OldFantasy"]`}, want: []string{"ix_games_series_id"}},
		{cond: "appid IN (" + jsonValuesSQL + ")", args: []any{`[1,2]`}, want: []string{"sqlite_autoindex_games_1"}},
	} {
		assertSeriesQueryPlan(t, db, check.cond, check.args, check.want)
	}
	cond, args := seriesBucketCondition(buckets)
	assertSeriesQueryPlan(t, db, cond, args, []string{"ix_games_series_en ", "ix_games_series_en2 ", "ix_games_series_cn "})
}

func assertSeriesQueryPlan(t *testing.T, db *sql.DB, cond string, args []any, indexes []string) {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+seriesRowsSQL+cond, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
		if strings.HasPrefix(detail, "SCAN games") {
			t.Errorf("candidate query scans the catalog: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, index := range indexes {
		if !slices.ContainsFunc(details, func(detail string) bool { return strings.Contains(detail, index) }) {
			t.Errorf("missing %q in query plan %v", index, details)
		}
	}
}

func BenchmarkSeriesCandidateReads(b *testing.B) {
	db := openSeriesFixture(b, 20000)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()
	b.Run("Catalog", func(b *testing.B) {
		for b.Loop() {
			if _, err := loadAllSeriesRows(ctx, conn, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Incremental", func(b *testing.B) {
		for b.Loop() {
			if _, err := loadAffectedSeriesRows(ctx, conn, map[int64]string{1: ""}, nil, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}
