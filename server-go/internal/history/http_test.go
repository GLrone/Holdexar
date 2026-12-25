package history

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHistoryHTTPHandlers(t *testing.T) {
	svc, db, _, clk, _ := openTestHistory(t)
	mux := http.NewServeMux()
	svc.Register(mux)
	ctx := context.Background()

	// Empty list returns valid JSON items array.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/history/tasks", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET empty status = %d body=%s", rec.Code, rec.Body.String())
	}
	var emptyResp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyResp); err != nil || emptyResp.Items == nil || len(emptyResp.Items) != 0 {
		t.Fatalf("GET empty body = %s err=%v", rec.Body.String(), err)
	}

	// Create tasks with various scope_json shapes to verify scopeAppCount.
	tEmpty, _, _ := svc.CreateTask(ctx, "scope:empty", KindFirstFetch, `[]`, 2)
	clk.Advance(time.Second)
	tOne, _, _ := svc.CreateTask(ctx, "scope:one", KindFirstFetch, `[730]`, 1)
	clk.Advance(time.Second)
	tMany, _, _ := svc.CreateTask(ctx, "scope:many", KindFirstFetch, `[10,20,30]`, 2)
	clk.Advance(time.Second)
	tInvalid, _, _ := svc.CreateTask(ctx, "scope:bad", KindFirstFetch, `{bad`, 3)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/history/tasks?limit=10", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET tasks status = %d", rec.Code)
	}
	var listResp struct {
		Items []struct {
			ID       int64 `json:"id"`
			AppCount int   `json:"appCount"`
			Priority int   `json:"priority"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode listResp: %v", err)
	}
	if len(listResp.Items) != 4 {
		t.Fatalf("len(items) = %d, want 4", len(listResp.Items))
	}
	gotCount := map[int64]int{}
	for _, it := range listResp.Items {
		gotCount[it.ID] = it.AppCount
	}
	if gotCount[tEmpty.ID] != 0 || gotCount[tOne.ID] != 1 || gotCount[tMany.ID] != 3 || gotCount[tInvalid.ID] != 0 {
		t.Fatalf("unexpected appCounts: %+v", gotCount)
	}

	// limit parameter respected.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/history/tasks?limit=2", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Items) != 2 {
		t.Fatalf("limit=2 got %d items err=%v", len(listResp.Items), err)
	}

	// POST collect valid appid -> created: true, then repeat -> created: false.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/games/730/history/collect", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST collect status = %d body=%s", rec.Code, rec.Body.String())
	}
	var postResp struct {
		TaskID   int64  `json:"taskId"`
		State    string `json:"state"`
		Created  bool   `json:"created"`
		Priority int    `json:"priority"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &postResp); err != nil {
		t.Fatal(err)
	}
	if !postResp.Created || postResp.TaskID == 0 || postResp.State != StatePending || postResp.Priority != 0 {
		t.Fatalf("POST collect unexpected: %+v", postResp)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/games/730/history/collect", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var postDup struct {
		TaskID  int64 `json:"taskId"`
		Created bool  `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &postDup); err != nil {
		t.Fatal(err)
	}
	if postDup.Created || postDup.TaskID != postResp.TaskID {
		t.Fatalf("POST collect repeat unexpected: %+v", postDup)
	}

	// Invalid appid path params -> 422 validation error.
	for _, badID := range []string{"0", "-5", "abc"} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/games/"+badID+"/history/collect", nil)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad appid %q status = %d, want 422", badID, rec.Code)
		}
	}

	// Single-region collect creates separate task; invalid region -> 422.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/games/730/history/collect?region=CN", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("region collect status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var regResp struct {
		TaskID  int64 `json:"taskId"`
		Created bool  `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &regResp); err != nil {
		t.Fatal(err)
	}
	if !regResp.Created || regResp.TaskID == postResp.TaskID {
		t.Fatalf("region collect unexpected: %+v (global=%+v)", regResp, postResp)
	}
	for _, badReg := range []string{"INVALID", "12", "C"} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/games/730/history/collect?region="+badReg, nil)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad region %q status = %d, want 422", badReg, rec.Code)
		}
	}

	// DB error path returns 500 JSON detail.
	_ = db.Close()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/history/tasks", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("closed DB GET status = %d, want 500", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/games/570/history/collect", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("closed DB POST status = %d, want 500", rec.Code)
	}
}
