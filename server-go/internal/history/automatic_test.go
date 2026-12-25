package history

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func historyRequest(t *testing.T, svc *Service, method, path, body string, status int) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	svc.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body)))
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != status {
		t.Fatalf("%s %s returned %d: %s", method, path, rec.Code, rec.Body.String())
	}
	return res
}

func TestHistoryAutomaticAndResultCounts(t *testing.T) {
	ctx := context.Background()
	svc, db, _, _, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.ProviderPath = filepath.Join(o.DataDir, "missing")
	})
	seedRegions(t, db)
	seedGame(t, db, 730, "反恐精英")
	for _, bad := range []string{`{}`, `{"enabled":null}`, `{"enabled":"false"}`, `{"enabled":false} {}`, `{"enabled":false,"extra":true}`} {
		historyRequest(t, svc, "PUT", "history/automatic", bad, 422)
	}
	res := historyRequest(t, svc, "GET", "history/tasks", "", 200)
	if res["automaticEnabled"] != true || res["providerAvailable"] != false {
		t.Fatalf("default status: %v", res)
	}
	old, _, _ := svc.CreateTask(ctx, "pool:10-20", KindFirstFetch, "[10,20]", 2)
	if err := svc.Settle(ctx, old.ID, StateCompleted, 88, ""); err != nil {
		t.Fatal(err)
	}
	manual, _, _ := svc.EnqueueAppRegion(ctx, 730, "cn")
	price := int64(16800)
	first := DoneObservation{AppID: 730, Region: "CN", Date: "2026-11-20", PriceFen: &price}
	second := first
	second.Date = "2026-11-21"
	if err := svc.settleDone(ctx, engineDoneFile{TaskID: manual.ID, State: "partial", Observations: []DoneObservation{first}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.settleDone(ctx, engineDoneFile{TaskID: manual.ID, State: "completed", Observations: []DoneObservation{first, second}}); err != nil {
		t.Fatal(err)
	}
	duplicate, _, _ := svc.EnqueueApp(ctx, 730)
	if err := svc.settleDone(ctx, engineDoneFile{TaskID: duplicate.ID, State: "completed", Observations: []DoneObservation{second}}); err != nil {
		t.Fatal(err)
	}
	items := historyRequest(t, svc, "GET", "history/tasks", "", 200)["items"].([]any)
	dup, added, legacy := items[0].(map[string]any), items[1].(map[string]any), items[2].(map[string]any)
	if dup["rowsAdded"] != float64(0) || dup["rowsStored"] != float64(2) ||
		added["rowsAdded"] != float64(2) || added["automatic"] != false || added["appid"] != float64(730) || added["region"] != "CN" ||
		legacy["rowsAdded"] != nil || legacy["appid"] != nil || legacy["automatic"] != true || legacy["rowsStored"] != float64(88) {
		t.Fatalf("history task results: %v", items)
	}
}

func TestPauseRunningHistoryPreservesManualNamesProgressAndRestart(t *testing.T) {
	ctx := context.Background()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "slow")
	var logs []string
	svc, db, gate, clk, dir := openTestHistory(t, func(o *ServiceOptions) {
		o.ProviderPath = bin
		o.Log = func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }
	})
	t.Cleanup(func() { _ = svc.Close(ctx) })
	seedRegions(t, db)
	seedGame(t, db, 730, "反恐精英")
	seedGame(t, db, 570, "刀塔")
	auto, _, _ := svc.CreateTask(ctx, "pool:730", KindFirstFetch, "[730]", 2)
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !isRegularFile(filepath.Join(svc.historyDir(), "started.flag")) {
		if time.Now().After(deadline) {
			t.Fatal("automatic history did not start")
		}
		time.Sleep(15 * time.Millisecond)
	}
	progress := filepath.Join(svc.RunningDir(), fmt.Sprintf("task-%d-progress.json", auto.ID))
	writeJSONFile(t, progress, map[string]int{"offset": 7})
	res := historyRequest(t, svc, "GET", "history/tasks", "", 200)
	if res["providerAvailable"] != true || res["items"].([]any)[0].(map[string]any)["state"] != "running" {
		t.Fatalf("running status: %v", res)
	}
	if historyRequest(t, svc, "PUT", "history/automatic", `{"enabled":false}`, 200)["automaticEnabled"] != false {
		t.Fatal("disable response")
	}
	waitForBatches(t, svc)
	if strings.Contains(strings.Join(logs, "\n"), "执行失败") || !isRegularFile(progress) ||
		!isRegularFile(filepath.Join(svc.PendingDir(), fmt.Sprintf("task-%d.json", auto.ID))) {
		t.Fatalf("cancelled batch, logs=%v", logs)
	}
	if err := svc.Close(ctx); err != nil {
		t.Fatal(err)
	}
	next := New(db, gate, ServiceOptions{DataDir: dir, ProviderPath: bin, Now: clk.Now})
	t.Cleanup(func() { _ = next.Close(ctx) })
	if count, err := next.ResumeStale(ctx); err != nil || count != 0 {
		t.Fatalf("disabled startup resumed %d tasks: %v", count, err)
	}
	res = historyRequest(t, next, "GET", "history/tasks", "", 200)
	if res["automaticEnabled"] != false || res["items"].([]any)[0].(map[string]any)["state"] != "paused" {
		t.Fatalf("restart status: %v", res)
	}
	if _, err := db.Exec(`INSERT INTO monitor_targets(id,target_type,target_id) VALUES(1,'game',570);
		INSERT INTO monitor_sources(id,target_type,target_id,source,priority,active) VALUES(1,'game',570,'manual',1,1)`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "names")
	seedGame(t, db, 620, "Portal 2")
	sum, err := next.Tick(ctx)
	if err != nil || sum["swept"] != 0 || sum["namesQueued"] != 1 {
		t.Fatalf("disabled tick: %v, %v", sum, err)
	}
	waitForBatches(t, next)
	if got := lookupState(t, db, 620); got != nameLookupNamed {
		t.Fatalf("name lookup = %q", got)
	}
	t.Setenv("HOLDEXAR_TEST_HISTORY_RUNNER_MODE", "ok")
	manual := historyRequest(t, next, "POST", "games/570/history/collect?region=cn", "", 200)
	waitForBatches(t, next)
	if task := getTaskByID(t, db, int64(manual["taskId"].(float64))); task.State != StateCompleted {
		t.Fatalf("manual task required an extra tick: %+v", task)
	}
	if task := getTaskByID(t, db, auto.ID); task.Retries != 0 || task.LastError != "" || task.FinishedAt != "" {
		t.Fatalf("paused task changed: %+v", task)
	}
	historyRequest(t, next, "PUT", "history/automatic", `{"enabled":true}`, 200)
	waitForBatches(t, next)
	if task := getTaskByID(t, db, auto.ID); task.State != StateCompleted || task.Retries != 0 || task.RowsStored != 1 {
		t.Fatalf("resume failed: %+v", task)
	}
}

func TestPausedHistoryDefersRetriesButCollectsFinishedBatches(t *testing.T) {
	ctx := context.Background()
	svc, db, _, clk, _ := openTestHistory(t, func(o *ServiceOptions) {
		o.ProviderPath = filepath.Join(o.DataDir, "missing")
	})
	retry, _, _ := svc.CreateTask(ctx, "retry", KindIncremental, "[1]", 1)
	if err := svc.Settle(ctx, retry.ID, StateFailed, 10, "timeout"); err != nil {
		t.Fatal(err)
	}
	claimed, _, _ := svc.CreateTask(ctx, "claimed", KindFirstFetch, "[2]", 2)
	path, err := svc.writeBatchFile(ctx, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(svc.RunningDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(svc.RunningDir(), filepath.Base(path))); err != nil {
		t.Fatal(err)
	}
	finished, _, _ := svc.CreateTask(ctx, "finished", KindFirstFetch, "[3]", 2)
	writeJSONFile(t, filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d.json", finished.ID)), engineDoneFile{
		TaskID: finished.ID, State: StateCompleted,
	})
	progress := filepath.Join(svc.DoneDir(), fmt.Sprintf("task-%d-progress.json", claimed.ID))
	writeJSONFile(t, progress, map[string]int{"offset": 5})
	clk.Advance(2 * retryDelay)
	historyRequest(t, svc, "PUT", "history/automatic", `{"enabled":false}`, 200)
	sum, err := svc.Tick(ctx)
	if err != nil || sum["collected"] != 1 || getTaskByID(t, db, finished.ID).State != StateCompleted {
		t.Fatalf("collect while paused: %v, %v", sum, err)
	}
	if !isRegularFile(path) || !isRegularFile(progress) || getTaskByID(t, db, claimed.ID).Retries != 0 || svc.hasBatchFile(retry.ID) {
		t.Fatal("disabled tick changed retry, claimed or progress files")
	}
	historyRequest(t, svc, "PUT", "history/automatic", `{"enabled":true}`, 200)
	if !svc.hasBatchFile(retry.ID) {
		t.Fatal("retry did not resume")
	}
}

func TestSingleRegionAndIncompleteHistoryDoNotCoverOtherRegions(t *testing.T) {
	ctx := context.Background()
	svc, db, _, _, _ := openTestHistory(t)
	seedRegions(t, db)
	seedGame(t, db, 1, "游戏")
	if _, err := db.Exec(`INSERT INTO monitor_targets(id,target_type,target_id) VALUES(1,'game',1),(2,'game',2),(3,'game',3);
		INSERT INTO monitor_sources(id,target_type,target_id,source,priority,active)
			VALUES(1,'game',1,'manual',1,1),(2,'game',2,'manual',1,1),(3,'game',3,'manual',1,1)`); err != nil {
		t.Fatal(err)
	}
	complete := func(id int64, region, state string, observations ...DoneObservation) Task {
		t.Helper()
		task, _, err := svc.EnqueueAppRegion(ctx, id, region)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.settleDone(ctx, engineDoneFile{TaskID: task.ID, State: state, Observations: observations}); err != nil {
			t.Fatal(err)
		}
		return getTaskByID(t, db, task.ID)
	}
	price := int64(100)
	complete(1, "cn", StateCompleted, DoneObservation{AppID: 1, Region: "CN", Date: "2026-11-20", PriceFen: &price})
	complete(2, "cn", StateCompleted)
	complete(3, "cn", StateCompleted)
	complete(3, "us", StateCompleted)
	for _, state := range []string{"", "unrecognized", StatePartial, StateFailed} {
		task := complete(2, "us", state)
		if task.State == StateCompleted || task.LastError == "" {
			t.Fatalf("unconfirmed state %q reported as success: %+v", state, task)
		}
	}
	for _, id := range []int64{1, 2} {
		rows, err := svc.CoverageFor(ctx, id)
		if err != nil || len(rows) != 1 || rows[0].Region != "CN" || (id == 2 && rows[0].State != CoverageUnknown) {
			t.Fatalf("unexpected coverage %d: %+v err=%v", id, rows, err)
		}
	}
	if n, err := svc.CollectUncovered(ctx); err != nil || n != 2 {
		t.Fatalf("expected two games with missing US results: %d, %v", n, err)
	}
	var id int64
	if err := db.QueryRow(`SELECT id FROM history_tasks WHERE priority=2 AND scope_json='[1,2]'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := svc.settleDone(ctx, engineDoneFile{TaskID: id, State: StateCompleted}); err != nil {
		t.Fatal(err)
	}
	complete(1, "us", StateCompleted)
	if n, err := svc.CollectUncovered(ctx); err != nil || n != 0 {
		t.Fatalf("repeated a completed full collection: %d, %v", n, err)
	}
}
