package crawl

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"holdexar/server-go/internal/games"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/storebrowse"
)

func serve(t *testing.T, r *Runtime) (*httptest.ResponseRecorder, func(method, path, body string) *httptest.ResponseRecorder) {
	t.Helper()
	mux := http.NewServeMux()
	r.Register(mux, context.Background())
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	return nil, do
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON：%v（%s）", err, rec.Body.String())
	}
	return out
}

func TestActiveMaintenanceProjectsRunningHealthLedger(t *testing.T) {
	r, db := readFixture(t)
	r.opts.DataDir = t.TempDir()
	pool := proxypool.PoolPath(r.opts.DataDir)
	if err := os.MkdirAll(filepath.Dir(pool), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pool, []byte("proxies:\n  - {name: fixture, type: http, server: 127.0.0.1, port: 10080}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	r.Register(mux, t.Context())
	server := httptest.NewServer(mux)
	defer server.Close()
	active := func() map[string]any {
		response, err := server.Client().Get(server.URL + "/api/v1/crawl/active")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("active status=%d: %v %v", response.StatusCode, body, err)
		}
		return body
	}
	if active()["maintenanceInfo"] != nil {
		t.Fatal("idle state reported maintenance")
	}
	if err := occupancy.BeginMaintenance(occupancy.MaintenanceHealth); err != nil {
		t.Fatal(err)
	}
	defer occupancy.EndMaintenance()
	if info := active()["maintenanceInfo"].(map[string]any); info["kind"] != "health" || info["startedAt"] != nil {
		t.Fatalf("reservation before ledger starts: %v", info)
	}
	run, err := proxypool.StartHealthRun(t.Context(), r.gate, proxypool.DefaultScheduleChannel, nil, r.opts.Now())
	if err != nil {
		t.Fatal(err)
	}
	readExec(t, db, "INSERT INTO health_observations(node_id,level,ok,run_id) VALUES ('fixture','L1',1,?)", run)
	info := active()["maintenanceInfo"].(map[string]any)
	probed, _ := info["probed"].(map[string]any)
	totals, _ := info["totals"].(map[string]any)
	if info["startedAt"] != "2026-11-06T12:00:00.123456" || probed["l1"] != float64(1) ||
		probed["l2"] != float64(0) || totals["l1"] != float64(1) || totals["l2"] != float64(1) {
		t.Fatalf("health ledger projection: %v", info)
	}
	if err := proxypool.FinishHealthRun(t.Context(), r.gate, run, proxypool.HealthRunSummary{}, r.opts.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if info := active()["maintenanceInfo"].(map[string]any); info["startedAt"] != nil {
		t.Fatalf("completed row should no longer be projected: %v", info)
	}
}

func freshQuery(ids ...string) string {
	return "/api/v1/crawl/freshness?" + joinAppids(ids)
}

func joinAppids(ids []string) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "appid=" + id
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "&"
		}
		out += p
	}
	return out
}

func TestFreshnessHTTPGuards(t *testing.T) {
	r, _ := readFixture(t)
	_, do := serve(t, r)
	rec := do("GET", "/api/v1/crawl/freshness", "")
	if rec.Code != 400 {
		t.Fatalf("空参应 400：%d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "缺少 appid 参数") {
		t.Fatal(rec.Body.String())
	}
	rec = do("GET", "/api/v1/crawl/freshness?appid=abc", "")
	if rec.Code != 422 {
		t.Fatalf("非整 appid 应 422：%d", rec.Code)
	}
	if detail, ok := decodeJSON(t, rec)["detail"].(string); !ok || detail == "" {
		t.Fatalf("422 detail 应为非空字符串：%s", rec.Body.String())
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = strconv.Itoa(i + 1)
	}
	rec = do("GET", freshQuery(many...), "")
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "一次最多查询 200 个 appid") {
		t.Fatalf("201 个应 400：%d %s", rec.Code, rec.Body.String())
	}
}

func TestFreshnessHTTPDedupOrder(t *testing.T) {
	r, db := readFixture(t)
	readExec(t, db, `INSERT INTO game_current_prices(appid,region_code,discount_percent,fail_count,price_status,attempt_outcome,steam_answer,last_success_at,updated_at)
		VALUES(10,'CN',0,0,'ok','success','ok','2026-11-06 10:00:00','2026-11-06 10:00:00')`)
	_, do := serve(t, r)
	rec := do("GET", freshQuery("10", "20", "10"), "")
	if rec.Code != 200 {
		t.Fatalf("重复参数应 200：%d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 2 {
		t.Fatalf("应去重为 2 项：%s", rec.Body.String())
	}
	if payload.Items[0]["appid"] != float64(10) || payload.Items[1]["appid"] != float64(20) {
		t.Fatal("去重必须保序")
	}
	item := payload.Items[0]
	if _, ok := item["regions"].(map[string]any); !ok {
		t.Fatal("regions 明细缺失")
	}
}

func TestImportHTTPValidation(t *testing.T) {
	r, _ := readFixture(t)
	_, do := serve(t, r)
	cases := []struct {
		name string
		body string
		want int
	}{
		{"空列表", `{"appids": []}`, 422},
		{"101 个", `{"appids": [` + stringOf101() + `]}`, 422},
		{"非整元素", `{"appids": ["abc"]}`, 422},
		{"带小数", `{"appids": [2.9]}`, 422},
		{"缺字段", `{}`, 422},
		{"顶层非对象", `[1]`, 422},
		{"列表类型", `{"appids": "abc"}`, 422},
	}
	for _, tc := range cases {
		rec := do("POST", "/api/v1/crawl/import", tc.body)
		if rec.Code != tc.want {
			t.Fatalf("%s 应 %d：%d %s", tc.name, tc.want, rec.Code, rec.Body.String())
		}
		if detail, ok := decodeJSON(t, rec)["detail"].(string); !ok || detail == "" {
			t.Fatalf("%s detail 应为非空字符串：%s", tc.name, rec.Body.String())
		}
	}
}

func stringOf101() string {
	parts := make([]string, 101)
	for i := range parts {
		parts[i] = "1"
	}
	return joinStrings(parts, ",")
}

func joinStrings(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}

func TestImportHTTPClassification(t *testing.T) {
	r, db := readFixture(t)
	r.ImportAppids = func(ctx context.Context, appids []any) (map[string]any, error) {
		return games.ImportAppids(ctx, db, appids)
	}
	readExec(t, db, `INSERT INTO games(appid,name,type,is_epic,is_hb,hl_flag,pp_flag,diff_fen,removed_strikes,view_count,
		family_sharing,trading_cards,is_adult,is_visual_novel,positive_reviews,review_count,updated_at)
		VALUES(220,'Fixture','game',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-06 10:00:00'),
		      (221,'SeedPlaceholder','game',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-06 10:00:00')`)
	readExec(t, db, `INSERT INTO game_current_prices(appid,region_code,currency,price,cny_fen,discount_percent,sub_id,price_status,fail_count,attempt_outcome,steam_answer,last_success_at,updated_at)
		VALUES(220,'CN','CNY',1000,1000,0,100,'ok',0,'success','ok','2026-11-06 10:00:00','2026-11-06 10:00:00')`)
	_, do := serve(t, r)
	rec := do("POST", "/api/v1/crawl/import", `{"appids": [0, 220, 221, -5]}`)
	if rec.Code != 200 {
		t.Fatalf("有效列表应 200：%d %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON(t, rec)
	if body["fail"] != float64(2) || body["own"] != float64(1) || body["ok"] != float64(1) {
		t.Fatal(body)
	}
	results, _ := body["results"].([]any)
	first, _ := results[0].(map[string]any)
	if first["appid"] != float64(0) || first["status"] != "fail" {
		t.Fatal(first)
	}
	rec = do("POST", "/api/v1/crawl/import", `{"appids": [true, " 7 "]}`)
	if rec.Code != 200 {
		t.Fatalf("宽松强转应 200：%d %s", rec.Code, rec.Body.String())
	}
}

func TestStartCycleTriggersAfterCycle(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	var afterMu sync.Mutex
	var gotCycleID int64
	afterDone := make(chan struct{})
	r := New(db, gate, nil, Options{
		Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{
					"appid": id, "success": 1, "visible": true, "type": 0, "name": "验证游戏",
					"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
				}
			}
			return out, nil
		},
		AfterCycle: func(_ context.Context, cycleID int64) error {
			afterMu.Lock()
			gotCycleID = cycleID
			afterMu.Unlock()
			close(afterDone)
			return nil
		},
	})
	_, do := serve(t, r)
	rec := do("POST", "/api/v1/crawl/run", `{"scope": "all"}`)
	if rec.Code != 200 {
		t.Fatalf("scope=all run status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-afterDone:
	case <-time.After(5 * time.Second):
		t.Fatal("StartCycle did not invoke AfterCycle")
	}
	afterMu.Lock()
	defer afterMu.Unlock()
	if gotCycleID <= 0 {
		t.Fatalf("AfterCycle received invalid cycleID=%d", gotCycleID)
	}
}

func TestStopCrawlAcceptsJSONBodyAndQuery(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	released := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(released) }) }
	defer release()
	started := make(chan struct{}, 1)
	r := New(db, gate, nil, Options{
		Fetch: func(ctx context.Context, ids []int64, cc, _ string, extras bool) (map[int64]storebrowse.Item, error) {
			if !extras && cc == "us" {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-released:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return map[int64]storebrowse.Item{220: {
				"appid": 220, "success": 1, "visible": true, "type": 0, "name": "验证游戏",
				"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
			}}, nil
		},
	})
	_, do := serve(t, r)
	// Invalid body jobId -> 422
	badRec := do("POST", "/api/v1/crawl/stop", `{"jobId": 0}`)
	if badRec.Code != 422 {
		t.Fatalf("jobId=0 expected 422, got %d %s", badRec.Code, badRec.Body.String())
	}
	// Empty body when idle -> 200 stopped:false
	emptyRec := do("POST", "/api/v1/crawl/stop", `{}`)
	if emptyRec.Code != 200 || decodeJSON(t, emptyRec)["stopped"] != false {
		t.Fatalf("empty body stop unexpected: %d %s", emptyRec.Code, emptyRec.Body.String())
	}

	runRec := do("POST", "/api/v1/crawl/run", `{"scope": "appids", "appids": [220], "regions": ["us"]}`)
	if runRec.Code != 200 {
		t.Fatalf("start job status=%d body=%s", runRec.Code, runRec.Body.String())
	}
	jobID := int64(decodeJSON(t, runRec)["id"].(float64))
	<-started

	// Mismatched jobId in JSON body -> stopped:false (proves body jobId was actually parsed!)
	missRec := do("POST", "/api/v1/crawl/stop", `{"jobId": 999999}`)
	if missRec.Code != 200 || decodeJSON(t, missRec)["stopped"] != false {
		t.Fatalf("mismatched jobId expected stopped:false, got %d %s", missRec.Code, missRec.Body.String())
	}
	// Matching jobId in JSON body -> stopped:true
	okRec := do("POST", "/api/v1/crawl/stop", `{"jobId": `+strconv.FormatInt(jobID, 10)+`, "chain": false}`)
	if okRec.Code != 200 || decodeJSON(t, okRec)["stopped"] != true {
		t.Fatalf("matching body jobId expected stopped:true, got %d %s", okRec.Code, okRec.Body.String())
	}
	release()
}

func TestStartCycleSucceedsWhenSpecialsBoardReturns429(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('crawl.catalog_refresh','true') ON CONFLICT(key) DO UPDATE SET value_json='true'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(221,'目录游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	var boardMu sync.Mutex
	boardCalls := 0
	var finishedBeforeBoard int
	var gotCycleID int64
	afterDone := make(chan struct{})
	r := New(db, gate, nil, Options{
		Board: func(_ context.Context, board string) ([]int64, error) {
			boardMu.Lock()
			boardCalls++
			if err := db.QueryRow("SELECT count(*) FROM crawl_jobs WHERE status='done'").Scan(&finishedBeforeBoard); err != nil {
				t.Error(err)
			}
			boardMu.Unlock()
			return nil, errors.New("http 429 too many requests: " + board)
		},
		Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{
					"appid": id, "success": 1, "visible": true, "type": 0, "name": "验证游戏",
					"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
				}
			}
			return out, nil
		},
		AfterCycle: func(_ context.Context, cycleID int64) error {
			gotCycleID = cycleID
			close(afterDone)
			return nil
		},
	})
	_, do := serve(t, r)
	rec := do("POST", "/api/v1/crawl/run", `{"scope": "all"}`)
	if rec.Code != 200 {
		t.Fatalf("expected StartCycle 200 even when specials returns 429, got %d %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON(t, rec)
	if body["queued"] != true || body["scope"] != "all" {
		t.Fatalf("unexpected StartCycle body: %v", body)
	}
	select {
	case <-afterDone:
	case <-time.After(5 * time.Second):
		t.Fatal("StartCycle did not complete background cycle")
	}
	boardMu.Lock()
	called := boardCalls
	boardMu.Unlock()
	if called == 0 {
		t.Fatal("expected Board(specials) to be attempted in background runCycle")
	}
	if finishedBeforeBoard != 2 || body["id"] == nil {
		t.Fatalf("jobs done before optional board=%d, accepted=%v", finishedBeforeBoard, body)
	}
	var specsRaw string
	if err := db.QueryRow(`SELECT specs_json FROM price_cycles WHERE id=?`, gotCycleID).Scan(&specsRaw); err != nil {
		t.Fatal(err)
	}
	var specs []Spec
	if err := json.Unmarshal([]byte(specsRaw), &specs); err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, s := range specs {
		name := s.Scope
		if name == "" {
			name = s.Kind
		}
		state, _ := s.Execution["state"].(string)
		states[name] = state
	}
	if states["pool"] != "done" || states["catalog"] != "done" || states["specials"] != "deferred" {
		t.Fatalf("unexpected stage states=%v specs=%s", states, specsRaw)
	}
}

func TestManualCycleDoesNotAcceptWithoutJob(t *testing.T) {
	for _, empty := range []bool{true, false} {
		db, gate := runtimeFixture(t)
		if !empty {
			priceFixture(t, db, gate)
			if _, err := db.Exec("CREATE TRIGGER refuse_job BEFORE INSERT ON crawl_jobs BEGIN SELECT RAISE(ABORT, 'job unavailable'); END"); err != nil {
				t.Fatal(err)
			}
		}
		r := New(db, gate, nil, Options{})
		_, do := serve(t, r)
		res := do("POST", "/api/v1/crawl/run", `{"scope":"all"}`)
		if res.Code == http.StatusOK || occupancy.CrawlerBusy() {
			t.Errorf("empty=%v status=%d body=%s", empty, res.Code, res.Body.String())
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := r.Close(ctx); err != nil {
			t.Fatal(err)
		}
		cancel()
	}
}
