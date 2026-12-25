package crawl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/events"
	"holdexar/server-go/internal/netcheck"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/steamevents"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
)

func runtimeFixture(t *testing.T) (*sql.DB, *store.WriteGate) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE crawl_regions SET enabled=(code='cn')"); err != nil {
		t.Fatal(err)
	}
	return db, store.NewWriteGate(db, path)
}

func priceFixture(t *testing.T, db *sql.DB, gate *store.WriteGate) {
	t.Helper()
	name, kind, cc, currency := "验证游戏", "GAME", "CN", "CNY"
	price, sub := int64(1999), int64(39)
	writer := dbwriter.NewWriter(db, gate)
	writer.Now = func() time.Time { return time.Now().In(beijing).Add(-48 * time.Hour) }
	if _, err := writer.UpsertTaskBatch(context.Background(), []dbwriter.BatchEntry{{Game: dbwriter.GameData{AppID: 220, Name: &name, NameEn: &name, Type: &kind}, Prices: []dbwriter.PriceRow{{AppID: 220, RegionCode: &cc, Currency: &currency, Price: &price, OriginalPrice: &price, SubID: &sub}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO monitor_targets(target_type,target_id) VALUES('game',220); INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',220,'favorite',100,1); INSERT INTO app_settings(key,value_json) VALUES('crawl.queue_discounts','false'),('crawl.queue_missing','false')`); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeAutomaticScheduleHTTPPriceHistoryEventsAndReads(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	planExec(t, db, `INSERT INTO app_settings(key,value_json) VALUES('crawl.catalog_refresh','false')`)
	now := time.Now().In(beijing)
	if _, err := db.Exec(`INSERT INTO steam_events(event_key,category,name_en,start_date,end_date)
		VALUES('seasonal_fixture','seasonal_sale','Fixture sale',?,?)`, now.AddDate(0, 0, -1).Format(time.DateOnly), now.AddDate(0, 0, 1).Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	windows := steamevents.NewWindows(db, gate, nil)
	if err := windows.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	var requestMu sync.Mutex
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requestMu.Lock()
		requests++
		requestMu.Unlock()
		item := storebrowse.Item{"appid": 220, "success": 1, "visible": true, "type": 0, "name": "验证游戏", "purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "验证游戏", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}}}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": []any{item}}})
	}))
	defer upstream.Close()
	client := steamhttp.New(steamhttp.Config{MaxRetries: 1})
	logs := []string{}
	r := New(db, gate, events.NewBus(), Options{EventKey: windows.KeyAt, Log: func(format string, args ...any) {
		requestMu.Lock()
		defer requestMu.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}, Fetch: func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
		batch, e := storebrowse.FetchAt(ctx, client, upstream.URL, ids, cc, lang, extras, "")
		return batch.Items, e
	}})
	scheduler := sched.NewScheduler()
	if err := r.RegisterSchedules(context.Background(), scheduler); err != nil {
		t.Fatal(err)
	}
	scheduler.StartSim(time.Now())
	if err := scheduler.SetNext("price_refresh", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	scheduler.RunSim(time.Now().Add(2 * time.Second))
	scheduler.Stop()
	var price, history, changes int
	if err := db.QueryRow("SELECT price FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow("SELECT count(*) FROM game_price_history WHERE appid=220").Scan(&history)
	_ = db.QueryRow("SELECT count(*) FROM price_events WHERE appid=220 AND event_type='PRICE_DROP'").Scan(&changes)
	if price != 999 || history != 2 || changes != 1 {
		t.Fatalf("price=%d history=%d changes=%d", price, history, changes)
	}
	var tagged int
	if err := db.QueryRow("SELECT count(*) FROM game_price_history WHERE appid=220 AND steam_event_key='seasonal_fixture' AND price=999").Scan(&tagged); err != nil || tagged != 1 {
		t.Fatalf("price observation event tag: %d %v", tagged, err)
	}
	cycles, err := r.Cycles(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(cycles) != 1 || cycles[0]["status"] != "completed" {
		t.Fatalf("cycles=%#v", cycles)
	}
	coverage, err := r.Coverage(context.Background(), cycles[0]["id"].(int64))
	if err != nil {
		t.Fatal(err)
	}
	if coverage["expectedUnits"] != int64(1) || coverage["ok"] != int64(1) {
		t.Fatalf("coverage=%#v", coverage)
	}
	requestMu.Lock()
	defer requestMu.Unlock()
	if requests != 3 {
		t.Fatalf("requests=%d want 2 metadata + 1 regional price", requests)
	}
	for _, expected := range []string{"价格更新周期 1 已开始", "价格任务 1 已开始，归属周期 1", "价格任务 1 已结束：done", "价格更新周期 1 已结束：completed"} {
		if !strings.Contains(strings.Join(logs, "\n"), expected) {
			t.Errorf("missing correlated log %q in %v", expected, logs)
		}
	}
}

func TestRuntimeHTTPAcceptsManualJobAndStopsWithoutInventingCycle(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	entered := make(chan struct{})
	var once sync.Once
	r := New(db, gate, events.NewBus(), Options{Fetch: func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	accepted, err := r.StartJob(context.Background(), "appids", []int64{220}, nil, "manual", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if _, err := r.StartJob(context.Background(), "appids", []int64{220}, nil, "manual", nil); err == nil {
		t.Fatal("second job accepted while running")
	}
	if !r.Stop(accepted["id"].(int64)) {
		t.Fatal("stop refused")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	var cycles int
	if err := db.QueryRow("SELECT status FROM crawl_jobs WHERE id=?", accepted["id"]).Scan(&status); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow("SELECT count(*) FROM price_cycles").Scan(&cycles)
	if status != "stopped" || cycles != 0 {
		t.Fatal(fmt.Sprintf("status=%s cycles=%d", status, cycles))
	}
}

func TestRuntimeFailedRequestsPreserveLastPriceAndDeferredStage(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	r := New(db, gate, nil, Options{Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
		return nil, errors.New("controlled upstream failure")
	}})
	id, err := r.Run(context.Background(), "scheduled", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var price, failed int
	var outcome, status, specs string
	if err := db.QueryRow("SELECT price,attempt_outcome FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price, &outcome); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT status,specs_json FROM price_cycles WHERE id=?", id).Scan(&status, &specs); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT json_extract(stats_json,'$.failed') FROM crawl_jobs WHERE cycle_id=?", id).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	var stages []Spec
	if err := json.Unmarshal([]byte(specs), &stages); err != nil {
		t.Fatal(err)
	}
	if price != 1999 || outcome != "failed" || status != "partial" || failed != 1 || stages[0].Execution["state"] != "deferred" || stages[0].Execution["jobId"] == nil {
		t.Fatalf("price=%d outcome=%s status=%s failed=%d stages=%s", price, outcome, status, failed, specs)
	}
}

func TestRuntimeInterruptedCyclePreservesFrozenRecoveryUnlikeUserStop(t *testing.T) {
	for _, userStop := range []bool{false, true} {
		t.Run(fmt.Sprint(userStop), func(t *testing.T) {
			db, gate := runtimeFixture(t)
			priceFixture(t, db, gate)
			entered := make(chan struct{})
			released := make(chan struct{})
			var once sync.Once
			r := New(db, gate, nil, Options{Fetch: func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
				once.Do(func() { close(entered) })
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-released:
					return nil, errors.New("controlled completion after stop")
				}
			}})
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			finished := make(chan error, 1)
			go func() { _, err := r.Run(parent, "scheduled", []Spec{{Scope: "pool"}}); finished <- err }()
			<-entered
			if userStop {
				r.Stop(0)
				close(released)
			} else {
				cancel()
			}
			if err := <-finished; err != nil {
				t.Fatal(err)
			}
			if err := r.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			var status, job string
			if err := db.QueryRow("SELECT status FROM price_cycles ORDER BY id DESC LIMIT 1").Scan(&status); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT status FROM crawl_jobs ORDER BY id DESC LIMIT 1").Scan(&job); err != nil {
				t.Fatal(err)
			}
			pending, err := r.planner.Missing(context.Background(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if userStop {
				if status != "cancelled" || job != "stopped" || len(pending) != 0 {
					t.Fatalf("user status=%s job=%s pending=%#v", status, job, pending)
				}
			} else {
				if status != "failed" || job != "failed" || len(pending) != 1 || pending[0].Region != "cn" {
					t.Fatalf("interrupt status=%s job=%s pending=%#v", status, job, pending)
				}
			}
		})
	}
}

func TestRuntimeSingleJobStopDrainsInFlightPricesWithoutEvents(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	item := storebrowse.Item{"appid": 220, "success": 1, "visible": true, "type": 0, "name": "验证游戏", "purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "验证游戏", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}}}
	release := make(chan struct{})
	var once sync.Once
	releaseOnce := func() { once.Do(func() { close(release) }) }
	defer releaseOnce()
	active := make(chan context.Context, 1)
	r := New(db, gate, nil, Options{Fetch: func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
		if !extras && cc == "us" {
			active <- ctx
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return map[int64]storebrowse.Item{220: item}, nil
	}})
	accepted, e := r.StartJob(context.Background(), "appids", []int64{220}, []string{"cn", "us"}, "manual", nil)
	if e != nil {
		t.Fatal(e)
	}
	workCtx := <-active
	deadline := time.Now().Add(5 * time.Second)
	for {
		var price int
		_ = db.QueryRow("SELECT price FROM game_current_prices WHERE appid=220 AND region_code='CN'").Scan(&price)
		if price == 999 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first region never saved")
		}
		time.Sleep(time.Millisecond)
	}
	if !r.StopJob(accepted["id"].(int64), false) {
		t.Fatal("single stop refused")
	}
	if workCtx.Err() != nil {
		t.Fatal("user stop cancelled the in-flight request instead of draining it")
	}
	releaseOnce()
	for {
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stopped job did not drain")
		}
		time.Sleep(time.Millisecond)
	}
	var status string
	var prices, events int
	_ = db.QueryRow("SELECT status FROM crawl_jobs WHERE id=?", accepted["id"]).Scan(&status)
	_ = db.QueryRow("SELECT count(*) FROM game_current_prices WHERE appid=220 AND price=999").Scan(&prices)
	_ = db.QueryRow("SELECT count(*) FROM price_events").Scan(&events)
	if status != "stopped" || prices != 2 || events != 0 {
		t.Fatalf("status=%s prices=%d events=%d", status, prices, events)
	}
}

func TestRuntimeUnsupportedTypeClearsDebtWithoutLockedPrice(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec("UPDATE game_current_prices SET price_status='missing'"); err != nil {
		t.Fatal(err)
	}
	r := New(db, gate, nil, Options{Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
		return map[int64]storebrowse.Item{220: {"appid": 220, "success": 1, "visible": true, "type": 1, "name": "演示版"}}, nil
	}})
	if _, err := r.Run(context.Background(), "scheduled", []Spec{{Scope: "pool"}}); err != nil {
		t.Fatal(err)
	}
	var kind string
	var prices, locked int
	if err := db.QueryRow("SELECT type FROM games WHERE appid=220").Scan(&kind); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow("SELECT count(*) FROM game_current_prices WHERE appid=220").Scan(&prices)
	_ = db.QueryRow("SELECT count(*) FROM price_events WHERE event_type='REGION_LOCKED'").Scan(&locked)
	if kind != "DEMO" || prices != 0 || locked != 0 {
		t.Fatalf("kind=%s prices=%d locked=%d", kind, prices, locked)
	}
}

func TestRuntimeManualHTTPToCanonicalReadsAndSSE(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	bus := events.NewBus()
	sub := bus.Subscribe()
	defer bus.Unsubscribe(sub)
	r := New(db, gate, bus, Options{Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
		return map[int64]storebrowse.Item{220: {"appid": 220, "success": 1, "visible": true, "type": 0, "name": "验证游戏", "purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "验证游戏", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}}}}, nil
	}})
	mux := http.NewServeMux()
	r.Register(mux, context.Background())
	server := httptest.NewServer(mux)
	defer server.Close()
	res, err := http.Post(server.URL+"/api/v1/crawl/run", "application/json", strings.NewReader(`{"scope":"appids","appids":[220]}`))
	if err != nil {
		t.Fatal(err)
	}
	var accepted map[string]any
	err = json.NewDecoder(res.Body).Decode(&accepted)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || accepted["id"] == nil {
		t.Fatalf("accepted=%v status=%d err=%v", accepted, res.StatusCode, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("manual job did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	for _, path := range []string{"/crawl/jobs", "/crawl/cycles", "/crawl/queue-specs", "/crawl/freshness/latest", "/crawl/price-events?event_type=PRICE_DROP"} {
		res, err := http.Get(server.URL + "/api/v1" + path)
		if err != nil {
			t.Fatal(err)
		}
		var body any
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s status=%d body=%v err=%v", path, res.StatusCode, body, err)
		}
		if path == "/crawl/jobs" {
			jobs := body.([]any)
			if len(jobs) != 1 || jobs[0].(map[string]any)["status"] != "done" {
				t.Fatalf("jobs=%v", jobs)
			}
		}
		if path == "/crawl/cycles" && len(body.([]any)) != 0 {
			t.Fatalf("manual job invented cycle=%v", body)
		}
		if path == "/crawl/price-events?event_type=PRICE_DROP" && len(body.([]any)) != 1 {
			t.Fatalf("events=%v", body)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	types := []string{}
	for {
		event, e := sub.Get(ctx)
		if e != nil {
			t.Fatalf("SSE tail=%v err=%v", types, e)
		}
		types = append(types, event.Type)
		if event.Type == "crawl.idle" {
			break
		}
	}
	if len(types) < 3 || types[0] != "job.started" || types[len(types)-2] != "job.status" {
		t.Fatalf("SSE order=%v", types)
	}
}

func TestRuntimeEmptyCycleHasFrozenEmptyResult(t *testing.T) {
	db, gate := runtimeFixture(t)
	r := New(db, gate, events.NewBus(), Options{Fetch: func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error) {
		t.Fatal("empty pool must not fetch")
		return nil, nil
	}})
	id, err := r.Run(context.Background(), "scheduled", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var status string
	var units int
	if err := db.QueryRow("SELECT status,units_expected FROM price_cycles WHERE id=?", id).Scan(&status, &units); err != nil || status != "completed" || units != 0 {
		t.Fatalf("status=%s units=%d err=%v", status, units, err)
	}
}

func TestRuntimeGridFollowsPacificDSTAndStrictNext(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, tc := range []struct {
		now   string
		hours int
		want  string
	}{
		{"2026-07-01T01:00:00+08:00", 6, "2026-07-01T07:00:00+08:00"},
		{"2026-12-01T01:00:00+08:00", 6, "2026-12-01T02:00:00+08:00"},
		{"2026-12-01T03:00:00+08:00", 48, "2026-12-03T02:00:00+08:00"},
	} {
		now, _ := time.Parse(time.RFC3339, tc.now)
		if got := nextPriceGrid(now, tc.hours).In(loc).Format(time.RFC3339); got != tc.want {
			t.Errorf("next(%s,%d)=%s want %s", tc.now, tc.hours, got, tc.want)
		}
	}
}

func TestFetchSettingsReanchorsRegisteredPriceTaskOnlyAfterCommit(t *testing.T) {
	db, gate := runtimeFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 10, 15, 0, 0, beijing)
	r := New(db, gate, events.NewBus(), Options{Now: func() time.Time { return now }})
	var changes []sched.Event
	scheduler := sched.NewScheduler(sched.WithOnEvent(func(e sched.Event) {
		if e.Kind == sched.EventSetNext && e.JobID == "price_refresh" {
			changes = append(changes, e)
		}
	}))
	if err := r.RegisterSchedules(ctx, scheduler); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	settings.Register(mux, db, gate, settings.Options{Changed: r.SettingsChanged})
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/v1/settings/fetch", strings.NewReader(body)))
		return w
	}
	if w := put(`{"price_interval_hours":1}`); w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	want := time.Date(2026, 11, 6, 11, 0, 0, 0, beijing)
	if len(changes) != 1 || !changes[0].Scheduled.Equal(want) {
		t.Fatalf("schedule changes=%v want %s", changes, want)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_interval BEFORE UPDATE ON app_settings WHEN NEW.key='crawl.price_interval_hours' BEGIN SELECT RAISE(ABORT,'controlled failure'); END`); err != nil {
		t.Fatal(err)
	}
	if w := put(`{"price_interval_hours":2}`); w.Code != 500 {
		t.Fatalf("failed write status=%d body=%s", w.Code, w.Body.String())
	}
	var interval int
	if err := db.QueryRow(`SELECT value_json FROM app_settings WHERE key='crawl.price_interval_hours'`).Scan(&interval); err != nil {
		t.Fatal(err)
	}
	if interval != 1 || len(changes) != 1 {
		t.Fatalf("failed write changed runtime: interval=%d events=%v", interval, changes)
	}
}

func TestPriceRepairMisfireRespectsDefaultGraceWhilePriceRefreshCatchesUp(t *testing.T) {
	db, gate := runtimeFixture(t)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('crawl.auto_price','false') ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 6, 10, 0, 0, 0, beijing)
	r := New(db, gate, events.NewBus(), Options{Now: func() time.Time { return now }})
	var fired, missed []string
	var mu sync.Mutex
	scheduler := sched.NewScheduler(sched.WithOnEvent(func(e sched.Event) {
		mu.Lock()
		defer mu.Unlock()
		switch e.Kind {
		case sched.EventFire:
			fired = append(fired, e.JobID)
		case sched.EventMissed:
			missed = append(missed, e.JobID)
		}
	}))
	if err := r.RegisterSchedules(ctx, scheduler); err != nil {
		t.Fatal(err)
	}
	scheduler.StartSim(now)
	if err := scheduler.SetNext("price_refresh", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.SetNext("price_repair", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	scheduler.SimJump(now.Add(90 * time.Second))
	scheduler.RunSim(now.Add(90 * time.Second))
	scheduler.Stop()

	mu.Lock()
	defer mu.Unlock()
	var refreshCount, repairFire, repairMissed int
	for _, id := range fired {
		switch id {
		case "price_refresh":
			refreshCount++
		case "price_repair":
			repairFire++
		}
	}
	for _, id := range missed {
		if id == "price_repair" {
			repairMissed++
		}
	}
	if refreshCount != 1 || repairFire != 0 || repairMissed == 0 {
		t.Fatalf("expected price_refresh=1 price_repair=0 missed>0, got fired=%v missed=%v", fired, missed)
	}
}

func TestRuntimeSingleRegionFailureTimeoutCapAndDailyLoopDedup(t *testing.T) {
	ctx := context.Background()

	// 1. 单区抓取失败隔离 + 自动补抓恢复 + 每日重复周期无重复历史写入。
	db, gate := runtimeFixture(t)
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code IN ('cn','ru','kz','ua'))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(220,'验证游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO monitor_targets(target_type,target_id) VALUES('game',220);
		INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',220,'discovery',25,1)`); err != nil {
		t.Fatal(err)
	}
	uaBroken := true
	r := New(db, gate, nil, Options{Fetch: func(_ context.Context, ids []int64, cc, _ string, _ bool) (map[int64]storebrowse.Item, error) {
		if strings.EqualFold(cc, "ua") && uaBroken {
			return nil, errors.New("ua upstream failure")
		}
		out := map[int64]storebrowse.Item{}
		for _, id := range ids {
			out[id] = storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": "验证游戏",
				"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "验证游戏", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}}}
		}
		return out, nil
	}})
	cycleID, err := r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM price_cycles WHERE id=?`, cycleID).Scan(&status); err != nil || status != "partial" {
		t.Fatalf("expected partial cycle when ua failed, got %q err=%v", status, err)
	}
	var okRegions int
	var uaStatus string
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=220 AND price_status='ok'`).Scan(&okRegions); err != nil || okRegions != 3 {
		t.Fatalf("expected 3 ok regions while ua down, got %d err=%v", okRegions, err)
	}
	if err := db.QueryRow(`SELECT price_status FROM game_current_prices WHERE appid=220 AND region_code='UA'`).Scan(&uaStatus); err != nil || uaStatus != "missing" {
		t.Fatalf("expected UA marked missing, got %q err=%v", uaStatus, err)
	}
	uaBroken = false
	if err := r.RunRepair(ctx, 0); err != nil {
		t.Fatalf("RunRepair: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=220 AND price_status='ok'`).Scan(&okRegions); err != nil || okRegions != 4 {
		t.Fatalf("expected 4 ok regions after repair, got %d err=%v", okRegions, err)
	}
	var histBefore, histAfter int
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_price_history WHERE appid=220`).Scan(&histBefore); err != nil || histBefore != 4 {
		t.Fatalf("expected 4 history rows after full 4 regions, got %d err=%v", histBefore, err)
	}
	if _, err := r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}}); err != nil {
		t.Fatalf("repeat daily loop run: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_price_history WHERE appid=220`).Scan(&histAfter); err != nil || histAfter != histBefore {
		t.Fatalf("repeat loop duplicated history: before=%d after=%d err=%v", histBefore, histAfter, err)
	}

	// 2. 任务执行超时：记为 failed + errJobTimeout 并进入补抓欠账。
	tdb, tgate := runtimeFixture(t)
	priceFixture(t, tdb, tgate)
	tr := New(tdb, tgate, nil, Options{
		JobTimeout: 40 * time.Millisecond,
		Fetch: func(fctx context.Context, ids []int64, cc, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			select {
			case <-time.After(time.Second):
				return nil, nil
			case <-fctx.Done():
				return nil, fctx.Err()
			}
		},
	})
	tCycleID, err := tr.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var jobStatus, jobErr string
	if err := tdb.QueryRow(`SELECT status, COALESCE(error,'') FROM crawl_jobs WHERE cycle_id=?`, tCycleID).Scan(&jobStatus, &jobErr); err != nil || jobStatus != "failed" || !strings.Contains(jobErr, "超时") {
		t.Fatalf("timeout job status=%q error=%q err=%v", jobStatus, jobErr, err)
	}

	// 3. 5000 个不同游戏上限守卫：pool + discounts 总计不超 5000。
	cdb, cgate := runtimeFixture(t)
	if _, err := cdb.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(10,'Pool Game','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0);
		INSERT INTO monitor_targets(target_type,target_id) VALUES('game',10);
		INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',10,'discovery',25,1)`); err != nil {
		t.Fatal(err)
	}
	board5k := make([]int64, 5200)
	for i := range board5k {
		board5k[i] = int64(100000 + i)
	}
	cr := New(cdb, cgate, nil, Options{
		Board: func(context.Context, string) ([]int64, error) { return board5k, nil },
		Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": fmt.Sprintf("%c%c%c%c%c", 'A'+(id/456976)%26, 'a'+(id/17576)%26, 'a'+(id/676)%26, 'a'+(id/26)%26, 'a'+id%26), "is_free": true}
			}
			return out, nil
		},
	})
	capCycleID, err := cr.Run(ctx, "scheduled", []Spec{{Scope: "pool"}, {Scope: "discounts", Kind: "discounts"}})
	if err != nil {
		t.Fatal(err)
	}
	var unitsExpected int
	if err := cdb.QueryRow(`SELECT units_expected FROM price_cycles WHERE id=?`, capCycleID).Scan(&unitsExpected); err != nil || unitsExpected != 5000 {
		t.Fatalf("expected 5000 unique capped units in 1 region, got %d err=%v", unitsExpected, err)
	}
}

func offlineCheckFixture(t *testing.T) (*sql.DB, *store.WriteGate, *netcheck.Checker, *atomic.Bool, *atomic.Int32) {
	t.Helper()
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy','"proxy_first"')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(221,'第二款游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00');
		INSERT INTO monitor_targets(target_type,target_id) VALUES('game',221);
		INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',221,'favorite',100,1)`); err != nil {
		t.Fatal(err)
	}

	var online atomic.Bool
	var pingHits atomic.Int32
	pingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		pingHits.Add(1)
		if !online.Load() {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(pingSrv.Close)

	nc := &netcheck.Checker{
		PingURLs:     []string{pingSrv.URL},
		Threshold:    1,
		PingAttempts: 1,
		PingTimeout:  200 * time.Millisecond,
		PingRetryGap: time.Millisecond,
		PollInterval: 10 * time.Millisecond,
	}
	return db, gate, nc, &online, &pingHits
}

func TestRuntimeOfflinePauseAndRecoveryWithoutMissingPoisoning(t *testing.T) {
	db, gate, nc, online, pingHits := offlineCheckFixture(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !online.Load() {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		items := []storebrowse.Item{
			{"appid": 220, "success": 1, "visible": true, "type": 0, "name": "验证游戏", "purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "验证游戏", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}}},
			{"appid": 221, "success": 1, "visible": true, "type": 0, "name": "第二款游戏", "purchase_options": []any{map[string]any{"packageid": "40", "purchase_option_name": "第二款游戏", "final_price_in_cents": "599", "original_price_in_cents": "999", "discount_pct": "40"}}},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": items}})
	}))
	t.Cleanup(proxy.Close)

	r := New(db, gate, nil, Options{
		NetCheck: nc,
		ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ProxyURL: proxy.URL, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		},
		StoreBrowseURL: "http://store.invalid/IStoreBrowseService/GetItems/v1/",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type runRes struct {
		cycleID int64
		err     error
	}
	done := make(chan runRes, 1)
	go func() {
		id, err := r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
		done <- runRes{id, err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !(nc.IsOffline() && pingHits.Load() >= 2) {
		if time.Now().After(deadline) {
			t.Fatalf("未按预期进入断网暂停轮询：offline=%v pingHits=%d", nc.IsOffline(), pingHits.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 断网阻塞期间不得写入 missing 污染账本，既有成功价与未抓游戏都应保持原状。
	var status220, outcome220 string
	var count221 int
	if err := db.QueryRow(`SELECT price_status, attempt_outcome FROM game_current_prices WHERE appid=220 AND region_code='CN'`).Scan(&status220, &outcome220); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=221`).Scan(&count221); err != nil {
		t.Fatal(err)
	}
	if status220 != "ok" || outcome220 != "success" || count221 != 0 {
		t.Fatalf("断网暂停期间不应污染账本：220=(%s,%s) count221=%d", status220, outcome220, count221)
	}

	online.Store(true)
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	var cycleStatus string
	var p220, p221, missingCount int
	if err := db.QueryRow(`SELECT status FROM price_cycles WHERE id=?`, res.cycleID).Scan(&cycleStatus); err != nil || cycleStatus != "completed" {
		t.Fatalf("恢复后周期应完成，got %q err=%v", cycleStatus, err)
	}
	if err := db.QueryRow(`SELECT price FROM game_current_prices WHERE appid=220 AND region_code='CN'`).Scan(&p220); err != nil || p220 != 999 {
		t.Fatalf("220 应更新为 999，got %d err=%v", p220, err)
	}
	if err := db.QueryRow(`SELECT price FROM game_current_prices WHERE appid=221 AND region_code='CN'`).Scan(&p221); err != nil || p221 != 599 {
		t.Fatalf("221 应更新为 599，got %d err=%v", p221, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE price_status='missing'`).Scan(&missingCount); err != nil || missingCount != 0 {
		t.Fatalf("恢复后不应残留 missing，got %d err=%v", missingCount, err)
	}
}

func TestRuntimeCancelDuringOfflinePauseNeverMarksMissing(t *testing.T) {
	db, gate, nc, _, pingHits := offlineCheckFixture(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
	}))
	t.Cleanup(proxy.Close)

	r := New(db, gate, nil, Options{
		NetCheck: nc,
		ProxyLanes: func(context.Context) ([]proxypool.CrawlLane, error) {
			return []proxypool.CrawlLane{{ProxyURL: proxy.URL, ExitIP: "192.0.2.42", Node: "fixture"}}, nil
		},
		StoreBrowseURL: "http://store.invalid/IStoreBrowseService/GetItems/v1/",
	})

	type runRes struct {
		cycleID int64
		err     error
	}
	done := make(chan runRes, 1)
	go func() {
		id, err := r.Run(context.Background(), "scheduled", []Spec{{Scope: "pool"}})
		done <- runRes{id, err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !(nc.IsOffline() && pingHits.Load() >= 2) {
		if time.Now().After(deadline) {
			t.Fatalf("未按预期进入断网暂停：offline=%v pingHits=%d", nc.IsOffline(), pingHits.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}

	if !r.Stop(0) {
		t.Fatal("断网等待期间 Stop 应被受理")
	}

	var res runRes
	select {
	case res = <-done:
		if res.err != nil {
			t.Fatal(res.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("断网等待期间收到停止信号后未能及时退出")
	}

	var cycleStatus, status220, outcome220 string
	var price220, count221 int
	if err := db.QueryRow(`SELECT status FROM price_cycles WHERE id=?`, res.cycleID).Scan(&cycleStatus); err != nil || cycleStatus != "cancelled" {
		t.Fatalf("cycle status=%q err=%v", cycleStatus, err)
	}
	if err := db.QueryRow(`SELECT price, price_status, attempt_outcome FROM game_current_prices WHERE appid=220 AND region_code='CN'`).Scan(&price220, &status220, &outcome220); err != nil {
		t.Fatal(err)
	}
	if price220 != 1999 || status220 != "ok" || outcome220 != "success" {
		t.Fatalf("既有正常价格行不应被失败/缺失改写：price=%d status=%s outcome=%s", price220, status220, outcome220)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=221`).Scan(&count221); err != nil || count221 != 0 {
		t.Fatalf("未落库游戏不应被写入 missing 污染账本，count=%d err=%v", count221, err)
	}
}

func TestResolvePlanCoversAllCrawlPlans(t *testing.T) {
	cases := []struct {
		kind, scope  string
		wantP, wantL string
	}{
		{"missing", "", "missing", "欠账补抓"},
		{"", "missing", "missing", "欠账补抓"},
		{"", "pool", "pool", "监控队列"},
		{"scheduled", "pool", "pool", "监控队列"},
		{"manual", "pool", "pool", "监控队列"},
		{"discounts", "discounts", "discounts", "折扣队列"},
		{"", "catalog", "catalog", "全部游戏目录"},
		{"", "specials", "specials", "特惠榜回补"},
		{"specials_backfill", "specials", "specials_backfill", "特惠榜回补"},
		{"repair", "", "repair", "失败修复"},
		{"repair", "pool", "repair", "失败修复"},
		{"manual", "wishlist", "wishlist", "愿望单抓取"},
		{"scheduled", "wishlist_only", "wishlist_only", "愿望单抓取"},
		{"", "wishlist", "wishlist", "愿望单抓取"},
		{"manual", "owned", "owned", "已购游戏抓取"},
		{"", "owned", "owned", "已购游戏抓取"},
		{"manual", "appids", "manual", "手动指定抓取"},
		{"scheduled", "appids", "scheduled", "定时队列"},
		{"backfill", "appids", "backfill", "孤儿回补"},
		{"import", "appids", "import", "批量导入首爬"},
		{"fav_import", "appids", "fav_import", "收藏导入首爬"},
		{"pool_add", "appids", "pool_add", "加入监控首爬"},
		{"family_wishlist", "appids", "family_wishlist", "家庭愿望单同步"},
		{"wishlist_sync", "appids", "wishlist_sync", "账号愿望单同步"},
		{"wishlist_sync_owned", "appids", "wishlist_sync_owned", "账号已购同步"},
		{"removed_retry", "appids", "removed_retry", "下架复查"},
		{"comingsoon_retry", "appids", "comingsoon_retry", "即将推出重探"},
		{"free_promo_retry", "appids", "free_promo_retry", "免费促销重试"},
		{"catalog_restore", "appids", "catalog_restore", "恢复监控首爬"},
		{"discovery_admit", "appids", "discovery_admit", "自动发现首爬"},
		{"top100_backfill", "appids", "top100_backfill", "热销榜回补"},
		{"popularnew_backfill", "appids", "popularnew_backfill", "热门新品回补"},
		{"comingsoon_backfill", "appids", "comingsoon_backfill", "即将推出回补"},
		{"hb_backfill", "appids", "hb_backfill", "Humble Choice 首爬"},
		{"bundle_apps", "appids", "bundle_apps", "捆绑包内游戏首爬"},
		{"custom_plan", "appids", "custom_plan", "custom_plan"},
		{"manual", "custom_scope", "custom_scope", "custom_scope"},
		{"", "", "", ""},
	}
	for _, tc := range cases {
		gotP, gotL := resolvePlan(tc.kind, tc.scope)
		if gotP != tc.wantP || gotL != tc.wantL {
			t.Errorf("resolvePlan(%q, %q) = (%q, %q), want (%q, %q)", tc.kind, tc.scope, gotP, gotL, tc.wantP, tc.wantL)
		}
	}
}

func eventDataMap(ev events.Event) map[string]any {
	out := make(map[string]any, len(ev.Data))
	for _, kv := range ev.Data {
		out[kv.Key] = kv.Val
	}
	return out
}

func TestRuntimePlanVisibilityInCycleAndStandaloneJobs(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(221,'目录游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	sub := bus.Subscribe()
	defer bus.Unsubscribe(sub)

	var logMu sync.Mutex
	logs := []string{}
	poolEntered := make(chan struct{})
	poolRelease := make(chan struct{})
	var poolOnce sync.Once
	hbEntered := make(chan struct{})
	hbRelease := make(chan struct{})
	var hbOnce sync.Once

	r := New(db, gate, bus, Options{
		Board: func(context.Context, string) ([]int64, error) { return []int64{222}, nil },
		Log: func(format string, args ...any) {
			logMu.Lock()
			defer logMu.Unlock()
			logs = append(logs, fmt.Sprintf(format, args...))
		},
		Fetch: func(_ context.Context, ids []int64, cc, _ string, metadata bool) (map[int64]storebrowse.Item, error) {
			if !metadata && len(ids) == 1 && ids[0] == 220 {
				poolOnce.Do(func() {
					close(poolEntered)
					<-poolRelease
				})
			}
			if !metadata && len(ids) == 1 && ids[0] == 222 {
				return nil, errors.New("discounts upstream failed")
			}
			if !metadata && len(ids) == 1 && ids[0] == 223 {
				hbOnce.Do(func() {
					close(hbEntered)
					<-hbRelease
				})
			}
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{
					"appid": id, "success": 1, "visible": true, "type": 0, "name": fmt.Sprintf("Game %d", id),
					"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
				}
			}
			return out, nil
		},
	})

	mux := http.NewServeMux()
	r.Register(mux, context.Background())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	getActive := func() map[string]any {
		res, err := http.Get(srv.URL + "/api/v1/crawl/active")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body
	}

	idle := getActive()
	for _, k := range []string{"activeJobId", "activeCycleId", "activeJobKind", "activeJobPlan"} {
		if v, ok := idle[k]; !ok || v != nil {
			t.Fatalf("idle /crawl/active %s=%v (present=%t), want nil", k, v, ok)
		}
	}

	cycleDone := make(chan int64, 1)
	go func() {
		cid, err := r.Run(context.Background(), "scheduled", []Spec{
			{Kind: "missing"},
			{Scope: "pool"},
			{Scope: "discounts", Kind: "discounts"},
			{Scope: "catalog"},
		})
		if err != nil {
			t.Errorf("Run cycle error: %v", err)
		}
		cycleDone <- cid
	}()

	<-poolEntered
	activeCycle := getActive()
	if activeCycle["activeJobId"] == nil || activeCycle["activeCycleId"] == nil ||
		activeCycle["activeJobKind"] != "scheduled" || activeCycle["activeJobPlan"] != "pool" ||
		activeCycle["busy"] != true {
		t.Fatalf("in-flight cycle /crawl/active = %#v", activeCycle)
	}
	close(poolRelease)
	cid := <-cycleDone

	afterCycle := getActive()
	for _, k := range []string{"activeJobId", "activeCycleId", "activeJobKind", "activeJobPlan"} {
		if v, ok := afterCycle[k]; !ok || v != nil {
			t.Fatalf("after cycle /crawl/active %s=%v (present=%t), want nil", k, v, ok)
		}
	}

	hbDone := make(chan int64, 1)
	go func() {
		jid, err := r.RunHumbleBackfill(context.Background(), []int64{223})
		if err != nil {
			t.Errorf("RunHumbleBackfill error: %v", err)
		}
		hbDone <- jid
	}()

	<-hbEntered
	activeHB := getActive()
	if activeHB["activeJobId"] == nil || activeHB["activeCycleId"] != nil ||
		activeHB["activeJobKind"] != "hb_backfill" || activeHB["activeJobPlan"] != "hb_backfill" ||
		activeHB["busy"] != true {
		t.Fatalf("in-flight hb /crawl/active = %#v", activeHB)
	}
	close(hbRelease)
	hbJobID := <-hbDone

	if _, err := r.StartJob(context.Background(), "pool", nil, nil, "manual", nil); err != nil {
		t.Fatalf("StartJob(pool): %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("StartJob(pool) did not finish")
		}
		time.Sleep(time.Millisecond)
	}

	type jobRow struct {
		id      int64
		cycleID sql.NullInt64
		kind    string
		plan    string
	}
	rows, err := db.Query(`SELECT id, cycle_id, kind, COALESCE(json_extract(stats_json,'$.plan'),'') FROM crawl_jobs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	gotJobs := []jobRow{}
	for rows.Next() {
		var j jobRow
		if err := rows.Scan(&j.id, &j.cycleID, &j.kind, &j.plan); err != nil {
			t.Fatal(err)
		}
		gotJobs = append(gotJobs, j)
	}
	if len(gotJobs) != 5 {
		t.Fatalf("gotJobs=%+v want 5", gotJobs)
	}
	wantJobs := []struct {
		hasCycle   bool
		kind, plan string
	}{
		{true, "scheduled", "pool"},
		{true, "discounts", "discounts"},
		{true, "scheduled", "catalog"},
		{false, "hb_backfill", "hb_backfill"},
		{false, "manual", "pool"},
	}
	for i, w := range wantJobs {
		if gotJobs[i].cycleID.Valid != w.hasCycle || gotJobs[i].kind != w.kind || gotJobs[i].plan != w.plan {
			t.Fatalf("job[%d] = %+v, want cycle=%t kind=%s plan=%s", i, gotJobs[i], w.hasCycle, w.kind, w.plan)
		}
	}
	if gotJobs[3].id != hbJobID || !gotJobs[0].cycleID.Valid || gotJobs[0].cycleID.Int64 != cid {
		t.Fatalf("ids mismatch hb=%d cid=%d jobs=%+v", hbJobID, cid, gotJobs)
	}

	drainCtx, cancelDrain := context.WithTimeout(context.Background(), time.Second)
	defer cancelDrain()
	startedPlans := []string{}
	progressPlans := map[string]bool{}
	statusPlans := []string{}
	idleCount := 0
	for idleCount < 3 {
		ev, err := sub.Get(drainCtx)
		if err != nil {
			t.Fatalf("SSE drain error: %v (started=%v status=%v)", err, startedPlans, statusPlans)
		}
		m := eventDataMap(ev)
		switch ev.Type {
		case "job.started":
			for _, k := range []string{"job_id", "cycle_id", "kind", "plan", "trigger", "scope", "count", "regions"} {
				if _, ok := m[k]; !ok {
					t.Fatalf("job.started missing %q: %+v", k, m)
				}
			}
			startedPlans = append(startedPlans, fmt.Sprint(m["plan"]))
		case "crawl.progress":
			for _, k := range []string{"job_id", "cycle_id", "plan", "done", "ok", "fail", "total", "qsize", "speed"} {
				if _, ok := m[k]; !ok {
					t.Fatalf("crawl.progress missing %q: %+v", k, m)
				}
			}
			progressPlans[fmt.Sprint(m["plan"])] = true
		case "job.status":
			for _, k := range []string{"job_id", "cycle_id", "kind", "plan", "status", "processed", "total", "error"} {
				if _, ok := m[k]; !ok {
					t.Fatalf("job.status missing %q: %+v", k, m)
				}
			}
			statusPlans = append(statusPlans, fmt.Sprint(m["plan"]))
		case "crawl.idle":
			idleCount++
		}
	}
	for {
		progCtx, cancelProg := context.WithTimeout(context.Background(), 20*time.Millisecond)
		ev, err := sub.Get(progCtx)
		cancelProg()
		if err != nil {
			break
		}
		if ev.Type == "crawl.progress" {
			m := eventDataMap(ev)
			for _, k := range []string{"job_id", "cycle_id", "plan", "done", "ok", "fail", "total", "qsize", "speed"} {
				if _, ok := m[k]; !ok {
					t.Fatalf("crawl.progress missing %q: %+v", k, m)
				}
			}
			progressPlans[fmt.Sprint(m["plan"])] = true
		}
	}
	wantPlanOrder := []string{"pool", "discounts", "catalog", "hb_backfill", "pool"}
	if fmt.Sprint(startedPlans) != fmt.Sprint(wantPlanOrder) {
		t.Fatalf("job.started plans=%v want=%v", startedPlans, wantPlanOrder)
	}
	if fmt.Sprint(statusPlans) != fmt.Sprint(wantPlanOrder) {
		t.Fatalf("job.status plans=%v want=%v", statusPlans, wantPlanOrder)
	}
	for _, p := range wantPlanOrder {
		if !progressPlans[p] {
			t.Errorf("crawl.progress missing plan %q (got=%v)", p, progressPlans)
		}
	}

	logMu.Lock()
	joinedLogs := strings.Join(logs, "\n")
	logMu.Unlock()
	for _, expected := range []string{
		"价格更新周期 1 已开始 │ 模式=scheduled，阶段=[欠账补抓(missing),监控队列(pool),折扣队列(discounts),全部游戏目录(catalog)]",
		"价格更新周期 1 跳过空阶段 │ 阶段=欠账补抓(missing)",
		"价格更新周期 1 进入阶段 │ 阶段=监控队列(pool)，待抓=1 批",
		"价格任务 1 已开始，归属周期 1 │ 计划=监控队列(pool)，触发=scheduled，范围=1 款/1 区，共 1 批",
		"价格任务 1 已结束：done，已处理 1/1 批 │ 计划=监控队列(pool)",
		"价格任务 2 [折扣队列] 的 cn:0 批次未完成：discounts upstream failed",
		"价格更新周期 1 的 折扣队列（discounts）阶段未完成",
		"价格更新周期 1 已结束：partial │ 阶段=欠账补抓(missing)=empty,监控队列(pool)=done,折扣队列(discounts)=deferred,全部游戏目录(catalog)=done",
		"价格任务 4 已开始，归属周期 0 │ 计划=Humble Choice 首爬(hb_backfill)，触发=automatic",
		"价格任务 5 已开始，归属周期 0 │ 计划=监控队列(pool)，触发=manual",
	} {
		if !strings.Contains(joinedLogs, expected) {
			t.Errorf("missing expected log %q in:\n%s", expected, joinedLogs)
		}
	}
}

func TestDirectModeSkipsMetadataPrefetchForKnownCompleteGames(t *testing.T) {
	db, gate := runtimeFixture(t)
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code='cn')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,name_en,type,header_image,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at) VALUES
		(220,'半条命 2','Half-Life 2','GAME','https://cdn.example/220.jpg',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00'),
		(440,'AppID_440',NULL,'GAME',NULL,0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00',NULL)`); err != nil {
		t.Fatal(err)
	}
	planExec(t, db, `UPDATE games SET developers='["Dev"]',publishers='["Pub"]',positive_rate=9000,review_count=100 WHERE appid=220`)
	var extrasCalls [][]int64
	var mu sync.Mutex
	r := New(db, gate, nil, Options{Fetch: func(_ context.Context, ids []int64, _, _ string, extras bool) (map[int64]storebrowse.Item, error) {
		if extras {
			mu.Lock()
			extrasCalls = append(extrasCalls, append([]int64{}, ids...))
			mu.Unlock()
		}
		out := map[int64]storebrowse.Item{}
		for _, id := range ids {
			out[id] = storebrowse.Item{
				"appid": id, "success": 1, "visible": true, "type": 0, "name": fmt.Sprintf("Game %d", id),
				"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
			}
		}
		return out, nil
	}})
	if _, err := r.StartJob(context.Background(), "appids", []int64{220, 440}, []string{"cn"}, "manual", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("crawl job timed out")
		}
		time.Sleep(time.Millisecond)
	}
	if len(extrasCalls) == 0 {
		t.Fatal("expected metadata prefetch for placeholder 440")
	}
	for _, batch := range extrasCalls {
		for _, id := range batch {
			if id == 220 {
				t.Fatalf("known complete game 220 should skip direct_only metadata prefetch, got %v", extrasCalls)
			}
		}
	}
}

func TestPriceRepairTickRunsRepairAndKicksSchedule(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`UPDATE game_current_prices SET price_status='missing',updated_at='2026-11-06 10:00:00.000000' WHERE appid=220 AND region_code='CN'`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, beijing)
	fetched := 0
	r := New(db, gate, nil, Options{
		Now:            func() time.Time { return now },
		RepairStartup:  time.Second,
		RepairInterval: 5 * time.Minute,
		RepairCooldown: 4 * time.Minute,
		Fetch: func(_ context.Context, ids []int64, cc, _ string, extras bool) (map[int64]storebrowse.Item, error) {
			if !extras {
				fetched += len(ids)
			}
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{
					"appid": id, "success": 1, "visible": true, "type": 0, "name": "验证游戏",
					"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
				}
			}
			return out, nil
		},
	})
	var kicked []string
	var mu sync.Mutex
	scheduler := sched.NewScheduler(sched.WithOnEvent(func(e sched.Event) {
		if e.Kind == sched.EventSetNext {
			mu.Lock()
			kicked = append(kicked, e.JobID)
			mu.Unlock()
		}
	}))
	if err := r.RegisterSchedules(context.Background(), scheduler); err != nil {
		t.Fatal(err)
	}
	scheduler.StartSim(now)
	scheduler.SimJump(now.Add(2 * time.Second))
	scheduler.RunSim(now.Add(2 * time.Second))
	scheduler.Stop()
	if fetched != 1 {
		t.Fatalf("expected repair tick to fetch 1 missing unit, got %d", fetched)
	}
	var st string
	if err := db.QueryRow(`SELECT price_status FROM game_current_prices WHERE appid=220 AND region_code='CN'`).Scan(&st); err != nil || st != "ok" {
		t.Fatalf("expected repaired status=ok, got %q err=%v", st, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(strings.Join(kicked, ","), "price_repair") {
		t.Fatalf("expected price_repair kick event, got %v", kicked)
	}
}

func TestRuntimeMissingAndNoPriceProgression(t *testing.T) {
	ctx := context.Background()
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(221,'传输失败游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	// Stray missing row for non-existent AppID 99999 should be cleared, not kept/inserted.
	if _, err := db.Exec(`INSERT INTO game_current_prices(appid,region_code,price_status,fail_count,discount_percent,updated_at)
		VALUES(99999,'CN','missing',1,0,'2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 23, 12, 0, 0, 0, beijing)
	r := New(db, gate, nil, Options{
		Now: func() time.Time { return now },
		Fetch: func(_ context.Context, ids []int64, _ string, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			for _, id := range ids {
				if id == 221 {
					return nil, errors.New("upstream transport failure")
				}
			}
			// 220 and 99999 omitted cleanly (fetchErr == nil && !has)
			return map[int64]storebrowse.Item{}, nil
		},
	})

	// 1. !known (99999) clears stray missing row and does not insert a new missing row.
	if _, err := r.Run(ctx, "manual", []Spec{{Scope: "appids", AppIDs: []int64{99999}}}); err != nil {
		t.Fatal(err)
	}
	var cnt99999 int
	if err := db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=99999`).Scan(&cnt99999); err != nil || cnt99999 != 0 {
		t.Fatalf("expected non-existent appid 99999 missing row cleared, got count=%d err=%v", cnt99999, err)
	}

	// 2. fetchErr == nil && !has (220) increments fail_count up to 5 -> blocked.
	for i := 1; i <= 5; i++ {
		now = now.Add(5 * time.Minute)
		if _, err := r.Run(ctx, "manual", []Spec{{Scope: "appids", AppIDs: []int64{220}}}); err != nil {
			t.Fatal(err)
		}
		var st string
		var fc int
		if err := db.QueryRow(`SELECT price_status, fail_count FROM game_current_prices WHERE appid=220 AND region_code='CN'`).Scan(&st, &fc); err != nil {
			t.Fatal(err)
		}
		wantSt := "missing"
		if i >= 5 {
			wantSt = "blocked"
		}
		if fc != i || st != wantSt {
			t.Fatalf("round %d for 220 got (%s, %d), want (%s, %d)", i, st, fc, wantSt, i)
		}
	}
	pending, err := r.planner.Missing(ctx, 4*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("blocked appid 220 should not be picked by immediate Missing repair, got %#v", pending)
	}

	// 3. fetchErr != nil (221) keeps fail_count=1 and price_status='missing' across 6 retries.
	for i := 1; i <= 6; i++ {
		now = now.Add(5 * time.Minute)
		if _, err := r.Run(ctx, "manual", []Spec{{Scope: "appids", AppIDs: []int64{221}}}); err != nil {
			t.Fatal(err)
		}
	}
	var st221 string
	var fc221 int
	if err := db.QueryRow(`SELECT price_status, fail_count FROM game_current_prices WHERE appid=221 AND region_code='CN'`).Scan(&st221, &fc221); err != nil {
		t.Fatal(err)
	}
	if st221 != "missing" || fc221 != 1 {
		t.Fatalf("transport error appid 221 got (%s, %d), want (missing, 1)", st221, fc221)
	}

	// 4. Bundle-only game (222) returned cleanly by StoreBrowse with only bundleid increments fail_count -> blocked after 5 tries.
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(222,'仅捆绑包游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	br := New(db, gate, nil, Options{
		Now: func() time.Time { return now },
		Fetch: func(_ context.Context, ids []int64, _ string, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				if id == 222 {
					out[id] = storebrowse.Item{
						"appid": 222, "success": 1, "visible": true, "type": 0, "name": "仅捆绑包游戏",
						"purchase_options": []any{map[string]any{"bundleid": "777", "purchase_option_name": "Test Bundle", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
					}
				}
			}
			return out, nil
		},
	})
	for i := 1; i <= 5; i++ {
		now = now.Add(5 * time.Minute)
		if _, err := br.Run(ctx, "manual", []Spec{{Scope: "appids", AppIDs: []int64{222}}}); err != nil {
			t.Fatal(err)
		}
		var st string
		var fc int
		if err := db.QueryRow(`SELECT price_status, fail_count FROM game_current_prices WHERE appid=222 AND region_code='CN'`).Scan(&st, &fc); err != nil {
			t.Fatal(err)
		}
		wantSt := "missing"
		if i >= 5 {
			wantSt = "blocked"
		}
		if fc != i || st != wantSt {
			t.Fatalf("bundle-only round %d for 222 got (%s, %d), want (%s, %d)", i, st, fc, wantSt, i)
		}
	}
}

func TestRuntimeCycleWithFreshMissingCompletesWithoutPartial(t *testing.T) {
	ctx := context.Background()
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
		VALUES(221,'新鲜缺失游戏','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-11-22 00:00:00','2026-11-22 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, beijing)
	freshUpdated := timestamp(now.Add(-time.Minute))
	if _, err := db.Exec(`INSERT INTO game_current_prices(appid,region_code,price_status,fail_count,discount_percent,updated_at)
		VALUES(221,'CN','missing',1,0,?)`, freshUpdated); err != nil {
		t.Fatal(err)
	}
	r := New(db, gate, nil, Options{
		Now: func() time.Time { return now },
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
	})
	cycleID, err := r.Run(ctx, "scheduled", []Spec{{Kind: "missing"}, {Scope: "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	var status string
	var repairingAt sql.NullString
	if err := db.QueryRow(`SELECT status, CAST(repairing_at AS TEXT) FROM price_cycles WHERE id=?`, cycleID).Scan(&status, &repairingAt); err != nil {
		t.Fatal(err)
	}
	if status != "completed" || repairingAt.Valid {
		t.Fatalf("expected completed cycle without repairing_at, got status=%q repairingAt=%v", status, repairingAt)
	}
}

func TestRuntimeJobStartedTotalAndActiveSnapshotProgress(t *testing.T) {
	db, gate := runtimeFixture(t)
	priceFixture(t, db, gate)
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code IN ('cn','us'))`); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	sub := bus.Subscribe()
	defer bus.Unsubscribe(sub)

	firstDone := make(chan struct{})
	releaseSecond := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(releaseSecond) })

	r := New(db, gate, bus, Options{
		Fetch: func(ctx context.Context, ids []int64, cc, _ string, extras bool) (map[int64]storebrowse.Item, error) {
			if !extras && cc == "us" {
				<-firstDone
				select {
				case <-releaseSecond:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				out[id] = storebrowse.Item{
					"appid": id, "success": 1, "visible": true, "type": 0, "name": "验证游戏",
					"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": "Standard", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}},
				}
			}
			return out, nil
		},
	})

	mux := http.NewServeMux()
	r.Register(mux, context.Background())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	res, err := http.Post(srv.URL+"/api/v1/crawl/run", "application/json", strings.NewReader(`{"scope":"appids","appids":[220],"regions":["cn","us"]}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("StartJob status=%d", res.StatusCode)
	}

	evCtx, cancelEv := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelEv()
	var startedData map[string]any
	for {
		ev, err := sub.Get(evCtx)
		if err != nil {
			t.Fatalf("waiting for SSE events: %v", err)
		}
		if ev.Type == "job.started" {
			startedData = eventDataMap(ev)
		}
		if ev.Type == "crawl.progress" {
			m := eventDataMap(ev)
			if fmt.Sprint(m["done"]) == "1" {
				close(firstDone)
				break
			}
		}
	}
	if startedData == nil || fmt.Sprint(startedData["total"]) != "2" || fmt.Sprint(startedData["count"]) != "1" {
		t.Fatalf("job.started expected total=2 count=1, got %+v", startedData)
	}

	activeRes, err := http.Get(srv.URL + "/api/v1/crawl/active")
	if err != nil {
		t.Fatal(err)
	}
	var active map[string]any
	if err := json.NewDecoder(activeRes.Body).Decode(&active); err != nil {
		activeRes.Body.Close()
		t.Fatal(err)
	}
	activeRes.Body.Close()
	if active["busy"] != true || active["total"] != float64(2) || active["done"] != float64(1) ||
		active["ok"] != float64(1) || active["fail"] != float64(0) || active["count"] != float64(1) {
		t.Fatalf("in-flight /crawl/active progress mismatch: %+v", active)
	}
	for _, k := range []string{"qsize", "speed"} {
		if _, ok := active[k]; !ok {
			t.Fatalf("/crawl/active missing %q: %+v", k, active)
		}
	}

	once.Do(func() { close(releaseSecond) })
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job did not finish")
		}
		time.Sleep(time.Millisecond)
	}

	idleRes, err := http.Get(srv.URL + "/api/v1/crawl/active")
	if err != nil {
		t.Fatal(err)
	}
	var idle map[string]any
	if err := json.NewDecoder(idleRes.Body).Decode(&idle); err != nil {
		idleRes.Body.Close()
		t.Fatal(err)
	}
	idleRes.Body.Close()
	for _, k := range []string{"total", "done", "ok", "fail", "qsize", "speed", "count"} {
		if idle[k] != float64(0) {
			t.Fatalf("idle /crawl/active %s=%v want 0", k, idle[k])
		}
	}
}
