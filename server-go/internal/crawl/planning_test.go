package crawl

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
	_ "modernc.org/sqlite"
)

func plannerFixture(t *testing.T) *Planner {
	t.Helper()
	path := filepath.Join(t.TempDir(), "planning.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec(store.CurrentSchemaSQL()); err != nil {
		t.Fatal(err)
	}
	return &Planner{DB: db, Gate: store.NewWriteGate(db, path), Now: func() time.Time { return time.Date(2026, 11, 6, 12, 0, 0, 0, time.FixedZone("CST", 8*3600)) }}
}

func planExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func planGame(t *testing.T, db *sql.DB, id int) {
	planExec(t, db, `INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
 VALUES (?,'Game',0,0,0,0,0,0,0,0,0,0,0,0,0)`, id)
}

func TestPlanningRegionsAndScope(t *testing.T) {
	p := plannerFixture(t)
	ctx := context.Background()
	planExec(t, p.DB, `INSERT INTO crawl_regions(code,name,currency,enabled,sort) VALUES ('cn','China','CNY',1,1),('us','US','USD',0,2)`)
	r, err := p.Regions(ctx, nil)
	if err != nil || !reflect.DeepEqual(r, []Region{{"cn", "CNY"}}) {
		t.Fatalf("regions=%v err=%v", r, err)
	}
	r, err = p.Regions(ctx, []string{" US ", "us"})
	if err != nil || !reflect.DeepEqual(r, []Region{{"us", "USD"}}) {
		t.Fatalf("explicit=%v err=%v", r, err)
	}
	if _, err = p.Regions(ctx, []string{"zz"}); err == nil {
		t.Fatal("unknown region accepted")
	}
	planExec(t, p.DB, `UPDATE crawl_regions SET enabled=0`)
	if _, err = p.Regions(ctx, nil); err == nil {
		t.Fatal("disabled all became all regions")
	}
	for _, id := range []int{1, 2, 3, 4, 5, 6} {
		planGame(t, p.DB, id)
	}
	planExec(t, p.DB, `UPDATE games SET free_kind='f2p' WHERE appid=3`)
	planExec(t, p.DB, `INSERT INTO monitor_targets(target_type,target_id) VALUES ('game',1),('game',2),('game',3),('game',4),('game',5)`)
	planExec(t, p.DB, `INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES ('game',1,'favorite',100,1),('game',2,'favorite',100,1),('game',3,'favorite',100,1),('game',4,'owned',40,0),('game',5,'favorite',100,1)`)
	planExec(t, p.DB, `INSERT INTO monitor_exclusions(target_type,target_id,active) VALUES ('game',5,1)`)
	planExec(t, p.DB, `UPDATE games SET hl_flag=1 WHERE appid=2`)
	got, err := p.ResolveScope(ctx, "pool", nil)
	if err != nil || !reflect.DeepEqual(got, []int64{2, 1}) {
		t.Fatalf("pool=%v err=%v", got, err)
	}
	got, err = p.ResolveScope(ctx, "catalog", nil)
	if err != nil || !reflect.DeepEqual(got, []int64{4, 6}) {
		t.Fatalf("catalog=%v err=%v", got, err)
	}
	p.Board = func(context.Context, string) ([]int64, error) { return []int64{1, 4, 6, 7, 7}, nil }
	got, err = p.ResolveScope(ctx, "discounts", nil)
	if err != nil || !reflect.DeepEqual(got, []int64{6, 7}) {
		t.Fatalf("discounts=%v err=%v", got, err)
	}
	got, err = p.ResolveScope(ctx, "specials", nil)
	if err != nil || !reflect.DeepEqual(got, []int64{7}) {
		t.Fatalf("specials=%v err=%v", got, err)
	}
	got, err = p.ResolveScope(ctx, "appids", []int64{3})
	if err != nil || !reflect.DeepEqual(got, []int64{3}) {
		t.Fatalf("explicit=%v err=%v", got, err)
	}
}

func TestPlanningDefaultQueueAndDeferredOrder(t *testing.T) {
	p := plannerFixture(t)
	ctx := context.Background()
	got, err := p.DefaultSpecs(ctx, false)
	want := []Spec{{Kind: "missing"}, {Scope: "pool"}, {Scope: "catalog"}, {Scope: "specials", Kind: "specials_backfill"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("defaults=%#v err=%v", got, err)
	}
	planExec(t, p.DB, `INSERT INTO price_cycles(kind,status,scope,specs_json) VALUES ('manual','partial','all','[{"scope":"pool","kind":"manual","execution":{"state":"deferred"}}]')`)
	got, err = p.DefaultSpecs(ctx, true)
	want = []Spec{{Scope: "pool"}, {Scope: "catalog"}, {Kind: "missing"}, {Scope: "specials", Kind: "specials_backfill"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("prioritized=%#v err=%v", got, err)
	}
	planExec(t, p.DB, `INSERT INTO price_cycles(kind,status,scope,specs_json) VALUES ('scheduled','completed','pool','[{"scope":"pool","execution":{"state":"done"}}]')`)
	planExec(t, p.DB, `INSERT INTO app_settings(key,value_json) VALUES ('proxy.strategy','"proxy_first"')`)
	got, err = p.DefaultSpecs(ctx, false)
	want = []Spec{{Kind: "missing"}, {Scope: "pool"}, {Scope: "catalog"}, {Scope: "specials", Kind: "specials_backfill"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("proxy=%#v err=%v", got, err)
	}
	planExec(t, p.DB, `INSERT INTO app_settings(key,value_json) VALUES ('crawl.catalog_refresh','false')`)
	got, err = p.DefaultSpecs(ctx, false)
	want = []Spec{{Kind: "missing"}, {Scope: "pool"}, {Scope: "discounts", Kind: "discounts"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("proxy catalog off=%#v err=%v", got, err)
	}
	planExec(t, p.DB, `UPDATE app_settings SET value_json='"direct_only"' WHERE key='proxy.strategy'`)
	planExec(t, p.DB, `UPDATE app_settings SET value_json='true' WHERE key='crawl.catalog_refresh'`)
	got, err = p.DefaultSpecs(ctx, false)
	want = []Spec{{Kind: "missing"}, {Scope: "pool"}, {Scope: "catalog"}, {Scope: "specials", Kind: "specials_backfill"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("direct catalog on=%#v err=%v", got, err)
	}
	planExec(t, p.DB, `INSERT INTO price_cycles(kind,status,scope,specs_json) VALUES ('manual','partial','all','[{"scope":"specials","kind":"specials_backfill","execution":{"state":"deferred"}}]')`)
	got, err = p.DefaultSpecs(ctx, true)
	want = []Spec{{Scope: "pool"}, {Scope: "catalog"}, {Kind: "missing"}, {Scope: "specials", Kind: "specials_backfill"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("manual stages=%#v err=%v", got, err)
	}
}

func TestPlanningRecoveryOnlyUnobservedRegions(t *testing.T) {
	p := plannerFixture(t)
	ctx := context.Background()
	for id := 1; id <= 4; id++ {
		planGame(t, p.DB, id)
	}
	planExec(t, p.DB, `UPDATE games SET free_kind='f2p' WHERE appid=3`)
	planExec(t, p.DB, `INSERT INTO monitor_targets(target_type,target_id) VALUES ('game',4)`)
	planExec(t, p.DB, `INSERT INTO monitor_exclusions(target_type,target_id,active) VALUES ('game',4,1)`)
	planExec(t, p.DB, `INSERT INTO price_cycles(id,kind,status,scope) VALUES (1,'manual','cancelled','all')`)
	insertJob := func(status string, cycle any, targets any, skips []string, at string) {
		v := map[string]any{"targetStartedAt": at, "targets": targets}
		if skips != nil {
			v["skipUnits"] = skips
		}
		raw, _ := json.Marshal(v)
		planExec(t, p.DB, `INSERT INTO crawl_jobs(kind,status,cycle_id,stats_json) VALUES ('scheduled',?,?,?)`, status, cycle, string(raw))
	}
	insertJob("failed", nil, map[string]any{"appids": []int{1, 2, 3, 4}, "regions": []string{"CN", "US"}}, nil, "2026-11-06T10:00:00.000000")
	insertJob("stopped", nil, map[string]any{"appids": []int{100}, "regions": []string{"US"}}, nil, "2026-11-06T10:00:00.000000")
	insertJob("interrupted", 1, map[string]any{"appids": []int{101}, "regions": []string{"US"}}, nil, "2026-11-06T10:00:00.000000")
	insertJob("done", nil, map[string]any{}, []string{"2:CN", "2:US"}, "2026-11-06T11:00:00.000000")
	planExec(t, p.DB, `INSERT INTO game_current_prices(appid,region_code,price_status,updated_at,last_success_at,discount_percent,fail_count) VALUES
 (1,'CN','ok','2026-11-06 10:05:00.000000','2026-11-06 10:05:00.000000',0,0),
 (2,'US','missing','2026-11-06 11:59:00.000000',NULL,0,0),
 (5,'CN','blocked','2026-10-29 10:00:00.000000',NULL,0,0),
 (6,'CN','locked','2026-10-01 10:00:00.000000',NULL,0,0),
 (7,'','missing','2026-10-01 10:00:00.000000',NULL,0,0)`)
	got, err := p.Missing(ctx, 4*time.Minute)
	want := []TargetBatch{{AppIDs: []int64{5}, Region: "cn"}, {AppIDs: []int64{1}, Region: "us"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("missing=%#v err=%v", got, err)
	}
	var at string
	if err = p.DB.QueryRow(`SELECT CAST(last_success_at AS TEXT) FROM game_current_prices WHERE appid=1 AND region_code='CN'`).Scan(&at); err != nil || at != "2026-11-06 10:05:00.000000" {
		t.Fatalf("success changed: %q %v", at, err)
	}
}

func TestPlanningRecoveryBatchLimit(t *testing.T) {
	p := plannerFixture(t)
	ids := make([]int, 601)
	for i := range ids {
		ids[i] = i + 1
	}
	raw, _ := json.Marshal(map[string]any{"targetStartedAt": "2026-11-06T10:00:00.000000", "targets": map[string]any{"tasks": []any{map[string]any{"region": "US", "appids": ids}}}})
	planExec(t, p.DB, `INSERT INTO crawl_jobs(kind,status,stats_json) VALUES ('repair','interrupted',?)`, string(raw))
	got, err := p.Missing(context.Background(), 4*time.Minute)
	if err != nil || len(got) != 3 || len(got[0].AppIDs) != 300 || len(got[1].AppIDs) != 300 || len(got[2].AppIDs) != 1 {
		t.Fatalf("batches=%#v err=%v", got, err)
	}
}

func TestPlanningFrozenEmptyScopeSurvivesJSON(t *testing.T) {
	s := Spec{Scope: "pool", ResolvedAppIDs: []int64{}, ResolvedRegions: []string{"cn"}}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got Spec
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ResolvedAppIDs == nil {
		t.Fatalf("frozen empty scope lost: %s", raw)
	}
	var unfrozen map[string]any
	raw, _ = json.Marshal(Spec{Scope: "pool"})
	if err = json.Unmarshal(raw, &unfrozen); err != nil {
		t.Fatal(err)
	}
	if _, exists := unfrozen["resolved_appids"]; exists {
		t.Fatalf("unfrozen scope marked frozen: %s", raw)
	}
}

func TestMissingClearsStaleEmptyRegionRows(t *testing.T) {
	p := plannerFixture(t)
	ctx := context.Background()
	logs := []string{}
	p.Log = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	planExec(t, p.DB, `INSERT INTO game_current_prices(appid,region_code,price_status,updated_at,discount_percent,fail_count) VALUES
 (1001,'','missing','2026-11-05 10:00:00.000000',0,0),
 (1002,'','missing','2026-11-06 11:58:00.000000',0,0),
 (1003,'','blocked','2026-10-01 10:00:00.000000',0,0),
 (1004,'','blocked','2026-11-04 10:00:00.000000',0,0),
 (1005,'cn','missing','2026-11-05 10:00:00.000000',0,0),
 (1006,'cn','blocked','2026-10-01 10:00:00.000000',0,0)`)
	got, err := p.Missing(ctx, 4*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var n1001, n1002, n1003, n1004, n1005, n1006 int
	if err := p.DB.QueryRow(`SELECT
 (SELECT COUNT(*) FROM game_current_prices WHERE appid=1001),
 (SELECT COUNT(*) FROM game_current_prices WHERE appid=1002),
 (SELECT COUNT(*) FROM game_current_prices WHERE appid=1003),
 (SELECT COUNT(*) FROM game_current_prices WHERE appid=1004),
 (SELECT COUNT(*) FROM game_current_prices WHERE appid=1005),
 (SELECT COUNT(*) FROM game_current_prices WHERE appid=1006)`).Scan(&n1001, &n1002, &n1003, &n1004, &n1005, &n1006); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{n1001, n1003} {
		if n != 0 {
			t.Fatalf("过期空区行应被清除")
		}
	}
	for id, n := range map[string]int{"1002": n1002, "1004": n1004, "1005": n1005, "1006": n1006} {
		if n != 1 {
			t.Fatalf("行 %s 应保留（新鲜或非空区）: %d", id, n)
		}
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "已清除 2 行空区") {
		t.Fatalf("删除行数日志缺失: %v", logs)
	}
	for _, batch := range got {
		if batch.Region == "" {
			t.Fatalf("结果集不应含空区: %#v", got)
		}
	}
}

func TestMissingWithAnyCooldownBoundaryAndDedupCap(t *testing.T) {
	p := plannerFixture(t)
	ctx := context.Background()
	raw1, _ := json.Marshal(map[string]any{"targetStartedAt": "2026-11-06T11:50:00.000000", "targets": map[string]any{"appids": []int{10}, "regions": []string{"CN"}}})
	raw2, _ := json.Marshal(map[string]any{"targetStartedAt": "2026-11-06T11:58:00.000000", "targets": map[string]any{"appids": []int{10}, "regions": []string{"CN"}}})
	planExec(t, p.DB, `INSERT INTO crawl_jobs(kind,status,stats_json) VALUES ('scheduled','failed',?),('scheduled','interrupted',?)`, string(raw1), string(raw2))
	planExec(t, p.DB, `INSERT INTO game_current_prices(appid,region_code,price_status,updated_at,last_success_at,discount_percent,fail_count) VALUES
 (10,'CN','ok','2026-11-06 11:55:00.000000','2026-11-06 11:55:00.000000',0,0)`)

	tasks, hasAny, err := p.missingWithAny(ctx, 4*time.Minute)
	if err != nil || len(tasks) != 0 || !hasAny {
		t.Fatalf("cooldown boundary mismatch: tasks=%#v hasAny=%v err=%v", tasks, hasAny, err)
	}
	zeroTasks, zeroAny, err := p.missingWithAny(ctx, 0)
	wantZero := []TargetBatch{{AppIDs: []int64{10}, Region: "cn"}}
	if err != nil || !zeroAny || !reflect.DeepEqual(zeroTasks, wantZero) {
		t.Fatalf("zero cooldown mismatch: tasks=%#v hasAny=%v err=%v", zeroTasks, zeroAny, err)
	}

	// Overlapping large failed/interrupted jobs settle partial units and cap at missingUnitLimit deterministically.
	ids := make([]int64, 5000)
	for i := range ids {
		ids[i] = int64(1000 + i)
	}
	bigJob, _ := json.Marshal(map[string]any{"targetStartedAt": "2026-11-06T10:00:00.000000", "targets": map[string]any{"appids": ids, "regions": []string{"CN", "US"}}})
	skips := make([]string, 0, 1000)
	for i := 0; i < 1000; i++ {
		skips = append(skips, fmt.Sprintf("%d:CN", 1000+i))
	}
	skipJob, _ := json.Marshal(map[string]any{"targetStartedAt": "2026-11-06T10:05:00.000000", "skipUnits": skips})
	planExec(t, p.DB, `INSERT INTO crawl_jobs(kind,status,stats_json) VALUES ('catalog','failed',?),('catalog','interrupted',?),('repair','done',?)`, string(bigJob), string(bigJob), string(skipJob))
	got, hasAny, err := p.missingWithAny(ctx, 4*time.Minute)
	if err != nil || !hasAny {
		t.Fatalf("big job missing failed: hasAny=%v err=%v", hasAny, err)
	}
	total := 0
	for _, b := range got {
		total += len(b.AppIDs)
		for _, id := range b.AppIDs {
			if b.Region == "cn" && id >= 1000 && id < 2000 {
				t.Fatalf("skipped unit %d:cn returned", id)
			}
		}
	}
	if total != missingUnitLimit {
		t.Fatalf("expected capped %d units, got %d", missingUnitLimit, total)
	}
}

func TestMissingExcludesRemovedAndNonPriceableTypes(t *testing.T) {
	p := plannerFixture(t)
	ctx := context.Background()
	types := map[int]string{
		10: "GAME",
		11: "DLC",
		12: "GAME", // removed_at set
		13: "COMING_SOON",
		14: "MUSIC",
		15: "DEMO",
		16: "MOD",
		17: "TOOL",
		18: "demo",
	}
	for id, typ := range types {
		planExec(t, p.DB, `INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
 VALUES (?,'Game',?,0,0,0,0,0,0,0,0,0,0,0,0,0)`, id, typ)
		planExec(t, p.DB, `INSERT INTO game_current_prices(appid,region_code,price_status,updated_at,discount_percent,fail_count)
 VALUES (?,'CN','missing','2026-11-06 10:00:00.000000',0,1)`, id)
	}
	planExec(t, p.DB, `UPDATE games SET removed_at='2026-11-01 00:00:00.000000' WHERE appid=12`)

	got, err := p.Missing(ctx, 4*time.Minute)
	want := []TargetBatch{{AppIDs: []int64{10, 11}, Region: "cn"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("missing=%#v want=%#v err=%v", got, want, err)
	}
}

func TestRepairUsesLastAttemptAlongsideSavedPrices(t *testing.T) {
	p := plannerFixture(t)
	defer p.Gate.Close()
	planExec(t, p.DB, `INSERT INTO game_current_prices(appid,region_code,price_status,attempt_outcome,updated_at,discount_percent,fail_count) VALUES
 (1,'CN','ok','failed','2026-11-06 11:40:00',0,0),
 (2,'US','locked','failed','2026-11-06 11:40:00',0,0),
 (3,'CN','ok','success','2026-11-06 11:40:00',0,0),
 (4,'US','ok','failed','2026-11-06 11:59:00',0,0),
 (5,'CN','blocked','failed','2026-11-06 11:40:00',0,5)`)
	auto, err := p.Missing(t.Context(), 4*time.Minute)
	if err != nil || !reflect.DeepEqual(auto, []TargetBatch{{[]int64{1}, "cn"}, {[]int64{2}, "us"}}) {
		t.Fatalf("auto=%v err=%v", auto, err)
	}
	manual, err := p.Missing(t.Context(), 0)
	if err != nil || !reflect.DeepEqual(manual, []TargetBatch{{[]int64{1}, "cn"}, {[]int64{2, 4}, "us"}}) {
		t.Fatalf("manual=%v err=%v", manual, err)
	}
}

func TestManualRepairPlansAllFailedAndAbsentEnabledRegions(t *testing.T) {
	p := plannerFixture(t)
	defer p.Gate.Close()
	planGame(t, p.DB, 42)
	planGame(t, p.DB, 43)
	planExec(t, p.DB, `UPDATE games SET type='GAME';
 UPDATE games SET free_kind='f2p' WHERE appid=43;
 INSERT OR REPLACE INTO crawl_regions(code,name,currency,enabled,sort) VALUES('cn','China','CNY',1,1),('hk','HK','HKD',1,2),('us','US','USD',0,3);
 INSERT INTO game_current_prices(appid,region_code,price,price_status,attempt_outcome,updated_at,discount_percent,fail_count)
 VALUES (42,'CN',0,'ok','success','2026-11-06 11:40:00',0,0),(43,'CN',0,'ok','success','2026-11-06 11:40:00',0,0);
 WITH RECURSIVE ids(i) AS (SELECT 1000 UNION ALL SELECT i+1 FROM ids WHERE i<9000)
 INSERT INTO game_current_prices(appid,region_code,price_status,attempt_outcome,updated_at,discount_percent,fail_count)
 SELECT i,'CN','ok','failed','2026-11-06 11:40:00',0,0 FROM ids`)
	tasks, _, err := p.planMissing(t.Context(), 0, true)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, task := range tasks {
		if len(task.AppIDs) > 300 {
			t.Fatal("oversized batch")
		}
		if task.Region != "cn" && (task.Region != "hk" || !reflect.DeepEqual(task.AppIDs, []int64{42})) {
			t.Fatalf("unexpected %v", task)
		}
		count += len(task.AppIDs)
	}
	if count != 8002 {
		t.Fatalf("targets=%d", count)
	}
}

func TestWeeklyRotation(t *testing.T) {
	p := plannerFixture(t)
	for i := 1; i <= 56; i++ {
		planGame(t, p.DB, i)
	}
	planExec(t, p.DB, `UPDATE games SET type='GAME',positive_rate=9000,header_image='x',developers='["Dev"]',publishers='["Pub"]',updated_at='2025-01-01' WHERE appid<56`)
	planExec(t, p.DB, `UPDATE games SET updated_at='2026-01-01' WHERE appid=56`)
	planExec(t, p.DB, `INSERT INTO app_settings(key,value_json) VALUES ('discovery.config','{"catalogDays":1,"missingFirst":false}')`)
	if ids, err := p.weeklyCatalog(t.Context(), 6); err != nil || len(ids) != 14 || ids[0] != 1 {
		t.Fatalf("custom rotation %v %v", ids, err)
	}
	planExec(t, p.DB, `UPDATE app_settings SET value_json='{}' WHERE key='discovery.config'`)
	seen := map[int64]bool{}
	for i := 0; i < 28; i++ {
		ids, err := p.weeklyCatalog(t.Context(), 6)
		if err != nil || len(ids) != 2 || (i == 0 && ids[0] != 56) {
			t.Fatalf("round %d: %v %v", i, ids, err)
		}
		for _, id := range ids {
			if seen[id] {
				t.Fatalf("repeat %d", id)
			}
			seen[id] = true
		}
		planExec(t, p.DB, `INSERT INTO price_cycles(kind,status,scope,started_at,specs_json) VALUES('scheduled','partial','pool',?,?)`, timestamp(p.planNow()), jsonString([]Spec{{Scope: "catalog", ResolvedAppIDs: ids, Execution: map[string]any{"state": "done"}}}))
	}
}
