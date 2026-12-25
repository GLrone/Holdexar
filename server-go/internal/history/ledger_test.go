package history

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type testClock struct {
	now time.Time
}

func (c *testClock) Now() time.Time { return c.now }
func (c *testClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func openTestHistory(t *testing.T, opts ...func(*ServiceOptions)) (*Service, *sql.DB, *store.WriteGate, *testClock, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "holdexar.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(store.CurrentSchemaSQL()); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	gate := store.NewWriteGate(db, dbPath)
	clk := &testClock{now: time.Date(2026, 11, 24, 12, 0, 0, 0, timeutil.Beijing)}
	cfg := ServiceOptions{
		DataDir: dir,
		Now:     clk.Now,
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	return New(db, gate, cfg), db, gate, clk, dir
}

func seedRegions(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO crawl_regions(code,name,currency,enabled,sort) VALUES
		('CN','中国','CNY',1,1),
		('US','美国','USD',1,2),
		('AR','阿根廷','USD',0,3)`)
	if err != nil {
		t.Fatalf("seed crawl_regions: %v", err)
	}
}

func seedGame(t *testing.T, db *sql.DB, appid int64, name string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO games(
		appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,
		is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count
	) VALUES(?,?,0,0,0,0,0,0,0,0,0,0,0,0,0)`, appid, name)
	if err != nil {
		t.Fatalf("seed game %d: %v", appid, err)
	}
}

func getTaskByID(t *testing.T, db *sql.DB, id int64) Task {
	t.Helper()
	task, err := scanTask(db.QueryRow(`SELECT `+taskCols+` FROM history_tasks WHERE id=?`, id))
	if err != nil {
		t.Fatalf("query task %d: %v", id, err)
	}
	return task
}

func TestCreateTaskDedupAndActiveUniqueness(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t)
	ctx := context.Background()

	t1, created, err := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if !created || t1.ID == 0 || t1.State != StatePending || t1.Priority != 0 {
		t.Fatalf("unexpected task1: created=%v task=%+v", created, t1)
	}
	if t1.DedupKey != SourceEngineName+":first_fetch:app:730" || t1.CreatedAt != "2026-11-24 12:00:00" {
		t.Fatalf("unexpected metadata: %+v", t1)
	}

	// Same dedupKey+kind across all active states reuses the existing task.
	for _, activeState := range []string{StatePending, StateRunning, StatePartial, StateRetryPending} {
		if _, err := db.Exec(`UPDATE history_tasks SET state=? WHERE id=?`, activeState, t1.ID); err != nil {
			t.Fatal(err)
		}
		dup, created2, err := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
		if err != nil {
			t.Fatalf("CreateTask active state %s: %v", activeState, err)
		}
		if created2 || dup.ID != t1.ID || dup.State != activeState {
			t.Fatalf("expected reuse in state %s, got created=%v dup=%+v", activeState, created2, dup)
		}
	}

	// Partial unique index ux_history_tasks_active enforces uniqueness at SQL level.
	_, err = db.Exec(`INSERT INTO history_tasks(dedup_key,source,kind,scope_json,state,priority,batches_total,created_at,updated_at)
		VALUES(?,?,?,?,'pending',0,1,'2026-11-24 12:00:00','2026-11-24 12:00:00')`,
		t1.DedupKey, SourceEngineName, KindFirstFetch, `[730]`)
	if err == nil {
		t.Fatal("expected ux_history_tasks_active unique violation")
	}

	// Different kind creates a distinct task.
	tInc, createdInc, err := svc.CreateTask(ctx, "app:730", KindIncremental, `[730]`, 1)
	if err != nil || !createdInc || tInc.ID == t1.ID {
		t.Fatalf("expected distinct task for different kind: created=%v task=%+v err=%v", createdInc, tInc, err)
	}

	// Terminal completed/failed allows creating a new task for the same dedupKey+kind.
	clk.Advance(time.Minute)
	if err := svc.Settle(ctx, t1.ID, StateCompleted, 10, ""); err != nil {
		t.Fatal(err)
	}
	t2, created3, err := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	if err != nil || !created3 || t2.ID == t1.ID {
		t.Fatalf("expected new task after completed: created=%v t2=%+v err=%v", created3, t2, err)
	}

	if _, err := db.Exec(`UPDATE history_tasks SET state=? WHERE id=?`, StateFailed, t2.ID); err != nil {
		t.Fatal(err)
	}
	t3, created4, err := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	if err != nil || !created4 || t3.ID == t2.ID {
		t.Fatalf("expected new task after failed: created=%v t3=%+v err=%v", created4, t3, err)
	}
}

func TestSettleTransitionsAndMaxRetries(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t)
	ctx := context.Background()

	// Completed with 0 rows stays terminal completed.
	tZero, _, err := svc.CreateTask(ctx, "app:100", KindFirstFetch, `[100]`, 0)
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(10 * time.Second)
	if err := svc.Settle(ctx, tZero.ID, StateCompleted, 0, ""); err != nil {
		t.Fatal(err)
	}
	gotZero := getTaskByID(t, db, tZero.ID)
	if gotZero.State != StateCompleted || gotZero.RowsStored != 0 || gotZero.FinishedAt == "" || gotZero.LastError != "" {
		t.Fatalf("unexpected zero-row completed task: %+v", gotZero)
	}

	// Partial moves to retry_pending with PARTIAL: prefix and increments retries.
	tPart, _, err := svc.CreateTask(ctx, "app:200", KindFirstFetch, `[200]`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Settle(ctx, tPart.ID, StatePartial, 15, "chunk-1"); err != nil {
		t.Fatal(err)
	}
	gotPart := getTaskByID(t, db, tPart.ID)
	if gotPart.State != StateRetryPending || gotPart.RowsStored != 15 || gotPart.Retries != 1 ||
		gotPart.LastError != "PARTIAL:chunk-1" || gotPart.FinishedAt != "" {
		t.Fatalf("unexpected partial settle: %+v", gotPart)
	}

	// Failed retries up to maxTaskRetries (3), then enters terminal StateFailed.
	tFail, _, err := svc.CreateTask(ctx, "app:300", KindFirstFetch, `[300]`, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < maxTaskRetries; i++ {
		clk.Advance(time.Minute)
		if err := svc.Settle(ctx, tFail.ID, StateFailed, i*2, "boom"); err != nil {
			t.Fatal(err)
		}
		got := getTaskByID(t, db, tFail.ID)
		if got.State != StateRetryPending || got.Retries != i || got.LastError != "FAILED:boom" || got.FinishedAt != "" {
			t.Fatalf("failure %d unexpected state: %+v", i, got)
		}
	}

	clk.Advance(time.Minute)
	if err := svc.Settle(ctx, tFail.ID, StateFailed, 6, "final-boom"); err != nil {
		t.Fatal(err)
	}
	gotFinal := getTaskByID(t, db, tFail.ID)
	if gotFinal.State != StateFailed || gotFinal.Retries != maxTaskRetries ||
		gotFinal.LastError != "final-boom" || gotFinal.FinishedAt == "" || gotFinal.RowsStored != 6 {
		t.Fatalf("terminal failure unexpected state: %+v", gotFinal)
	}

	// Missing task ID is a clean no-op.
	if err := svc.Settle(ctx, 999999, StateFailed, 0, "missing"); err != nil {
		t.Fatalf("Settle missing ID should return nil, got %v", err)
	}
}

func TestResumeStale(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t)
	ctx := context.Background()

	tRun, _, _ := svc.CreateTask(ctx, "app:1", KindFirstFetch, `[1]`, 0)
	tPart, _, _ := svc.CreateTask(ctx, "app:2", KindFirstFetch, `[2]`, 0)
	tPend, _, _ := svc.CreateTask(ctx, "app:3", KindFirstFetch, `[3]`, 0)
	tDone, _, _ := svc.CreateTask(ctx, "app:4", KindFirstFetch, `[4]`, 0)
	if _, err := db.Exec(`UPDATE history_tasks SET state='running' WHERE id=?`, tRun.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE history_tasks SET state='partial',last_error='PARTIAL:x' WHERE id=?`, tPart.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE history_tasks SET state='completed' WHERE id=?`, tDone.ID); err != nil {
		t.Fatal(err)
	}

	clk.Advance(2 * time.Minute)
	n, err := svc.ResumeStale(ctx)
	if err != nil {
		t.Fatalf("ResumeStale: %v", err)
	}
	if n != 2 {
		t.Fatalf("ResumeStale affected = %d, want 2", n)
	}
	if s := getTaskByID(t, db, tRun.ID).State; s != StateRetryPending {
		t.Fatalf("running task state = %s, want retry_pending", s)
	}
	if s := getTaskByID(t, db, tPart.ID).State; s != StateRetryPending {
		t.Fatalf("partial task state = %s, want retry_pending", s)
	}
	if s := getTaskByID(t, db, tPend.ID).State; s != StatePending {
		t.Fatalf("pending task state = %s, want pending", s)
	}
	if s := getTaskByID(t, db, tDone.ID).State; s != StateCompleted {
		t.Fatalf("completed task state = %s, want completed", s)
	}
}

func TestListTasksOrderingAndLimit(t *testing.T) {
	svc, _, _, clk, _ := openTestHistory(t)
	ctx := context.Background()

	empty, err := svc.ListTasks(ctx, 10)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty ListTasks = (%v, %v)", empty, err)
	}

	t1, _, _ := svc.CreateTask(ctx, "app:1", KindFirstFetch, `[1]`, 0)
	clk.Advance(time.Second)
	t2, _, _ := svc.CreateTask(ctx, "app:2", KindFirstFetch, `[2]`, 0)
	t3, _, _ := svc.CreateTask(ctx, "app:3", KindFirstFetch, `[3]`, 0) // same timestamp as t2, higher id

	got, err := svc.ListTasks(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != t3.ID || got[1].ID != t2.ID {
		t.Fatalf("ListTasks(2) = %+v, want [%d, %d]", got, t3.ID, t2.ID)
	}

	// limit <= 0 or > 200 falls back to 50.
	all, err := svc.ListTasks(ctx, 0)
	if err != nil || len(all) != 3 || all[2].ID != t1.ID {
		t.Fatalf("ListTasks(0) = %+v, err=%v", all, err)
	}
	allOver, err := svc.ListTasks(ctx, 999)
	if err != nil || len(allOver) != 3 {
		t.Fatalf("ListTasks(999) = %+v, err=%v", allOver, err)
	}
}

func TestApplyNamesUpdatesGamesAndFTS(t *testing.T) {
	svc, db, _, _, _ := openTestHistory(t)
	ctx := context.Background()

	n, err := svc.ApplyNames(ctx, nil)
	if err != nil || n != 0 {
		t.Fatalf("empty ApplyNames = (%d, %v)", n, err)
	}

	seedGame(t, db, 730, "Counter-Strike 2")
	seedGame(t, db, 570, "Dota 2")
	seedGame(t, db, 100, "App 100")
	seedGame(t, db, 101, "AppID_101")
	seedGame(t, db, 102, "")

	written, err := svc.ApplyNames(ctx, map[int64]string{
		730:    "反恐精英",
		570:    "刀塔二",
		100:    "占位一",
		101:    "占位二",
		102:    "空白名",
		103:    "   ",
		999999: "不存在游戏",
	})
	if err != nil {
		t.Fatalf("ApplyNames: %v", err)
	}
	if written != 5 {
		t.Fatalf("written = %d, want 5", written)
	}

	var name730, cn, src, fts string
	if err := db.QueryRow(`SELECT name, name_cn, name_cn_source FROM games WHERE appid=730`).Scan(&name730, &cn, &src); err != nil {
		t.Fatal(err)
	}
	if name730 != "Counter-Strike 2" || cn != "反恐精英" || src != "community" {
		t.Fatalf("games 730 = (%q, %q, %q)", name730, cn, src)
	}
	for id, want := range map[int64]string{100: "占位一", 101: "占位二", 102: "空白名"} {
		var gotName, gotCN string
		if err := db.QueryRow(`SELECT name, name_cn FROM games WHERE appid=?`, id).Scan(&gotName, &gotCN); err != nil {
			t.Fatal(err)
		}
		if gotName != want || gotCN != want {
			t.Fatalf("fallback game %d = (%q, %q), want %q", id, gotName, gotCN, want)
		}
	}
	if err := db.QueryRow(`SELECT name_bi FROM games_name_fts WHERE appid=730`).Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fts, "反恐") || !strings.Contains(fts, "精英") {
		t.Fatalf("games_name_fts not updated by trigger: %q", fts)
	}
	var score float64
	if err := db.QueryRow(`SELECT smart_score FROM games WHERE appid=730`).Scan(&score); err != nil || math.Abs(score-0.343) > 1e-9 {
		t.Fatalf("中文名写入后应重算智能分 0.343，实际 %v (%v)", score, err)
	}
}

func TestRefreshCoverageAndCoverageFor(t *testing.T) {
	svc, db, _, _, _ := openTestHistory(t)
	ctx := context.Background()
	seedRegions(t, db)

	if err := svc.RefreshCoverage(ctx, nil, "noop"); err != nil {
		t.Fatalf("RefreshCoverage empty: %v", err)
	}

	// 730 has CN history only; 570 has zero history rows anywhere.
	_, err := db.Exec(`INSERT INTO game_price_history(appid,region_code,currency,price,original_price,discount_percent,is_gold,is_bundle,price_status,snapshot_at) VALUES
		(730,'CN','CNY',1000,1000,0,0,0,'ok','2026-11-01 08:00:00'),
		(730,'CN','CNY',500,1000,50,0,0,'ok','2026-11-10 08:00:00')`)
	if err != nil {
		t.Fatal(err)
	}

	// Include duplicate 730 to verify DISTINCT in json_each query.
	if err := svc.RefreshCoverage(ctx, []int64{730, 570, 730}, "引擎批次：completed"); err != nil {
		t.Fatalf("RefreshCoverage: %v", err)
	}

	cov730, err := svc.CoverageFor(ctx, 730)
	if err != nil {
		t.Fatal(err)
	}
	if len(cov730) != 2 {
		t.Fatalf("cov730 len = %d, want 2 (CN partial, US unknown; AR disabled): %+v", len(cov730), cov730)
	}
	if cov730[0].Region != "CN" || cov730[0].State != CoveragePartial ||
		cov730[0].Earliest != "2026-11-01 08:00:00" || cov730[0].Latest != "2026-11-10 08:00:00" {
		t.Fatalf("cov730[0] = %+v", cov730[0])
	}
	if cov730[1].Region != "US" || cov730[1].State != CoverageUnknown || cov730[1].LastRunAt != "" {
		t.Fatalf("cov730[1] = %+v", cov730[1])
	}

	// 0-row appid 570 must still get unknown rows across all enabled regions.
	cov570, err := svc.CoverageFor(ctx, 570)
	if err != nil {
		t.Fatal(err)
	}
	if len(cov570) != 2 || cov570[0].Region != "CN" || cov570[0].State != CoverageUnknown ||
		cov570[1].Region != "US" || cov570[1].State != CoverageUnknown {
		t.Fatalf("cov570 = %+v", cov570)
	}

	// Adding US history for 570 replaces unknown with partial on re-refresh.
	_, err = db.Exec(`INSERT INTO game_price_history(appid,region_code,currency,price,original_price,discount_percent,is_gold,is_bundle,price_status,snapshot_at)
		VALUES(570,'US','USD',1999,1999,0,0,0,'ok','2026-11-15 10:00:00')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshCoverage(ctx, []int64{570}, "引擎批次：completed"); err != nil {
		t.Fatal(err)
	}
	cov570, err = svc.CoverageFor(ctx, 570)
	if err != nil || len(cov570) != 2 || cov570[0].State != CoverageUnknown || cov570[1].State != CoveragePartial {
		t.Fatalf("updated cov570 = (%+v, %v)", cov570, err)
	}

	none, err := svc.CoverageFor(ctx, 999999)
	if err != nil || len(none) != 0 {
		t.Fatalf("CoverageFor missing = (%+v, %v)", none, err)
	}
}

func TestLedgerDBErrors(t *testing.T) {
	svc, db, _, _, _ := openTestHistory(t)
	ctx := context.Background()
	_ = db.Close()

	if _, _, err := svc.CreateTask(ctx, "app:1", KindFirstFetch, `[1]`, 0); err == nil {
		t.Fatal("expected CreateTask error on closed db")
	}
	if err := svc.Settle(ctx, 1, StateCompleted, 0, ""); err == nil {
		t.Fatal("expected Settle error on closed db")
	}
	if _, err := svc.ResumeStale(ctx); err == nil {
		t.Fatal("expected ResumeStale error on closed db")
	}
	if _, err := svc.ListTasks(ctx, 10); err == nil {
		t.Fatal("expected ListTasks error on closed db")
	}
	if _, err := svc.ApplyNames(ctx, map[int64]string{1: "x"}); err == nil {
		t.Fatal("expected ApplyNames error on closed db")
	}
	if err := svc.RefreshCoverage(ctx, []int64{1}, "x"); err == nil {
		t.Fatal("expected RefreshCoverage error on closed db")
	}
	if _, err := svc.CoverageFor(ctx, 1); err == nil {
		t.Fatal("expected CoverageFor error on closed db")
	}
}
