package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"holdexar/server-go/internal/timeutil"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE"); mode != "" {
		os.Exit(runTestHistoryHelper(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runTestHistoryHelper(mode string, args []string) int {
	var batchPath, dataDir string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--batch":
			if i+1 < len(args) {
				batchPath = args[i+1]
				i++
			}
		case "--data-dir":
			if i+1 < len(args) {
				dataDir = args[i+1]
				i++
			}
		}
	}
	if batchPath == "" || dataDir == "" {
		fmt.Fprintf(os.Stderr, "missing flags: batch=%q dataDir=%q\n", batchPath, dataDir)
		return 2
	}
	logEntry := fmt.Sprintf("%s|%s\n", batchPath, dataDir)
	if f, err := os.OpenFile(filepath.Join(dataDir, "invocations.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		_, _ = f.WriteString(logEntry)
		_ = f.Close()
	}

	switch mode {
	case "fail":
		fmt.Fprintln(os.Stderr, "runner stderr boom")
		return 2
	case "fail-stdout":
		fmt.Fprintln(os.Stdout, `{"ok":false,"state":"failed","error":"upstream dial timeout"}`)
		return 1
	case "slow":
		runningDir := filepath.Join(dataDir, "running")
		_ = os.MkdirAll(runningDir, 0o755)
		if err := os.Rename(batchPath, filepath.Join(runningDir, filepath.Base(batchPath))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		_ = os.WriteFile(filepath.Join(dataDir, "started.flag"), []byte("1"), 0o644)
		time.Sleep(30 * time.Second)
		return 0
	case "ok":
		raw, err := os.ReadFile(batchPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read batch: %v\n", err)
			return 1
		}
		var bf batchFile
		if err := json.Unmarshal(raw, &bf); err != nil {
			fmt.Fprintf(os.Stderr, "parse batch: %v\n", err)
			return 1
		}
		runningDir := filepath.Join(dataDir, "running")
		doneDir := filepath.Join(dataDir, "done")
		_ = os.MkdirAll(runningDir, 0o755)
		_ = os.MkdirAll(doneDir, 0o755)
		runPath := filepath.Join(runningDir, filepath.Base(batchPath))
		_ = os.Rename(batchPath, runPath)

		price := int64(16800)
		obs := make([]DoneObservation, 0, len(bf.AppIDs))
		for _, id := range bf.AppIDs {
			obs = append(obs, DoneObservation{
				AppID:    id,
				Region:   "CN",
				Date:     "2026-11-23",
				PriceFen: &price,
				Currency: "CNY",
			})
		}
		donePayload := engineDoneFile{
			TaskID:       bf.TaskID,
			State:        "completed",
			Rows:         int64(len(obs)),
			Observations: obs,
		}
		doneRaw, _ := json.Marshal(donePayload)
		if err := os.WriteFile(filepath.Join(doneDir, fmt.Sprintf("task-%d.json", bf.TaskID)), doneRaw, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write done: %v\n", err)
			return 1
		}
		_ = os.Remove(runPath)
		return 0
	case "names":
		raw, err := os.ReadFile(batchPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read batch: %v\n", err)
			return 1
		}
		var bf batchFile
		if err := json.Unmarshal(raw, &bf); err != nil {
			fmt.Fprintf(os.Stderr, "parse batch: %v\n", err)
			return 1
		}
		if !bf.NamesOnly {
			fmt.Fprintln(os.Stderr, "expected namesOnly batch")
			return 2
		}
		doneDir := filepath.Join(dataDir, "done")
		_ = os.MkdirAll(doneDir, 0o755)
		names := make(map[int64]string, len(bf.AppIDs))
		for _, id := range bf.AppIDs {
			names[id] = fmt.Sprintf("译名%d", id)
		}
		doneRaw, _ := json.Marshal(engineDoneFile{TaskID: bf.TaskID, State: "completed", Names: names})
		if err := os.WriteFile(filepath.Join(doneDir, fmt.Sprintf("task-%d.json", bf.TaskID)), doneRaw, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write done: %v\n", err)
			return 1
		}
		return 0
	default:
		return 2
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNewDefaultsToBeijingTimeAndOptions(t *testing.T) {
	_, db, gate, _, dir := openTestHistory(t)
	svc := New(nil, nil, ServiceOptions{
		DB:      db,
		Gate:    gate,
		DataDir: dir,
	})
	if svc.PendingDir() != filepath.Join(dir, "history", "pending") ||
		svc.RunningDir() != filepath.Join(dir, "history", "running") ||
		svc.DoneDir() != filepath.Join(dir, "history", "done") {
		t.Fatalf("unexpected handshake dirs: %s / %s / %s", svc.PendingDir(), svc.RunningDir(), svc.DoneDir())
	}
	if svc.batchSize != 24 || svc.staleSeconds != 1800 {
		t.Fatalf("unexpected defaults: batchSize=%d staleSeconds=%d", svc.batchSize, svc.staleSeconds)
	}

	before := timeutil.Now().Add(-2 * time.Second)
	task, created, err := svc.CreateTask(context.Background(), "app:730", KindFirstFetch, `[730]`, 0)
	if err != nil || !created {
		t.Fatalf("CreateTask failed: created=%v err=%v", created, err)
	}
	after := timeutil.Now().Add(2 * time.Second)

	parsed, err := time.ParseInLocation("2006-01-02 15:04:05", task.CreatedAt, timeutil.Beijing)
	if err != nil {
		t.Fatalf("parse CreatedAt %q: %v", task.CreatedAt, err)
	}
	if parsed.Before(before) || parsed.After(after) {
		t.Fatalf("CreatedAt %q not in Beijing window [%v, %v]", task.CreatedAt, before, after)
	}
}

func TestEnqueueAppAndCollectUncovered(t *testing.T) {
	svc, db, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.BatchSize = 2
	})
	ctx := context.Background()

	// EnqueueApp P0 priority and active dedup.
	task, created, err := svc.EnqueueApp(ctx, 730)
	if err != nil || !created || task.Priority != 0 || task.ScopeJSON != "[730]" {
		t.Fatalf("EnqueueApp = (%+v, %v, %v)", task, created, err)
	}
	dup, created2, err := svc.EnqueueApp(ctx, 730)
	if err != nil || created2 || dup.ID != task.ID {
		t.Fatalf("EnqueueApp dup = (%+v, %v, %v)", dup, created2, err)
	}

	// Seed monitor targets/sources: 101 & 102 uncovered, 103 has community history, 104 has coverage, 105 inactive, 106 bundle, 107 only steam history (must be collected!).
	_, err = db.Exec(`
		INSERT INTO monitor_targets(id,target_type,target_id) VALUES
			(1,'game',101),(2,'game',102),(3,'game',103),(4,'game',104),(5,'game',105),(6,'bundle',106),(7,'game',107);
		INSERT INTO monitor_sources(id,target_type,target_id,source,priority,active) VALUES
			(1,'game',101,'manual',1,1),
			(2,'game',102,'wishlist',2,1),
			(3,'game',103,'manual',1,1),
			(4,'game',104,'manual',1,1),
			(5,'game',105,'manual',1,0),
			(6,'bundle',106,'manual',1,1),
			(7,'game',107,'manual',1,1);
		INSERT INTO game_price_history(appid,region_code,currency,price,original_price,discount_percent,is_gold,is_bundle,price_status,source,snapshot_at)
			VALUES
				(103,'CN','CNY',100,100,0,0,0,'ok','community','2026-11-24 10:00:00'),
				(107,'CN','CNY',200,200,0,0,0,'ok','steam','2026-11-24 10:00:00');
		INSERT INTO history_coverage(appid,region_code,product,source,state,updated_at)
			VALUES(104,'CN','standard','external-history','unknown','2026-11-24 10:00:00');
	`)
	if err != nil {
		t.Fatal(err)
	}

	swept, err := svc.CollectUncovered(ctx)
	if err != nil || swept != 2 {
		t.Fatalf("CollectUncovered = (%d, %v), want 2", swept, err)
	}

	// Second sweep while pool task is active deduplicates cleanly, and picks up remaining uncovered 107.
	swept2, err := svc.CollectUncovered(ctx)
	if err != nil || swept2 != 0 {
		t.Fatalf("CollectUncovered repeat = (%d, %v), want 0", swept2, err)
	}

	// Mark 101 & 102 covered and complete first pool task, then verify 107 (with only steam history) is picked up.
	tasksBefore, _ := svc.ListTasks(ctx, 10)
	for _, tk := range tasksBefore {
		if tk.Priority == 2 {
			if err := svc.Settle(ctx, tk.ID, StateCompleted, 0, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO history_coverage(appid,region_code,product,source,state,updated_at) VALUES
		(101,'CN','standard','external-history','unknown','2026-11-24 10:00:00'),
		(102,'CN','standard','external-history','unknown','2026-11-24 10:00:00')`); err != nil {
		t.Fatal(err)
	}
	swept3, err := svc.CollectUncovered(ctx)
	if err != nil || swept3 != 1 {
		t.Fatalf("CollectUncovered steam-only game 107 = (%d, %v), want 1", swept3, err)
	}

	tasks, err := svc.ListTasks(ctx, 10)
	if err != nil || len(tasks) != 3 {
		t.Fatalf("expected 3 tasks total, got %+v err=%v", tasks, err)
	}
	var poolTask, steamOnlyTask Task
	for _, tk := range tasks {
		if tk.DedupKey == SourceEngineName+":first_fetch:pool:101-102" {
			poolTask = tk
		}
		if tk.DedupKey == SourceEngineName+":first_fetch:pool:107" {
			steamOnlyTask = tk
		}
	}
	if poolTask.Priority != 2 || poolTask.ScopeJSON != "[101,102]" || steamOnlyTask.ScopeJSON != "[107]" {
		t.Fatalf("unexpected pool tasks: pool=%+v steamOnly=%+v", poolTask, steamOnlyTask)
	}

	// Single-region task writes only that region to batch file.
	regTask, regCreated, err := svc.EnqueueAppRegion(ctx, 730, "cn")
	if err != nil || !regCreated || regTask.DedupKey != SourceEngineName+":first_fetch:app:730:CN" {
		t.Fatalf("EnqueueAppRegion = (%+v, %v, %v)", regTask, regCreated, err)
	}
	batchPath, err := svc.writeBatchFile(ctx, regTask)
	if err != nil {
		t.Fatal(err)
	}
	rawBatch, err := os.ReadFile(batchPath)
	if err != nil {
		t.Fatal(err)
	}
	var bf batchFile
	if err := json.Unmarshal(rawBatch, &bf); err != nil {
		t.Fatal(err)
	}
	if len(bf.Regions) != 1 || bf.Regions[0] != "cn" {
		t.Fatalf("single-region batch regions = %v, want [cn]", bf.Regions)
	}
}

func TestDispatchPendingSkipsExistingFilesInAllDirs(t *testing.T) {
	var logs []string
	svc, db, _, _, dir := openTestHistory(t, func(o *ServiceOptions) {
		o.Proxy = func(context.Context) (string, error) { return "http://127.0.0.1:7890", nil }
		o.Log = func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }
	})
	ctx := context.Background()

	tPend, _, _ := svc.CreateTask(ctx, "app:1", KindFirstFetch, `[1]`, 0)
	tRun, _, _ := svc.CreateTask(ctx, "app:2", KindFirstFetch, `[2]`, 0)
	tDone, _, _ := svc.CreateTask(ctx, "app:3", KindFirstFetch, `[3]`, 0)
	tFresh, _, _ := svc.CreateTask(ctx, "app:4", KindFirstFetch, `[4,5]`, 0)

	if _, err := db.Exec(`UPDATE history_tasks SET state='running' WHERE id IN (?,?)`, tRun.ID, tDone.ID); err != nil {
		t.Fatal(err)
	}

	// Seed existing task-<id>.json in pending/, running/, and done/.
	pendFile := filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tPend.ID))
	runFile := filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d.json", tRun.ID))
	doneFile := filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tDone.ID))
	for _, p := range []string{pendFile, runFile, doneFile} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"sentinel":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := svc.dispatchPending(ctx); err != nil {
		t.Fatalf("dispatchPending: %v", err)
	}

	// Only tFresh should be newly written to pending/, and running/done tasks must NOT be re-dispatched.
	for _, id := range []int64{tRun.ID, tDone.ID} {
		p := filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", id))
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("task %d should NOT be re-dispatched while file exists in running/done", id)
		}
	}
	rawSentinel, err := os.ReadFile(pendFile)
	if err != nil || string(rawSentinel) != `{"sentinel":true}` {
		t.Fatalf("pending file for task %d was overwritten: %q err=%v", tPend.ID, rawSentinel, err)
	}

	freshPath := filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tFresh.ID))
	rawFresh, err := os.ReadFile(freshPath)
	if err != nil {
		t.Fatalf("expected batch file for fresh task %d: %v", tFresh.ID, err)
	}
	var bf batchFile
	if err := json.Unmarshal(rawFresh, &bf); err != nil {
		t.Fatalf("unmarshal batchFile: %v", err)
	}
	if bf.TaskID != tFresh.ID || len(bf.AppIDs) != 2 || bf.Proxy != "http://127.0.0.1:7890" ||
		bf.Database != filepath.Join(dir, "holdexar.db") || bf.MaxRunSeconds != 1800 {
		t.Fatalf("unexpected batchFile: %+v", bf)
	}
	gotFresh := getTaskByID(t, db, tFresh.ID)
	if gotFresh.State != StateRunning || gotFresh.StartedAt == "" {
		t.Fatalf("fresh task not marked running: %+v", gotFresh)
	}
	if len(logs) != 2 || !strings.Contains(logs[0], "范围=2 款") || !strings.Contains(logs[1], "未找到社区历史采集程序") {
		t.Fatalf("unexpected dispatch log: %v", logs)
	}
}

func TestCollectDoneCompletedPartialFailedAndQuarantine(t *testing.T) {
	var recalced [][]int64
	var logs []string
	svc, db, _, clk, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.Recalc = func(_ context.Context, appids []int64) error {
			recalced = append(recalced, append([]int64(nil), appids...))
			return nil
		}
		o.Log = func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }
	})
	ctx := context.Background()
	seedRegions(t, db)
	seedGame(t, db, 730, "Counter-Strike 2")

	// 1. Completed with rows + Chinese name merge + recalc hook.
	tComp, _, _ := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	_, err := db.Exec(`INSERT INTO game_price_history(appid,region_code,currency,price,original_price,discount_percent,is_gold,is_bundle,price_status,snapshot_at)
		VALUES(730,'CN','CNY',1000,1000,0,0,0,'ok','2026-11-20 08:00:00')`)
	if err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d.json", tComp.ID)), map[string]any{"taskId": tComp.ID})
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tComp.ID)), engineDoneFile{
		TaskID: tComp.ID,
		State:  "completed",
		Rows:   1,
		Names:  map[int64]string{730: "反恐精英"},
	})

	// 2. Completed with 0 rows -> terminal completed + unknown coverage across enabled regions.
	tZero, _, _ := svc.CreateTask(ctx, "app:999", KindFirstFetch, `[999]`, 0)
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tZero.ID)), engineDoneFile{
		TaskID: tZero.ID,
		State:  "completed",
		Rows:   0,
	})

	// 3. Partial -> retry_pending immediately eligible for dispatch.
	tPart, _, _ := svc.CreateTask(ctx, "app:570", KindFirstFetch, `[570]`, 0)
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tPart.ID)), engineDoneFile{
		TaskID: tPart.ID,
		State:  "partial",
		Error:  "chunk timeout",
	})

	// 4. Corrupt JSON and taskId=0 -> quarantined to bad-<name>; appids helper ignored.
	corruptPath := filepath.Join(svc.DoneDir(), "task-888.json")
	zeroIDPath := filepath.Join(svc.DoneDir(), "task-889.json")
	appidsSidecar := filepath.Join(svc.DoneDir(), "task-777-appids.json")
	if err := os.WriteFile(corruptPath, []byte(`{corrupt`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zeroIDPath, []byte(`{"taskId":0,"state":"completed"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appidsSidecar, []byte(`[1,2]`), 0o644); err != nil {
		t.Fatal(err)
	}

	collected, err := svc.collectDone(ctx)
	if err != nil {
		t.Fatalf("collectDone: %v", err)
	}
	if collected != 3 {
		t.Fatalf("collected = %d, want 3", collected)
	}

	gotComp := getTaskByID(t, db, tComp.ID)
	if gotComp.State != StateCompleted || gotComp.RowsStored != 1 || gotComp.FinishedAt == "" {
		t.Fatalf("completed task = %+v", gotComp)
	}
	if _, err := os.Stat(filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d.json", tComp.ID))); !os.IsNotExist(err) {
		t.Fatalf("expected running file cleaned up, err=%v", err)
	}
	var cn string
	if err := db.QueryRow(`SELECT name_cn FROM games WHERE appid=730`).Scan(&cn); err != nil || cn != "反恐精英" {
		t.Fatalf("name_cn = %q err=%v", cn, err)
	}

	gotZero := getTaskByID(t, db, tZero.ID)
	if gotZero.State != StateCompleted || gotZero.RowsStored != 0 || gotZero.FinishedAt == "" {
		t.Fatalf("zero-row task = %+v", gotZero)
	}
	cov999, err := svc.CoverageFor(ctx, 999)
	if err != nil || len(cov999) != 2 || cov999[0].State != CoverageUnknown || cov999[1].State != CoverageUnknown {
		t.Fatalf("expected unknown coverage for 0-row app 999, got %+v err=%v", cov999, err)
	}

	gotPart := getTaskByID(t, db, tPart.ID)
	if gotPart.State != StateRetryPending || gotPart.LastError != "PARTIAL:chunk timeout" || gotPart.Retries != 1 {
		t.Fatalf("partial task = %+v", gotPart)
	}

	// Verify quarantine files exist and second collectDone doesn't re-trigger them.
	for _, bad := range []string{"bad-task-888.json", "bad-task-889.json"} {
		if _, err := os.Stat(filepath.Join(svc.DoneDir(), bad)); err != nil {
			t.Fatalf("expected quarantine file %s: %v", bad, err)
		}
	}
	if _, err := os.Stat(appidsSidecar); err != nil {
		t.Fatalf("appids sidecar should remain untouched: %v", err)
	}
	logCountBefore := len(logs)
	collected2, err := svc.collectDone(ctx)
	if err != nil || collected2 != 0 || len(logs) != logCountBefore {
		t.Fatalf("second collectDone re-triggered: collected=%d err=%v newLogs=%v", collected2, err, logs[logCountBefore:])
	}
	if len(recalced) != 3 {
		t.Fatalf("expected 3 recalc calls, got %d", len(recalced))
	}

	// 5. Failed backoff retry progression then terminal StateFailed.
	tFail, _, _ := svc.CreateTask(ctx, "app:440", KindFirstFetch, `[440]`, 0)
	failFile := filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tFail.ID))
	pendFailFile := filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tFail.ID))

	// Attempt 1 fails -> retry_pending, blocked during 5m backoff.
	writeJSONFile(t, failFile, engineDoneFile{TaskID: tFail.ID, State: "failed", Error: "e1"})
	if n, err := svc.collectDone(ctx); err != nil || n != 1 {
		t.Fatalf("fail 1 collectDone = (%d, %v)", n, err)
	}
	if tk := getTaskByID(t, db, tFail.ID); tk.State != StateRetryPending || tk.Retries != 1 || tk.LastError != "FAILED:e1" {
		t.Fatalf("after fail 1: %+v", tk)
	}
	clk.Advance(time.Minute)
	if err := svc.dispatchPending(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pendFailFile); !os.IsNotExist(err) {
		t.Fatalf("task %d dispatched inside 5m backoff window", tFail.ID)
	}

	// Past 5m backoff -> dispatches again, attempt 2 fails -> retry_pending.
	clk.Advance(5 * time.Minute)
	if err := svc.dispatchPending(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pendFailFile); err != nil {
		t.Fatalf("expected dispatch after backoff: %v", err)
	}
	_ = os.Remove(pendFailFile)
	writeJSONFile(t, failFile, engineDoneFile{TaskID: tFail.ID, State: "failed", Error: "e2"})
	if n, err := svc.collectDone(ctx); err != nil || n != 1 {
		t.Fatalf("fail 2 collectDone = (%d, %v)", n, err)
	}
	if tk := getTaskByID(t, db, tFail.ID); tk.State != StateRetryPending || tk.Retries != 2 || tk.LastError != "FAILED:e2" {
		t.Fatalf("after fail 2: %+v", tk)
	}

	// Attempt 3 fails -> terminal failed, never dispatched again.
	clk.Advance(6 * time.Minute)
	if err := svc.dispatchPending(ctx); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(pendFailFile)
	writeJSONFile(t, failFile, engineDoneFile{TaskID: tFail.ID, State: "failed", Error: "e3"})
	if n, err := svc.collectDone(ctx); err != nil || n != 1 {
		t.Fatalf("fail 3 collectDone = (%d, %v)", n, err)
	}
	tkFinal := getTaskByID(t, db, tFail.ID)
	if tkFinal.State != StateFailed || tkFinal.Retries != maxTaskRetries || tkFinal.LastError != "e3" || tkFinal.FinishedAt == "" {
		t.Fatalf("after fail 3: %+v", tkFinal)
	}
	clk.Advance(10 * time.Minute)
	if err := svc.dispatchPending(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pendFailFile); !os.IsNotExist(err) {
		t.Fatalf("terminal failed task should not be re-dispatched")
	}
}

func TestReclaimStaleIgnoresNonTaskFilesAndHandlesDBError(t *testing.T) {
	svc, db, gate, clk, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.StaleSeconds = 60
	})
	ctx := context.Background()

	tFresh, _, _ := svc.CreateTask(ctx, "app:2", KindFirstFetch, `[2]`, 0)
	tStale, _, _ := svc.CreateTask(ctx, "app:3", KindFirstFetch, `[3]`, 0)
	tErr, _, _ := svc.CreateTask(ctx, "app:4", KindFirstFetch, `[4]`, 0)
	if _, err := db.Exec(`UPDATE history_tasks SET state='running' WHERE id IN (?,?,?)`, tFresh.ID, tStale.ID, tErr.ID); err != nil {
		t.Fatal(err)
	}

	staleTime := clk.Now().Add(-2 * time.Minute)
	freshTime := clk.Now().Add(-10 * time.Second)

	writeAndStamp := func(name string, mtime time.Time) string {
		p := filepath.Join(svc.RunningDir(), name)
		writeJSONFile(t, p, map[string]any{"ok": true})
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}

	badName := writeAndStamp("bad-task-1.json", staleTime)
	appidsName := writeAndStamp("task-3-appids.json", staleTime)
	alphaName := writeAndStamp("task-abc.json", staleTime)
	freshName := writeAndStamp(fmt.Sprintf("task-%d.json", tFresh.ID), freshTime)
	staleName := writeAndStamp(fmt.Sprintf("task-%d.json", tStale.ID), staleTime)

	reclaimed, err := svc.reclaimStale(ctx)
	if err != nil {
		t.Fatalf("reclaimStale: %v", err)
	}
	if reclaimed != 1 {
		t.Fatalf("reclaimed = %d, want 1", reclaimed)
	}
	for _, untouched := range []string{badName, appidsName, alphaName, freshName} {
		if _, err := os.Stat(untouched); err != nil {
			t.Fatalf("file %s should remain in running/: %v", untouched, err)
		}
	}
	if _, err := os.Stat(staleName); !os.IsNotExist(err) {
		t.Fatalf("stale file should be moved out of running/")
	}
	if _, err := os.Stat(filepath.Join(svc.PendingDir(), filepath.Base(staleName))); err != nil {
		t.Fatalf("stale file should exist in pending/: %v", err)
	}
	gotStale := getTaskByID(t, db, tStale.ID)
	if gotStale.State != StatePending || gotStale.Retries != 1 {
		t.Fatalf("reclaimed task = %+v", gotStale)
	}

	// DB write error rolls back rename and returns error.
	errRunName := writeAndStamp(fmt.Sprintf("task-%d.json", tErr.ID), staleTime)
	if err := gate.PauseWrites(ctx); err != nil {
		t.Fatal(err)
	}
	defer gate.ResumeWrites()

	reclaimedErr, err := svc.reclaimStale(ctx)
	if err == nil || reclaimedErr != 0 {
		t.Fatalf("expected reclaimStale error with paused writes, got (%d, %v)", reclaimedErr, err)
	}
	if _, statErr := os.Stat(errRunName); statErr != nil {
		t.Fatalf("expected rollback back to running/: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(svc.PendingDir(), filepath.Base(errRunName))); !os.IsNotExist(statErr) {
		t.Fatalf("pending file should not remain after rollback")
	}
}

func TestTickOrderingAndFullCycle(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.StaleSeconds = 60
	})
	ctx := context.Background()
	seedRegions(t, db)

	// Task A: partial in done/ -> collectDone settles it, then dispatchPending immediately re-dispatches in same Tick.
	tA, _, _ := svc.CreateTask(ctx, "app:11", KindFirstFetch, `[11]`, 0)
	// Task B: stale in running/ -> reclaimStale moves to pending/, then dispatchPending skips re-writing.
	tB, _, _ := svc.CreateTask(ctx, "app:12", KindFirstFetch, `[12]`, 0)
	// Task C: actively running in running/ -> must NOT be re-dispatched into pending/.
	tC, _, _ := svc.CreateTask(ctx, "app:13", KindFirstFetch, `[13]`, 0)
	if _, err := db.Exec(`UPDATE history_tasks SET state='running' WHERE id IN (?,?,?)`, tA.ID, tB.ID, tC.ID); err != nil {
		t.Fatal(err)
	}

	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tA.ID)), engineDoneFile{
		TaskID: tA.ID, State: "partial", Error: "rate",
	})
	writeJSONFile(t, filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d.json", tA.ID)), map[string]any{"taskId": tA.ID})

	pB := filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d.json", tB.ID))
	writeJSONFile(t, pB, map[string]any{"taskId": tB.ID, "reclaimed": true})
	staleTime := clk.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(pB, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	pC := filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d.json", tC.ID))
	writeJSONFile(t, pC, map[string]any{"taskId": tC.ID})
	freshTime := clk.Now().Add(-5 * time.Second)
	if err := os.Chtimes(pC, freshTime, freshTime); err != nil {
		t.Fatal(err)
	}

	// Uncovered pool game 888 for CollectUncovered step.
	_, err := db.Exec(`
		INSERT INTO monitor_targets(id,target_type,target_id) VALUES(1,'game',888);
		INSERT INTO monitor_sources(id,target_type,target_id,source,priority,active) VALUES(1,'game',888,'manual',1,1);
	`)
	if err != nil {
		t.Fatal(err)
	}

	summary, err := svc.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if summary["collected"] != 1 || summary["stale"] != 1 || summary["swept"] != 1 {
		t.Fatalf("unexpected Tick summary: %+v", summary)
	}

	// Task A was settled and immediately re-dispatched to pending/ with state='running'.
	if _, err := os.Stat(filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tA.ID))); err != nil {
		t.Fatalf("Task A should be re-dispatched in same Tick: %v", err)
	}
	if tkA := getTaskByID(t, db, tA.ID); tkA.State != StateRunning || tkA.Retries != 1 {
		t.Fatalf("Task A state = %+v", tkA)
	}

	// Task B kept its reclaimed pending/ file and state='pending'.
	rawB, err := os.ReadFile(filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tB.ID)))
	if err != nil || !strings.Contains(string(rawB), `"reclaimed":true`) {
		t.Fatalf("Task B pending file = %q err=%v", rawB, err)
	}
	if tkB := getTaskByID(t, db, tB.ID); tkB.State != StatePending || tkB.Retries != 1 {
		t.Fatalf("Task B state = %+v", tkB)
	}

	// Task C remained running without duplicate dispatch in pending/.
	if _, err := os.Stat(filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tC.ID))); !os.IsNotExist(err) {
		t.Fatalf("Task C must NOT be duplicated in pending/")
	}
	if _, err := os.Stat(pC); err != nil {
		t.Fatalf("Task C must remain in running/: %v", err)
	}

	// Next Tick dispatches the swept task for 888, and does NOT duplicate anything.
	summary2, err := svc.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick 2: %v", err)
	}
	if summary2["collected"] != 0 || summary2["stale"] != 0 || summary2["swept"] != 0 {
		t.Fatalf("Tick 2 summary: %+v", summary2)
	}
}

func TestHelpersAndEdgeCases(t *testing.T) {
	// scopeAppCount edge cases.
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 0},
		{"   ", 0},
		{"[]", 0},
		{"null", 0},
		{"{bad", 0},
		{"[730]", 1},
		{"[730,570,440]", 3},
	} {
		if got := scopeAppCount(tc.in); got != tc.want {
			t.Fatalf("scopeAppCount(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	// parseTaskFileID edge cases.
	for _, tc := range []struct {
		name string
		id   int64
		ok   bool
	}{
		{"task-42.json", 42, true},
		{"task-0.json", 0, false},
		{"task-.json", 0, false},
		{"task-+1.json", 0, false},
		{"task-1-appids.json", 0, false},
		{"bad-task-1.json", 0, false},
		{"other.json", 0, false},
	} {
		id, ok := parseTaskFileID(tc.name)
		if id != tc.id || ok != tc.ok {
			t.Fatalf("parseTaskFileID(%q) = (%d, %v), want (%d, %v)", tc.name, id, ok, tc.id, tc.ok)
		}
	}

	// collectDone on non-existent doneDir returns (0, nil).
	var logs []string
	recalcErr := errors.New("recalc boom")
	svc, db, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.Recalc = func(context.Context, []int64) error { return recalcErr }
		o.Log = func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }
	})
	ctx := context.Background()

	if n, err := svc.collectDone(ctx); err != nil || n != 0 {
		t.Fatalf("missing doneDir collectDone = (%d, %v)", n, err)
	}

	// Orphan task ID in done/ is cleanly removed without error.
	orphanPath := filepath.Join(svc.DoneDir(), "task-999999.json")
	writeJSONFile(t, orphanPath, engineDoneFile{TaskID: 999999, State: "completed"})
	if n, err := svc.collectDone(ctx); err != nil || n != 1 {
		t.Fatalf("orphan collectDone = (%d, %v)", n, err)
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("expected orphan file removed")
	}

	// Recalc error keeps done file for retry and logs failure.
	tk, _, _ := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	doneRetry := filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tk.ID))
	writeJSONFile(t, doneRetry, engineDoneFile{TaskID: tk.ID, State: "completed"})
	if n, err := svc.collectDone(ctx); err != nil || n != 0 {
		t.Fatalf("recalc fail collectDone = (%d, %v)", n, err)
	}
	if _, err := os.Stat(doneRetry); err != nil {
		t.Fatalf("expected done file preserved on recalc error: %v", err)
	}

	// Invalid scope_json logs batch file error without aborting dispatch of valid task.
	tBad, _, _ := svc.CreateTask(ctx, "bad:scope", KindFirstFetch, `{bad`, 0)
	tGood, _, _ := svc.CreateTask(ctx, "good:scope", KindFirstFetch, `[570]`, 1)
	if err := svc.dispatchPending(ctx); err != nil {
		t.Fatalf("dispatchPending: %v", err)
	}
	if _, err := os.Stat(filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tBad.ID))); !os.IsNotExist(err) {
		t.Fatalf("bad task should not produce batch file")
	}
	if _, err := os.Stat(filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", tGood.ID))); err != nil {
		t.Fatalf("good task should still be dispatched: %v", err)
	}
	if len(logs) == 0 {
		t.Fatal("expected error logs to be recorded")
	}

	// Tick on closed DB records dispatchError and sweepError cleanly.
	_ = db.Close()
	summary, err := svc.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick on closed db returned err=%v", err)
	}
	if summary["dispatchError"] == nil || summary["sweepError"] == nil {
		t.Fatalf("expected dispatchError and sweepError in summary: %+v", summary)
	}
}

func linkOrCopyTestRunner(t *testing.T, dst string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(exe, dst); err == nil {
		return dst
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, src); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestSettleDoneEnforcesDecisionA2AndAppendOnlyIngestion(t *testing.T) {
	var recalced [][]int64
	svc, db, _, clk, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.Recalc = func(_ context.Context, appids []int64) error {
			recalced = append(recalced, append([]int64(nil), appids...))
			return nil
		}
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx := context.Background()
	seedRegions(t, db)
	if _, err := db.Exec(`INSERT INTO crawl_regions(code,name,currency,enabled,sort) VALUES('GB','英国','GBP',1,4)`); err != nil {
		t.Fatal(err)
	}
	seedGame(t, db, 730, "Counter-Strike 2")
	seedGame(t, db, 570, "App 570")

	// Existing official Steam observation must never be overwritten.
	if _, err := db.Exec(`INSERT INTO game_price_history
		(appid, region_code, currency, price, original_price, discount_percent, sub_id, is_gold, is_bundle, price_status, cny_fen, snapshot_at, source, product_unknown)
		VALUES (730, 'CN', 'CNY', 19900, 19900, 30, NULL, 0, 0, 'ok', 1990, '2026-11-20 10:00:00', 'steam', 0)`); err != nil {
		t.Fatal(err)
	}

	task, _, err := svc.CreateTask(ctx, "batch:mix", KindFirstFetch, `[730,570]`, 0)
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)

	doneRaw := fmt.Sprintf(`{
		"taskId": %d,
		"state": "completed",
		"rows": 5,
		"names": {"570": "刀塔2"},
		"observations": [
			{"appid": 730, "region": "cn", "date": "2026-11-20 10:00:00", "priceFen": 19900, "subId": 111},
			{"appid": 730, "region": "CN", "date": "2026-11-18", "priceFen": 15000, "isGold": true, "productUnknown": false},
			{"appid": 730, "region": "CN", "date": "2026-11-17", "priceFen": 14000, "subId": 0, "isGold": true},
			{"appid": 730, "region": "us", "date": "2026-11-19", "priceFen": 1500, "originalPrice": 2000, "discountPercent": 25, "subId": 555, "productUnknown": true},
			{"appid": 570, "region": "uk", "date": "2026-11-18", "priceFen": 999, "name": "应被names覆盖"}
		]
	}`, task.ID)
	donePath := filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", task.ID))
	if err := os.MkdirAll(filepath.Dir(donePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(donePath, []byte(doneRaw), 0o644); err != nil {
		t.Fatal(err)
	}

	collected, err := svc.collectDone(ctx)
	if err != nil || collected != 1 {
		t.Fatalf("collectDone = (%d, %v)", collected, err)
	}

	// Official Steam row remains untouched.
	var steamSrc string
	var steamCny, steamDisc int64
	if err := db.QueryRow(`SELECT source, cny_fen, discount_percent FROM game_price_history WHERE appid=730 AND snapshot_at='2026-11-20 10:00:00'`).Scan(&steamSrc, &steamCny, &steamDisc); err != nil {
		t.Fatal(err)
	}
	if steamSrc != "steam" || steamCny != 1990 || steamDisc != 30 {
		t.Fatalf("official row mutated: src=%s cny=%d disc=%d", steamSrc, steamCny, steamDisc)
	}

	// Decision A2: missing/non-positive subId forced to sub_id=NULL, product_unknown=1, is_gold=0.
	for _, snap := range []string{"2026-11-18 00:00:00", "2026-11-17 00:00:00"} {
		var subID *int64
		var unknown, gold int
		if err := db.QueryRow(`SELECT sub_id, product_unknown, is_gold FROM game_price_history WHERE appid=730 AND region_code='CN' AND snapshot_at=?`, snap).Scan(&subID, &unknown, &gold); err != nil {
			t.Fatalf("query %s: %v", snap, err)
		}
		if subID != nil || unknown != 1 || gold != 0 {
			t.Fatalf("%s expected unknown isolated row, got sub=%v unknown=%d gold=%d", snap, subID, unknown, gold)
		}
	}

	// Decision A2: subId > 0 forces product_unknown=0 and preserves promotion fields.
	var usSub, usOrig, usDisc int64
	var usUnknown int
	var usCurrency string
	if err := db.QueryRow(`SELECT sub_id, product_unknown, currency, original_price, discount_percent FROM game_price_history WHERE appid=730 AND region_code='US'`).Scan(&usSub, &usUnknown, &usCurrency, &usOrig, &usDisc); err != nil {
		t.Fatal(err)
	}
	if usSub != 555 || usUnknown != 0 || usCurrency != "USD" || usOrig != 2000 || usDisc != 25 {
		t.Fatalf("US identified row mismatch: sub=%d unknown=%d cur=%s orig=%d disc=%d", usSub, usUnknown, usCurrency, usOrig, usDisc)
	}

	// Region alias uk -> GB and fallback placeholder name replaced by names map.
	var gbCurrency string
	if err := db.QueryRow(`SELECT currency FROM game_price_history WHERE appid=570 AND region_code='GB'`).Scan(&gbCurrency); err != nil || gbCurrency != "GBP" {
		t.Fatalf("570 GB currency = %q err=%v", gbCurrency, err)
	}
	var name570, nameCN570 string
	if err := db.QueryRow(`SELECT name, name_cn FROM games WHERE appid=570`).Scan(&name570, &nameCN570); err != nil {
		t.Fatal(err)
	}
	if name570 != "刀塔2" || nameCN570 != "刀塔2" {
		t.Fatalf("570 names = (%q, %q), want 刀塔2", name570, nameCN570)
	}

	tk := getTaskByID(t, db, task.ID)
	if tk.State != StateCompleted || tk.RowsStored != 5 {
		t.Fatalf("settled task = %+v", tk)
	}
	if len(recalced) != 1 || len(recalced[0]) != 2 {
		t.Fatalf("recalc calls = %+v", recalced)
	}
}

func TestSettleDoneUsesMergeObservationsCallback(t *testing.T) {
	type call struct {
		appid  int64
		region string
		rows   []DoneObservation
	}
	var mu sync.Mutex
	var calls []call
	svc, db, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.MergeObservations = func(_ context.Context, appid int64, region string, rows []DoneObservation) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, call{appid: appid, region: region, rows: append([]DoneObservation(nil), rows...)})
			return len(rows), nil
		}
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx := context.Background()
	seedRegions(t, db)

	tk, _, _ := svc.CreateTask(ctx, "cb:730", KindFirstFetch, `[730]`, 0)
	zero := int64(0)
	pos := int64(42)
	p1 := int64(5000)
	p2 := int64(6000)
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", tk.ID)), engineDoneFile{
		TaskID: tk.ID,
		State:  "completed",
		Observations: []DoneObservation{
			{Date: "2026-11-21", PriceFen: &p1, SubID: &zero, IsGold: true, ProductUnknown: false},
			{Date: "2026-11-22", PriceFen: &p2, SubID: &pos, ProductUnknown: true},
		},
	})
	if n, err := svc.collectDone(ctx); err != nil || n != 1 {
		t.Fatalf("collectDone = (%d, %v)", n, err)
	}
	if len(calls) != 1 || calls[0].appid != 730 || calls[0].region != "CN" || len(calls[0].rows) != 2 {
		t.Fatalf("unexpected callback calls: %+v", calls)
	}
	r0, r1 := calls[0].rows[0], calls[0].rows[1]
	if r0.SubID != nil || !r0.ProductUnknown || r0.IsGold {
		t.Fatalf("Decision A2 failed on r0: %+v", r0)
	}
	if r1.SubID == nil || *r1.SubID != 42 || r1.ProductUnknown {
		t.Fatalf("Decision A2 failed on r1: %+v", r1)
	}
}

func TestResolveProviderPrecedenceAndMissingLogOnce(t *testing.T) {
	binName := "ext-history.exe"
	if runtime.GOOS != "windows" {
		binName = "ext-history"
	}
	root := t.TempDir()
	var logs []string
	svc, db, _, _, dir := openTestHistory(t, func(o *ServiceOptions) {
		o.InstallRoot = root
		o.Log = func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx := context.Background()

	// Missing provider logs only once across repeated Ticks while batch stays pending.
	_, _, _ = svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	missingCount := 0
	for _, line := range logs {
		if strings.Contains(line, "未找到社区历史采集程序") {
			missingCount++
		}
	}
	if missingCount != 1 {
		t.Fatalf("expected missing provider logged once, got %d (%v)", missingCount, logs)
	}

	mkFile := func(p string) string {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Unregistered binaries under data/install dirs must not be picked up implicitly.
	_ = mkFile(filepath.Join(root, "plugins", binName))
	_ = mkFile(filepath.Join(dir, "unregistered", binName))
	if got := svc.resolveProvider(ctx); got != "" {
		t.Fatalf("implicit fallback = %q, want empty", got)
	}
	settingBin := mkFile(filepath.Join(root, "custom-setting.exe"))
	encoded, _ := json.Marshal(settingBin)
	if _, err := db.Exec(`INSERT INTO app_settings("key",value_json) VALUES(?,?)`, providerCmdSettingKey, string(encoded)); err != nil {
		t.Fatal(err)
	}
	if got := svc.resolveProvider(ctx); got != settingBin {
		t.Fatalf("app_settings = %q, want %q", got, settingBin)
	}
	pluginBin := mkFile(filepath.Join(root, "plugins", "ext-history", binName))
	svc.resolvePlugin = func(cap string) (string, bool) {
		if cap == "history" {
			return pluginBin, true
		}
		return "", false
	}
	if got := svc.resolveProvider(ctx); got != pluginBin {
		t.Fatalf("resolvePlugin = %q, want %q", got, pluginBin)
	}
	svc.resolvePlugin = func(string) (string, bool) { return "", false }
	if got := svc.resolveProvider(ctx); got != "" {
		t.Fatalf("disabled resolvePlugin = %q, want empty", got)
	}
	envBin := mkFile(filepath.Join(root, "custom-env.exe"))
	t.Setenv("HOLDEXAR_HISTORY_PROVIDER", envBin)
	if got := svc.resolveProvider(ctx); got != envBin {
		t.Fatalf("env = %q, want %q", got, envBin)
	}
	svc.providerPath = mkFile(filepath.Join(root, "explicit-opt.exe"))
	if got := svc.resolveProvider(ctx); got != svc.providerPath {
		t.Fatalf("ProviderPath = %q, want %q", got, svc.providerPath)
	}
}

func waitForBatches(t *testing.T, svc *Service) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		svc.jobs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("history batches did not settle")
	}
}

func TestNonBlockingRunnerSequentialAndSingleFlightAndClose(t *testing.T) {
	binName := "ext-history.exe"
	if runtime.GOOS != "windows" {
		binName = "ext-history"
	}

	// 1. Sequential execution and settlement without another Tick.
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "ok")
	root := t.TempDir()
	runnerBin := linkOrCopyTestRunner(t, filepath.Join(root, "plugins", "ext-history", binName))

	var recalced [][]int64
	svc, db, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.InstallRoot = root
		o.ResolvePlugin = func(cap string) (string, bool) {
			if cap == "history" {
				return runnerBin, true
			}
			return "", false
		}
		o.Recalc = func(_ context.Context, appids []int64) error {
			recalced = append(recalced, append([]int64(nil), appids...))
			return nil
		}
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx := context.Background()
	seedRegions(t, db)
	seedGame(t, db, 730, "反恐精英 2")
	seedGame(t, db, 570, "刀塔 2")

	tLow, _, _ := svc.CreateTask(ctx, "app:570", KindFirstFetch, `[570]`, 2)
	tHigh, _, _ := svc.CreateTask(ctx, "app:730", KindFirstFetch, `[730]`, 0)

	start := time.Now()
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Tick blocked for %v", elapsed)
	}

	waitForBatches(t, svc)

	invRaw, err := os.ReadFile(filepath.Join(svc.historyDir(), "invocations.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(invRaw)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], fmt.Sprintf("task-%d.json", tHigh.ID)) || !strings.Contains(lines[1], fmt.Sprintf("task-%d.json", tLow.ID)) {
		t.Fatalf("expected P0 before P2 sequential invocations, got %q", string(invRaw))
	}
	if !strings.Contains(lines[0], "|"+svc.historyDir()) {
		t.Fatalf("unexpected --data-dir arg: %q", lines[0])
	}

	if tk := getTaskByID(t, db, tHigh.ID); tk.State != StateCompleted || tk.RowsStored != 1 {
		t.Fatalf("settled high task = %+v", tk)
	}
	if tk := getTaskByID(t, db, tLow.ID); tk.State != StateCompleted || tk.RowsStored != 1 {
		t.Fatalf("settled low task = %+v", tk)
	}
	if len(recalced) != 2 {
		t.Fatalf("expected 2 recalc calls, got %d", len(recalced))
	}

	// 2. Concurrent Tick calls spawn at most one slow runner, and Close terminates it cleanly.
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "slow")
	var slowLogs []string
	var slowLogsMu sync.Mutex
	svcSlow, dbSlow, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.ProviderPath = runnerBin
		o.Log = func(f string, args ...any) {
			slowLogsMu.Lock()
			slowLogs = append(slowLogs, fmt.Sprintf(f, args...))
			slowLogsMu.Unlock()
		}
	})
	seedRegions(t, dbSlow)
	_, _, _ = svcSlow.CreateTask(ctx, "app:10", KindFirstFetch, `[10]`, 0)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if sum, terr := svcSlow.Tick(ctx); terr != nil {
				t.Logf("Tick err: %v", terr)
			} else if sum["dispatchError"] != nil {
				t.Logf("Tick dispatchError: %v", sum["dispatchError"])
			}
		}()
	}
	wg.Wait()

	flagDeadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(svcSlow.historyDir(), "started.flag")); err == nil {
			break
		}
		if time.Now().After(flagDeadline) {
			slowLogsMu.Lock()
			t.Fatalf("slow runner never started; logs=%v", slowLogs)
			slowLogsMu.Unlock()
		}
		time.Sleep(15 * time.Millisecond)
	}
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer closeCancel()
	if err := svcSlow.Close(closeCtx); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	slowInvRaw, err := os.ReadFile(filepath.Join(svcSlow.historyDir(), "invocations.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(strings.Split(strings.TrimSpace(string(slowInvRaw)), "\n")); got != 1 {
		t.Fatalf("single-flight expected 1 invocation, got %d (%q)", got, string(slowInvRaw))
	}

	// 3. A crashed provider reports a retry and logs stderr.
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "fail")
	var failLogs []string
	svcFail, dbFail, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.ProviderPath = runnerBin
		o.Log = func(f string, args ...any) { failLogs = append(failLogs, fmt.Sprintf(f, args...)) }
	})
	t.Cleanup(func() { _ = svcFail.Close(context.Background()) })
	seedRegions(t, dbFail)
	failing, _, _ := svcFail.CreateTask(ctx, "app:20", KindFirstFetch, `[20]`, 0)
	if _, err := svcFail.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	waitForBatches(t, svcFail)
	if svcFail.activeID != 0 || !strings.Contains(strings.Join(failLogs, "\n"), "runner stderr boom") {
		t.Fatalf("fail runner did not settle: active=%d logs=%v", svcFail.activeID, failLogs)
	}
	if tk := getTaskByID(t, dbFail, failing.ID); tk.State != StateRetryPending || tk.Retries != 1 {
		t.Fatalf("unexpected failed batch: %+v", tk)
	}

	// 4. Empty stderr falls back to stdout JSON error field.
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "fail-stdout")
	var outLogs []string
	svcOut, dbOut, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.ProviderPath = runnerBin
		o.Log = func(f string, args ...any) { outLogs = append(outLogs, fmt.Sprintf(f, args...)) }
	})
	t.Cleanup(func() { _ = svcOut.Close(context.Background()) })
	seedRegions(t, dbOut)
	svcOut.CreateTask(ctx, "app:21", KindFirstFetch, `[21]`, 0)
	if _, err := svcOut.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	waitForBatches(t, svcOut)
	if !strings.Contains(strings.Join(outLogs, "\n"), "upstream dial timeout") {
		t.Fatalf("expected stdout JSON error in logs, got %v", outLogs)
	}
}
