package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

func seedLookup(t *testing.T, svc *Service, appid int64, state string, checkedAt time.Time) {
	t.Helper()
	err := svc.gate.WithWrite(context.Background(), store.PriorityBackground, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(context.Background(), `INSERT INTO game_name_lookup(appid,state,checked_at) VALUES(?,?,?)
			ON CONFLICT(appid) DO UPDATE SET state=excluded.state, checked_at=excluded.checked_at`,
			appid, state, timeutil.FormatSec(checkedAt))
		return e
	})
	if err != nil {
		t.Fatalf("seed lookup %d: %v", appid, err)
	}
}

func lookupState(t *testing.T, db *sql.DB, appid int64) string {
	t.Helper()
	var state string
	if err := db.QueryRow(`SELECT state FROM game_name_lookup WHERE appid=?`, appid).Scan(&state); err != nil {
		t.Fatalf("lookup %d: %v", appid, err)
	}
	return state
}

func TestCollectNameBackfillQueuesEligibleAndDedups(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t)
	ctx := context.Background()
	seedGame(t, db, 730, "Counter-Strike 2")
	seedGame(t, db, 100, "App 100")
	seedGame(t, db, 570, "黑神话：悟空")
	seedGame(t, db, 620, "Portal 2")
	seedGame(t, db, 200, "Old Absent")
	seedGame(t, db, 201, "Recent Absent")
	seedGame(t, db, 202, "Old Failed")
	seedGame(t, db, 203, "Recent Failed")
	if _, err := db.Exec(`UPDATE games SET name_cn='传送门 2', name_cn_source='share' WHERE appid=620`); err != nil {
		t.Fatal(err)
	}
	seedLookup(t, svc, 200, nameLookupAbsent, clk.now.Add(-15*24*time.Hour))
	seedLookup(t, svc, 201, nameLookupAbsent, clk.now.Add(-time.Hour))
	seedLookup(t, svc, 202, nameLookupFailed, clk.now.Add(-2*time.Hour))
	seedLookup(t, svc, 203, nameLookupFailed, clk.now.Add(-10*time.Minute))

	queued, err := svc.CollectNameBackfill(ctx)
	if err != nil {
		t.Fatalf("CollectNameBackfill: %v", err)
	}
	if queued != 4 {
		t.Fatalf("queued = %d, want 4 (100,200,202,730)", queued)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM history_tasks WHERE kind=?`, KindNameBackfill).Scan(&count); err != nil || count != 1 {
		t.Fatalf("name backfill tasks = %d err=%v", count, err)
	}
	var scopeJSON string
	var priority int
	if err := db.QueryRow(`SELECT scope_json, priority FROM history_tasks WHERE kind=?`, KindNameBackfill).Scan(&scopeJSON, &priority); err != nil {
		t.Fatal(err)
	}
	if priority != 5 || scopeJSON != `[100,200,202,730]` {
		t.Fatalf("task priority=%d scope=%s", priority, scopeJSON)
	}
	if visible, err := svc.ListTasks(ctx, 10); err != nil || len(visible) != 0 {
		t.Fatalf("name backfill tasks must stay hidden from ListTasks: %+v err=%v", visible, err)
	}

	if queued2, err := svc.CollectNameBackfill(ctx); err != nil || queued2 != 0 {
		t.Fatalf("repeat scan = (%d, %v), want 0", queued2, err)
	}

	var taskID int64
	if err := db.QueryRow(`SELECT id FROM history_tasks WHERE kind=?`, KindNameBackfill).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	batchPath, err := svc.writeBatchFile(ctx, Task{ID: taskID, Kind: KindNameBackfill, Priority: 5, ScopeJSON: scopeJSON})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(batchPath)
	if err != nil {
		t.Fatal(err)
	}
	var bf batchFile
	if err := json.Unmarshal(raw, &bf); err != nil {
		t.Fatal(err)
	}
	if !bf.NamesOnly || len(bf.AppIDs) != 4 {
		t.Fatalf("batchFile = %+v, want namesOnly with 4 appids", bf)
	}
	normal, _, err := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	if err != nil {
		t.Fatal(err)
	}
	normalBatch, err := svc.writeBatchFile(ctx, normal)
	if err != nil {
		t.Fatal(err)
	}
	rawNormal, err := os.ReadFile(normalBatch)
	if err != nil {
		t.Fatal(err)
	}
	var bfNormal batchFile
	if err := json.Unmarshal(rawNormal, &bfNormal); err != nil {
		t.Fatal(err)
	}
	if bfNormal.NamesOnly {
		t.Fatalf("normal batch unexpectedly namesOnly: %+v", bfNormal)
	}
}

func TestSettleNameBackfillAppliesHanOnlyAndRecordsLookup(t *testing.T) {
	svc, db, _, _, _ := openTestHistory(t)
	ctx := context.Background()
	seedRegions(t, db)
	seedGame(t, db, 730, "Counter-Strike 2")
	seedGame(t, db, 570, "Dota 2")
	seedGame(t, db, 620, "Portal 2")
	seedGame(t, db, 440, "Garry's Mod")
	if _, err := db.Exec(`UPDATE games SET name_cn='已有名', name_cn_source='share' WHERE appid=620`); err != nil {
		t.Fatal(err)
	}
	task, _, err := svc.CreateTask(ctx, "names:settle", KindNameBackfill, `[730,570,620,440]`, 5)
	if err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", task.ID)), engineDoneFile{
		TaskID: task.ID,
		State:  "completed",
		Names: map[int64]string{
			730:    "反恐精英：全球攻势",
			570:    "Dota 2",
			620:    "传送门 2",
			999999: "范围外",
		},
	})

	summary, err := svc.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["collected"] != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	var name730, cn730, src730 string
	if err := db.QueryRow(`SELECT name, COALESCE(name_cn,''), COALESCE(name_cn_source,'') FROM games WHERE appid=730`).Scan(&name730, &cn730, &src730); err != nil {
		t.Fatal(err)
	}
	if name730 != "Counter-Strike 2" || cn730 != "反恐精英：全球攻势" || src730 != "community" {
		t.Fatalf("730 = (%q, %q, %q)", name730, cn730, src730)
	}
	var score730 float64
	if err := db.QueryRow(`SELECT smart_score FROM games WHERE appid=730`).Scan(&score730); err != nil || score730 <= 0 {
		t.Fatalf("730 smart_score = %v err=%v", score730, err)
	}
	var cn570 string
	if err := db.QueryRow(`SELECT COALESCE(name_cn,'') FROM games WHERE appid=570`).Scan(&cn570); err != nil || cn570 != "" {
		t.Fatalf("570 non-Han name must not be written: %q err=%v", cn570, err)
	}
	var cn620, src620 string
	if err := db.QueryRow(`SELECT name_cn, name_cn_source FROM games WHERE appid=620`).Scan(&cn620, &src620); err != nil {
		t.Fatal(err)
	}
	if cn620 != "已有名" || src620 != "share" {
		t.Fatalf("620 existing name must be kept: (%q, %q)", cn620, src620)
	}
	var cn440 string
	if err := db.QueryRow(`SELECT COALESCE(name_cn,'') FROM games WHERE appid=440`).Scan(&cn440); err != nil || cn440 != "" {
		t.Fatal(err)
	}
	wantStates := map[int64]string{730: nameLookupNamed, 570: nameLookupAbsent, 620: nameLookupNamed, 440: nameLookupAbsent}
	for id, want := range wantStates {
		if got := lookupState(t, db, id); got != want {
			t.Fatalf("lookup[%d] = %q, want %q", id, got, want)
		}
	}
	var outOfScope int
	if err := db.QueryRow(`SELECT count(*) FROM game_name_lookup WHERE appid=999999`).Scan(&outOfScope); err != nil || outOfScope != 0 {
		t.Fatalf("out-of-scope appid recorded: %d err=%v", outOfScope, err)
	}
	var coverage int
	if err := db.QueryRow(`SELECT count(*) FROM history_coverage`).Scan(&coverage); err != nil || coverage != 0 {
		t.Fatalf("name backfill must not touch history_coverage: %d err=%v", coverage, err)
	}
	if tk := getTaskByID(t, db, task.ID); tk.State != StateCompleted || tk.RowsStored != 1 {
		t.Fatalf("task = %+v", tk)
	}
}

func TestNameBackfillPartialRecordsFailedAndCoolsDown(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t)
	ctx := context.Background()
	seedGame(t, db, 730, "Counter-Strike 2")
	seedGame(t, db, 570, "Dota 2")
	seedGame(t, db, 440, "Garry's Mod")
	task, _, err := svc.CreateTask(ctx, "names:partial", KindNameBackfill, `[730,570,440]`, 5)
	if err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", task.ID)), engineDoneFile{
		TaskID: task.ID,
		State:  "partial",
		Error:  "批量中文名接口返回 no_data",
		Names:  map[int64]string{730: "反恐精英", 570: "Dota 2"},
	})
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if tk := getTaskByID(t, db, task.ID); tk.State != StateRunning {
		t.Fatalf("task state = %s, want running (partial retried immediately)", tk.State)
	}
	if got := lookupState(t, db, 730); got != nameLookupNamed {
		t.Fatalf("lookup 730 = %q", got)
	}
	if got := lookupState(t, db, 570); got != nameLookupAbsent {
		t.Fatalf("lookup 570 = %q", got)
	}
	if got := lookupState(t, db, 440); got != nameLookupFailed {
		t.Fatalf("lookup 440 = %q", got)
	}
	if queued, err := svc.CollectNameBackfill(ctx); err != nil || queued != 0 {
		t.Fatalf("cooldown scan = (%d, %v), want 0", queued, err)
	}
	clk.Advance(2 * time.Hour)
	if queued, err := svc.CollectNameBackfill(ctx); err != nil || queued != 1 {
		t.Fatalf("post-cooldown scan = (%d, %v), want 1", queued, err)
	}
}

func TestNameBackfillAutoRunsFromTickWithRunner(t *testing.T) {
	binName := "ext-history.exe"
	if runtime.GOOS != "windows" {
		binName = "ext-history"
	}
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "names")
	root := t.TempDir()
	runnerBin := linkOrCopyTestRunner(t, filepath.Join(root, "plugins", "ext-history", binName))
	svc, db, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.InstallRoot = root
		o.ResolvePlugin = func(cap string) (string, bool) {
			if cap == "history" {
				return runnerBin, true
			}
			return "", false
		}
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx := context.Background()
	seedRegions(t, db)
	seedGame(t, db, 730, "Counter-Strike 2")
	seedGame(t, db, 570, "Dota 2")
	seedGame(t, db, 620, "黑神话：悟空")

	if _, err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var taskID int64
	waitForBatches(t, svc)
	if err := db.QueryRow(`SELECT id FROM history_tasks WHERE kind=? AND state=?`, KindNameBackfill, StateCompleted).Scan(&taskID); err != nil {
		t.Fatalf("expected completed name backfill task: %v", err)
	}
	for id, want := range map[int64]string{730: "译名730", 570: "译名570"} {
		var gotCN string
		if err := db.QueryRow(`SELECT COALESCE(name_cn,'') FROM games WHERE appid=?`, id).Scan(&gotCN); err != nil || gotCN != want {
			t.Fatalf("game %d name_cn = %q err=%v, want %q", id, gotCN, err, want)
		}
	}
	var cn620 string
	if err := db.QueryRow(`SELECT COALESCE(name_cn,'') FROM games WHERE appid=620`).Scan(&cn620); err != nil || cn620 != "" {
		t.Fatalf("game 620 must be skipped (Han name): %q err=%v", cn620, err)
	}
	if tk := getTaskByID(t, db, taskID); tk.State != StateCompleted || tk.RowsStored != 2 {
		t.Fatalf("task = %+v", tk)
	}
}
