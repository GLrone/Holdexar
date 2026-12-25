package crawl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/storebrowse"
)

func TestRouteSwitchPreservesCompletedPriceBatches(t *testing.T) {
	db, gate := runtimeFixture(t)
	defer gate.Close()
	priceFixture(t, db, gate)
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code IN ('cn','hk','ru'));
 INSERT INTO app_settings(key,value_json) VALUES('crawl.workers','1'),('proxy.strategy','"direct_only"'),('proxy.follow_tun','true')`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	item := storebrowse.Item{"appid": 220, "success": 1, "visible": true, "name": "Fixture", "type": 0, "purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Fixture", "final_price_in_cents": "999", "original_price_in_cents": "1999"}}}
	var direct, proxied atomic.Int32
	var r *Runtime
	change := func(useDirect bool) {
		mode := "proxy_first"
		if useDirect {
			mode = "direct_only"
		}
		if _, err := db.Exec(`UPDATE app_settings SET value_json=json_quote(?) WHERE key='proxy.strategy'`, mode); err != nil {
			t.Error(err)
		}
		r.SwitchRoute(useDirect)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !req.URL.IsAbs() {
			t.Error("not proxied")
		}
		if proxied.Add(1) == 2 {
			change(true)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": []any{item}}})
	}))
	defer proxy.Close()
	r = New(db, gate, nil, Options{
		Fetch: func(fetchCtx context.Context, _ []int64, _ string, _ string, extra bool) (map[int64]storebrowse.Item, error) {
			if !extra && direct.Add(1) == 2 {
				change(false)
				select {
				case <-fetchCtx.Done():
					return nil, fetchCtx.Err()
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return map[int64]storebrowse.Item{220: item}, nil
		},
		ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ProxyURL: proxy.URL, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		},
		StoreBrowseURL: "http://price.example.test/IStoreBrowseService/GetItems/v1/",
	})
	id, err := r.Run(ctx, "manual", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var count, done, success, failed int
	if err := db.QueryRow(`SELECT count(*),sum(json_extract(stats_json,'$.processed')),sum(json_extract(stats_json,'$.success')),sum(json_extract(stats_json,'$.failed')) FROM crawl_jobs WHERE cycle_id=?`, id).Scan(&count, &done, &success, &failed); err != nil {
		t.Fatal(err)
	}
	if count != 1 || done != 3 || success != 3 || failed != 0 || direct.Load() != 3 || proxied.Load() != 2 {
		t.Fatalf("jobs=%d done=%d success=%d failed=%d direct=%d via proxy=%d", count, done, success, failed, direct.Load(), proxied.Load())
	}
}

func TestProxyLaneCarriesMetadataPricesAndParentLookups(t *testing.T) {
	db, gate := runtimeFixture(t)
	_, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_first"')`)
	if err != nil {
		t.Fatal(err)
	}
	var direct atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		direct.Add(1)
		http.Error(w, "unexpected direct request", http.StatusForbidden)
	}))
	t.Cleanup(origin.Close)
	intercepted := make(chan string, 8)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var input struct {
			IDs     []storebrowse.ID `json:"ids"`
			Context map[string]any   `json:"context"`
			Data    map[string]any   `json:"data_request"`
		}
		if !req.URL.IsAbs() || origin.URL != req.URL.Scheme+"://"+req.URL.Host || json.Unmarshal([]byte(req.URL.Query().Get("input_json")), &input) != nil || len(input.IDs) != 1 {
			t.Errorf("invalid forwarded request %s", req.URL)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		id := input.IDs[0].AppID
		item := storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": "Proxy fixture"}
		switch {
		case id == 221:
			intercepted <- "parent"
			item["purchase_options"] = []any{map[string]any{"packageid": "39", "purchase_option_name": "Proxy fixture", "final_price_in_cents": "999", "original_price_in_cents": "1999"}}
		case input.Data["include_release"] == true:
			intercepted <- "metadata:" + input.Context["language"].(string)
		default:
			intercepted <- "price"
			item["related_items"] = map[string]any{"parent_appid": 221}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": []storebrowse.Item{item}}})
	}))
	t.Cleanup(proxy.Close)
	r := New(db, gate, nil, Options{
		ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ProxyURL: proxy.URL, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		},
		StoreBrowseURL: origin.URL + "/IStoreBrowseService/GetItems/v1/",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cycleID, err := r.Run(ctx, "scheduled", []Spec{{Scope: "appids", AppIDs: []int64{220}}})
	if err != nil {
		t.Fatal(err)
	}
	var price int
	var status string
	if err := db.QueryRow("SELECT price FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT status FROM price_cycles WHERE id=?", cycleID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	close(intercepted)
	got := map[string]int{}
	for req := range intercepted {
		got[req]++
	}
	if direct.Load() != 0 || price != 999 || status != "completed" || len(got) != 4 || got["metadata:schinese"] != 1 || got["metadata:english"] != 1 || got["price"] != 1 || got["parent"] != 1 {
		t.Fatalf("intercepted=%v direct=%d price=%d status=%s", got, direct.Load(), price, status)
	}
	var runStatus, exitIP, endpoint, node string
	var tasks, successes, requests, responses int
	err = db.QueryRow(`SELECT run.status,run.task_count,run.success_count,exit.exit_ip,exit.endpoint,exit.node,exit.requests,exit.success
		FROM crawl_jobs job JOIN proxy_job_runs run ON run.crawl_job_id=job.id
		JOIN proxy_run_exits exit ON exit.run_id=run.id WHERE job.cycle_id=?`, cycleID).
		Scan(&runStatus, &tasks, &successes, &exitIP, &endpoint, &node, &requests, &responses)
	if err != nil || runStatus != "success" || tasks != 1 || successes != 1 || exitIP != "192.0.2.42" || endpoint != "store_browse" || node != "fixture" || requests != 4 || responses != 4 {
		t.Fatalf("run status=%q tasks=%d successes=%d exit=%q endpoint=%q node=%q requests=%d responses=%d err=%v", runStatus, tasks, successes, exitIP, endpoint, node, requests, responses, err)
	}
}

func TestCrawlJobContinuesWhenProxyTelemetryCannotBeSaved(t *testing.T) {
	for _, statement := range []string{"INSERT", "UPDATE"} {
		t.Run(statement, func(t *testing.T) {
			db, gate := runtimeFixture(t)
			if _, err := db.Exec(`CREATE TRIGGER fail_proxy_telemetry BEFORE ` + statement +
				` ON proxy_job_runs BEGIN SELECT RAISE(FAIL, 'fixture telemetry failure'); END`); err != nil {
				t.Fatal(err)
			}
			var failures atomic.Int32
			r := New(db, gate, nil, Options{
				Log: func(format string, args ...any) {
					if strings.Contains(format, "作业记录") {
						failures.Add(1)
					}
				},
				Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
					return map[int64]storebrowse.Item{ids[0]: {"appid": ids[0], "success": 1, "visible": true, "type": 0, "name": "Telemetry fixture", "is_free": true}}, nil
				},
			})
			id, err := r.Run(context.Background(), "scheduled", []Spec{{Scope: "appids", AppIDs: []int64{220}}})
			if err != nil {
				t.Fatal(err)
			}
			var status, observation string
			err = db.QueryRow(`SELECT cycle.status,price.attempt_outcome FROM price_cycles cycle,game_current_prices price
				WHERE cycle.id=? AND price.appid=220 AND price.region_code='CN'`, id).Scan(&status, &observation)
			if err != nil || status != "completed" || observation != "success" || failures.Load() != 1 {
				t.Fatalf("status=%s observation=%s telemetry failures=%d err=%v", status, observation, failures.Load(), err)
			}
		})
	}
}

func TestRecoverMarksOrphanProxyRunsInterrupted(t *testing.T) {
	db, gate := runtimeFixture(t)
	if _, err := db.Exec(`INSERT INTO proxy_job_runs(id,kind,status,started_at,error_summary) VALUES
		(1,'crawl','running','2026-11-08 12:00:00.000000','{"by_error":{"connect":1}}'),
		(2,'crawl','running','2026-11-10 12:00:00.000000',NULL)`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.November, 9, 12, 0, 0, 0, beijing)
	r := New(db, gate, nil, Options{Now: func() time.Time { return now }})
	if err := r.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status, fresh string
	var interrupted, connectErrors int
	err := db.QueryRow(`SELECT status,json_extract(error_summary,'$.interrupted'),json_extract(error_summary,'$.by_error.connect'),
		(SELECT status FROM proxy_job_runs WHERE id=2) FROM proxy_job_runs WHERE id=1`).Scan(&status, &interrupted, &connectErrors, &fresh)
	if err != nil || status != "interrupted" || interrupted != 1 || connectErrors != 1 || fresh != "running" {
		t.Fatalf("status=%q interrupted=%d connect errors=%d later run=%q err=%v", status, interrupted, connectErrors, fresh, err)
	}
}

func TestProxyLaneAdmissionAndFailureNeverUseDirect(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + listener.Addr().String()
	listener.Close()
	for _, test := range []struct {
		name  string
		lanes func(context.Context) ([]proxypool.CrawlLane, error)
		jobs  int
	}{
		{name: "missing planner"},
		{name: "empty plan", lanes: func(context.Context) ([]proxypool.CrawlLane, error) { return nil, nil }},
		{name: "planner error", lanes: func(context.Context) ([]proxypool.CrawlLane, error) { return nil, errors.New("controller unavailable") }},
		{name: "invalid lane", lanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		}},
		{name: "listener stopped after admission", jobs: 1, lanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ProxyURL: refused, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, gate := runtimeFixture(t)
			priceFixture(t, db, gate)
			if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_only"')`); err != nil {
				t.Fatal(err)
			}
			var direct atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				direct.Add(1)
				http.Error(w, "unexpected direct request", http.StatusForbidden)
			}))
			t.Cleanup(origin.Close)
			r := New(db, gate, nil, Options{ProxyLanes: test.lanes, StoreBrowseURL: origin.URL, Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
				direct.Add(1)
				return nil, errors.New("unexpected direct fetch")
			}})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			id, err := r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
			if err != nil {
				t.Fatal(err)
			}
			var price, jobs int
			var state string
			if err := db.QueryRow("SELECT price FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT count(*) FROM crawl_jobs WHERE cycle_id=?", id).Scan(&jobs); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT json_extract(specs_json,'$[0].execution.state') FROM price_cycles WHERE id=?", id).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if price != 1999 || jobs != test.jobs || direct.Load() != 0 || state != "deferred" {
				t.Fatalf("price=%d jobs=%d direct=%d state=%s", price, jobs, direct.Load(), state)
			}
		})
	}
}

func TestProxyWorkerCountKeepsAllLanesAvailable(t *testing.T) {
	db, gate := runtimeFixture(t)
	lanes := make([]proxypool.CrawlLane, 9)
	for i := range lanes {
		lanes[i] = proxypool.CrawlLane{
			ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", 20000+i),
			ExitIP:   fmt.Sprintf("192.0.2.%d", i+1),
			Node:     fmt.Sprintf("node-%d", i+1),
		}
	}
	r := New(db, gate, nil, Options{ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
		return lanes, nil
	}})
	for _, test := range []struct {
		kind, workersJSON string
		want              int
	}{
		{kind: "manual", workersJSON: "null", want: 9},
		{kind: "manual", workersJSON: "2.5", want: 2},
		{kind: "manual", workersJSON: "true", want: 9},
		{kind: "missing", workersJSON: "99", want: 6},
		{kind: "repair", workersJSON: "null", want: 6},
		{kind: "repair", workersJSON: "2", want: 2},
	} {
		if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('crawl.workers',?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, test.workersJSON); err != nil {
			t.Fatal(err)
		}
		transport, err := r.planProxyTransport(context.Background(), test.kind, &proxyRunTrace{nodes: map[string]string{}})
		if err != nil || transport.workers() != test.want || len(transport.lanes) != len(lanes) {
			t.Fatalf("kind=%s config=%s workers=%d lanes=%d err=%v", test.kind, test.workersJSON, transport.workers(), len(transport.lanes), err)
		}
	}
}

func TestUnavailableProxyRejectsManualHTTPBeforeJobCreation(t *testing.T) {
	db, gate := runtimeFixture(t)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_first"')`); err != nil {
		t.Fatal(err)
	}
	r := New(db, gate, nil, Options{})
	mux := http.NewServeMux()
	r.Register(mux, context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/crawl/run", strings.NewReader(`{"scope":"appids","appids":[220]}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var jobs int
	if err := db.QueryRow("SELECT count(*) FROM crawl_jobs").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusConflict || jobs != 0 || !strings.Contains(rec.Body.String(), errProxyNotReady.Error()) {
		t.Fatalf("status=%d jobs=%d body=%s", rec.Code, jobs, rec.Body.String())
	}
}

func TestNetworkTakeoverDefersRemainingCycleStagesOnly(t *testing.T) {
	db, gate := runtimeFixture(t)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_first"')`); err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		item := storebrowse.Item{"appid": 220, "success": 1, "visible": true, "type": 0, "name": "Network fixture", "is_free": true}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": []storebrowse.Item{item}}})
	}))
	t.Cleanup(proxy.Close)
	checks := 0
	idle := make(chan bool, 2)
	r := New(db, gate, nil, Options{
		AfterIdle: func(stopped bool) { idle <- stopped },
		ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ProxyURL: proxy.URL, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		},
		StoreBrowseURL: proxy.URL + "/IStoreBrowseService/GetItems/v1/",
		NetworkBlocked: func(context.Context) bool {
			checks++
			return checks >= 2
		},
		Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": "Network fixture", "is_free": true}
			}
			return out, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := r.Run(ctx, "scheduled", []Spec{
		{Scope: "appids", AppIDs: []int64{220}},
		{Scope: "appids", AppIDs: []int64{221}},
		{Scope: "appids", AppIDs: []int64{222}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var status, encoded string
	if err := db.QueryRow("SELECT status,specs_json FROM price_cycles WHERE id=?", id).Scan(&status, &encoded); err != nil {
		t.Fatal(err)
	}
	var specs []Spec
	if err := json.Unmarshal([]byte(encoded), &specs); err != nil {
		t.Fatal(err)
	}
	if status != "partial" || checks != 2 || specs[0].Execution["state"] != "done" {
		t.Fatalf("status=%s checks=%d specs=%s", status, checks, encoded)
	}
	for _, spec := range specs[1:] {
		reason, _ := spec.Execution["reason"].(string)
		if spec.Execution["state"] != "deferred" || spec.Execution["jobId"] != nil || !strings.Contains(reason, "本机网络被其他软件接管") {
			t.Fatalf("remaining stages=%s", encoded)
		}
	}
	if _, err := r.StartJob(ctx, "appids", []int64{221}, nil, "manual", nil); err != nil {
		t.Fatal(err)
	}
	<-idle
	select {
	case <-idle:
	case <-ctx.Done():
		t.Fatal("standalone job did not settle")
	}
	if checks != 2 {
		t.Fatalf("standalone manual job checked the cycle gate: %d", checks)
	}
}

func TestDirectStrategyIgnoresNetworkTakeoverAndCapsWorkers(t *testing.T) {
	db, gate := runtimeFixture(t)
	r := New(db, gate, nil, Options{
		NetworkBlocked: func(context.Context) bool { return true },
		Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": "Direct fixture", "is_free": true}
			}
			return out, nil
		},
	})
	ctx := context.Background()
	ready, err := r.Readiness(ctx, nil)
	if err != nil || !ready.TransportReady || ready.Strategy != "direct_only" || ready.Reason != "" {
		t.Fatalf("direct Readiness under takeover=%+v err=%v", ready, err)
	}
	tr, err := r.directTransport(ctx)
	if err != nil || tr.workers() != directCrawlWorkers {
		t.Fatalf("direct workers=%d err=%v", tr.workers(), err)
	}
	cycleID, err := r.Run(ctx, "scheduled", []Spec{{Scope: "appids", AppIDs: []int64{220}}})
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM price_cycles WHERE id=?", cycleID).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("direct cycle status=%q err=%v", status, err)
	}
}

func TestStartCyclePreflightUnderProxyFirstRejectsAndReleasesBeforeQueuing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		blocked    bool
		lanes      func(context.Context) ([]proxypool.CrawlLane, error)
		wantCode   int
		wantDetail string
	}{
		{
			name:       "network takeover returns 409",
			blocked:    true,
			wantCode:   http.StatusConflict,
			wantDetail: netenv.TakeoverReason,
		},
		{
			name:       "nil ProxyLanes returns 409",
			wantCode:   http.StatusConflict,
			wantDetail: errProxyNotReady.Error(),
		},
		{
			name:       "ProxyLanes error returns 409",
			lanes:      func(context.Context) ([]proxypool.CrawlLane, error) { return nil, errors.New("lanes unavailable") },
			wantCode:   http.StatusConflict,
			wantDetail: errProxyNotReady.Error(),
		},
		{
			name:       "empty ProxyLanes returns 409",
			lanes:      func(context.Context) ([]proxypool.CrawlLane, error) { return nil, nil },
			wantCode:   http.StatusConflict,
			wantDetail: errProxyNotReady.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, gate := runtimeFixture(t)
			priceFixture(t, db, gate)
			if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_first"')`); err != nil {
				t.Fatal(err)
			}
			prevOnEnd := occupancy.OnCrawlEnd
			endFired := make(chan struct{}, 1)
			occupancy.OnCrawlEnd = func() {
				select {
				case endFired <- struct{}{}:
				default:
				}
			}
			t.Cleanup(func() { occupancy.OnCrawlEnd = prevOnEnd })

			r := New(db, gate, nil, Options{
				NetworkBlocked: func(context.Context) bool { return tc.blocked },
				ProxyLanes:     tc.lanes,
			})
			mux := http.NewServeMux()
			r.Register(mux, context.Background())
			req := httptest.NewRequest(http.MethodPost, "/api/v1/crawl/run", strings.NewReader(`{"scope":"all"}`))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			var cycles, jobs int
			if err := db.QueryRow("SELECT count(*) FROM price_cycles").Scan(&cycles); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT count(*) FROM crawl_jobs").Scan(&jobs); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tc.wantCode || cycles != 0 || jobs != 0 || !strings.Contains(rec.Body.String(), tc.wantDetail) {
				t.Fatalf("status=%d cycles=%d jobs=%d body=%s wantDetail=%q", rec.Code, cycles, jobs, rec.Body.String(), tc.wantDetail)
			}
			select {
			case <-endFired:
			case <-time.After(2 * time.Second):
				t.Fatal("preflight rejection did not release occupancy and fire OnCrawlEnd")
			}
			if occupancy.CurrentHolder() != "" {
				t.Fatalf("occupancy remained held: %q", occupancy.CurrentHolder())
			}
		})
	}
}

func TestStartCycleUnderProxyFirstQueuesWhenLanesReady(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_first"')`); err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		item := storebrowse.Item{"appid": 220, "success": 1, "visible": true, "type": 0, "name": "Proxy cycle", "is_free": true}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": []storebrowse.Item{item}}})
	}))
	t.Cleanup(proxy.Close)
	afterDone := make(chan struct{})
	var ready atomic.Bool
	r := New(db, gate, nil, Options{
		Board:          func(context.Context, string) ([]int64, error) { return nil, nil },
		NetworkBlocked: func(context.Context) bool { return false },
		WaitForProxy: func(context.Context) {
			if occupancy.CrawlerBusy() || ready.Swap(true) {
				t.Error("proxy must recover once outside crawl occupancy")
			}
		},
		ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			if !ready.Load() {
				return nil, errors.New("rebuilding")
			}
			return []proxypool.CrawlLane{{ProxyURL: proxy.URL, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		},
		StoreBrowseURL: proxy.URL + "/IStoreBrowseService/GetItems/v1/",
		AfterCycle: func(context.Context, int64) error {
			close(afterDone)
			return nil
		},
	})
	mux := http.NewServeMux()
	r.Register(mux, context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/crawl/run", strings.NewReader(`{"scope":"all"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"queued":true`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-afterDone:
	case <-time.After(5 * time.Second):
		t.Fatal("ready proxy_first StartCycle did not complete")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM crawl_jobs WHERE status='done'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("jobs=%d err=%v", count, err)
	}
}

func TestEarlyProxyEOFHandsOffSameBatch(t *testing.T) {
	db, gate := runtimeFixture(t)
	defer gate.Close()
	priceFixture(t, db, gate)
	planExec(t, db, `UPDATE games SET header_image='https://example.test/img',developers='["Dev"]',publishers='["Pub"]',positive_rate=9000,review_count=100,updated_at=datetime('now','+8 hours') WHERE appid=220;
 INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_only"'),('crawl.workers','1')`)
	var lost, good atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		lost.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer bad.Close()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		good.Add(1)
		fmt.Fprint(w, `{"response":{"store_items":[{"appid":220,"success":1,"visible":true,"name":"Fixture","type":0,"purchase_options":[{"packageid":"39","purchase_option_name":"Fixture","final_price_in_cents":"999","original_price_in_cents":"1999"}]}]}}`)
	}))
	defer ok.Close()
	r := New(db, gate, nil, Options{StoreBrowseURL: "http://fixture.example.test/items", ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
		return []proxypool.CrawlLane{{Node: "bad", ExitIP: "192.0.2.41", ProxyURL: bad.URL}, {Node: "good", ExitIP: "192.0.2.42", ProxyURL: ok.URL}}, nil
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id, err := r.Run(ctx, "manual", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var price, done, success, fail int
	if err := db.QueryRow("SELECT price FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT json_extract(stats_json,'$.processed'),json_extract(stats_json,'$.success'),json_extract(stats_json,'$.failed') FROM crawl_jobs WHERE cycle_id=?", id).Scan(&done, &success, &fail); err != nil {
		t.Fatal(err)
	}
	if lost.Load() != 1 || good.Load() != 1 || price != 999 || done != 1 || success != 1 || fail != 0 {
		t.Fatalf("bad=%d good=%d price=%d done=%d success=%d failed=%d", lost.Load(), good.Load(), price, done, success, fail)
	}
}

func TestRepairStopsReplayingUnknownTargetsAfterEmptyResponse(t *testing.T) {
	db, gate := runtimeFixture(t)
	defer gate.Close()
	planExec(t, db, `INSERT INTO crawl_jobs(kind,status,stats_json) VALUES('repair','failed','{"targets":{"tasks":[{"region":"CN","appids":[99999]}]},"targetStartedAt":"2026-01-01T00:00:00"}')`)
	r := New(db, gate, nil, Options{Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
		return map[int64]storebrowse.Item{}, nil
	}})
	if err := r.RunRepair(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	tasks, err := r.planner.Missing(t.Context(), 0)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("repeated=%v err=%v", tasks, err)
	}
	var now time.Duration
	result, err := r.StartJob(t.Context(), "appids", nil, nil, "repair", &now)
	if err != nil || result["id"] != nil || result["count"] != 0 {
		t.Fatalf("empty repair=%v err=%v", result, err)
	}
}

func TestProxyEOFWithAllLanesDownEndsOnce(t *testing.T) {
	db, gate := runtimeFixture(t)
	defer gate.Close()
	priceFixture(t, db, gate)
	planExec(t, db, `UPDATE games SET header_image='https://example.test/img',developers='["Dev"]',publishers='["Pub"]',positive_rate=9000,review_count=100,updated_at=datetime('now','+8 hours') WHERE appid=220;
 INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_only"')`)
	var requests atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer bad.Close()
	r := New(db, gate, nil, Options{StoreBrowseURL: "http://fixture.example.test/items", ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
		return []proxypool.CrawlLane{{Node: "first", ExitIP: "192.0.2.40", ProxyURL: bad.URL}, {Node: "second", ExitIP: "192.0.2.41", ProxyURL: bad.URL}}, nil
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id, err := r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var price, done, fail int
	var outcome string
	if err := db.QueryRow("SELECT price,attempt_outcome FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price, &outcome); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT json_extract(stats_json,'$.processed'),json_extract(stats_json,'$.failed') FROM crawl_jobs WHERE cycle_id=?", id).Scan(&done, &fail); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 || price != 1999 || outcome != "failed" || done != 1 || fail != 1 {
		t.Fatalf("requests=%d price=%d outcome=%s done=%d fail=%d", requests.Load(), price, outcome, done, fail)
	}
}

func TestFailedBatchDoesNotOverwriteNonPriceableGame(t *testing.T) {
	db, gate := runtimeFixture(t)
	defer gate.Close()
	priceFixture(t, db, gate)
	planExec(t, db, `UPDATE games SET type='COMING_SOON',header_image='https://example.test/cover' WHERE appid=220`)
	r := New(db, gate, nil, Options{Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
		return nil, errors.New("request failed")
	}})
	id, err := r.Run(t.Context(), "scheduled", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var outcome, skipped string
	if err := db.QueryRow("SELECT attempt_outcome FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COALESCE(json_extract(stats_json,'$.skipUnits[0]'),'') FROM crawl_jobs WHERE cycle_id=?", id).Scan(&skipped); err != nil {
		t.Fatal(err)
	}
	if outcome != "success" || skipped != "220:CN" {
		t.Fatalf("outcome=%q skipped=%q", outcome, skipped)
	}
}
