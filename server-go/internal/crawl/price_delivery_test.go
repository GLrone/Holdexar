package crawl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/notifications"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/storebrowse"
	"holdexar/server-go/internal/wishlist"
)

func priceAPI(t *testing.T, r *Runtime) func(string, any) {
	t.Helper()
	mux := http.NewServeMux()
	r.Register(mux, t.Context())
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return func(path string, out any) {
		t.Helper()
		response, err := server.Client().Get(server.URL + "/api/v1/crawl/" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if err = json.NewDecoder(response.Body).Decode(out); err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d error=%v", path, response.StatusCode, err)
		}
	}
}

func discountedItem(id int64) storebrowse.Item {
	item := overridesItem(id, "验证游戏")
	item["purchase_options"].([]any)[0].(map[string]any)["final_price_in_cents"] = "999"
	return item
}

func TestPriceDeliveryAcrossRefreshPaths(t *testing.T) {
	for _, path := range []string{"cycle", "manual", "repair", "missing", "restart"} {
		t.Run(path, func(t *testing.T) {
			ctx := t.Context()
			db, gate := runtimeFixture(t)
			defer gate.Close()
			priceFixture(t, db, gate)
			planExec(t, db, `INSERT INTO app_settings(key,value_json) VALUES
 ('notifications.prefs','{"enabled":true,"categories":{"low":false},"types":{"PRICE_DROP":{"frequency":"immediate"}}}'),
 ('smtp.host','"capture"'),('smtp.user','"sender@example.test"'),('smtp.password','"capture-only"'),('smtp.to_addr','"capture@example.test"')`)
			pool := wishlist.NewPool(db, gate, monitoring.New(db, gate))
			var sends atomic.Int32
			send := func(_ context.Context, cfg notifications.SMTPConfig, subject, body string) (bool, string) {
				if cfg.Host != "capture" || cfg.ToAddr != "capture@example.test" || !strings.Contains(subject, "1 条变化") || !strings.Contains(body, "价格下降") || !strings.Contains(body, "验证游戏") || !strings.Contains(body, "19.99") || !strings.Contains(body, "9.99") {
					t.Errorf("unexpected delivery host=%q to=%q subject=%q", cfg.Host, cfg.ToAddr, subject)
				}
				sends.Add(1)
				return true, ""
			}
			deliveryOptions := notifications.DeliveryOptions{DataDir: t.TempDir(), Watched: pool.NotificationAppIDs, Send: send}
			service := notifications.NewDelivery(db, gate, deliveryOptions)
			dispatched := make(chan error, 1)
			opts := Options{
				Fetch: func(_ context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
					if len(ids) != 1 || ids[0] != 220 || cc != "cn" {
						t.Errorf("unexpected scope %v/%s", ids, cc)
					}
					return map[int64]storebrowse.Item{220: discountedItem(220)}, nil
				},
				AfterCycle: func(ctx context.Context, id int64) error { _, err := service.Dispatch(ctx, &id); return err },
				AfterRepair: func(ctx context.Context) error {
					_, err := service.Dispatch(ctx, nil)
					if path == "manual" {
						dispatched <- err
					}
					return err
				},
			}
			r := New(db, gate, nil, opts)
			var eventCycle int64
			var err error
			switch path {
			case "manual":
				started, e := r.StartJob(ctx, "appids", []int64{220}, nil, "manual", nil)
				if e != nil {
					t.Fatal(e)
				}
				eventCycle = -started["id"].(int64)
				select {
				case err = <-dispatched:
				case <-time.After(5 * time.Second):
					t.Fatal("manual refresh did not finish")
				}
			case "repair", "missing":
				planExec(t, db, `UPDATE game_current_prices SET attempt_outcome='failed' WHERE appid=220`)
				if path == "repair" {
					if err = r.RunRepair(ctx, 0); err == nil {
						err = db.QueryRow("SELECT -id FROM crawl_jobs WHERE kind='repair'").Scan(&eventCycle)
					}
				} else {
					eventCycle, err = r.Run(ctx, "scheduled", []Spec{{Kind: "missing"}})
				}
			case "cycle":
				eventCycle, err = r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
			case "restart":
				beforeRestart := priceAPI(t, r)
				planExec(t, db, `CREATE TRIGGER reject_event BEFORE INSERT ON price_events BEGIN SELECT RAISE(ABORT,'price evidence unavailable'); END`)
				for i := range 2 {
					id, runErr := r.Run(ctx, "scheduled", []Spec{{Scope: "pool"}})
					var price, recorded int
					if e := db.QueryRow(`SELECT price,(SELECT COUNT(*) FROM price_events) FROM game_current_prices WHERE appid=220 AND region_code='CN'`).Scan(&price, &recorded); e != nil || price != 999 || recorded != 0 || id == 0 {
						t.Fatalf("pass %d: cycle=%d price=%d events=%d readErr=%v runErr=%v", i, id, price, recorded, e, runErr)
					}
					if i == 0 {
						eventCycle = id
					}
					var freshness map[string]any
					beforeRestart("freshness/latest", &freshness)
					if freshness["eventRecoveryPending"] != true || sends.Load() != 0 {
						t.Errorf("pass %d cycle=%d err=%v freshness=%v sends=%d", i, id, runErr, freshness, sends.Load())
					}
				}
				if err = r.Close(ctx); err != nil {
					t.Fatal(err)
				}
				if err = service.Close(ctx); err != nil {
					t.Fatal(err)
				}
				planExec(t, db, `DROP TRIGGER reject_event; INSERT INTO app_settings(key,value_json) VALUES('crawl.auto_price','false')`)
				service = notifications.NewDelivery(db, gate, deliveryOptions)
				r = New(db, gate, nil, opts)
				if err = r.Recover(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err = service.Recover(ctx); err != nil {
					t.Fatal(err)
				}
				scheduler := sched.NewScheduler()
				if err = r.RegisterSchedules(ctx, scheduler); err != nil {
					t.Fatal(err)
				}
				now := time.Now()
				scheduler.StartSim(now)
				scheduler.RunSim(now.Add(11 * time.Second))
				scheduler.Stop()
			}
			if err != nil || eventCycle == 0 {
				t.Fatalf("cycle=%d err=%v", eventCycle, err)
			}
			if sends.Load() != 1 {
				t.Errorf("automatic sends=%d", sends.Load())
			}
			for _, id := range []*int64{nil, &eventCycle, nil} {
				result, e := service.Dispatch(ctx, id)
				if e != nil || result.Created != 0 || result.Sent != 0 || sends.Load() != 1 {
					t.Errorf("unexpected replay result=%+v sends=%d err=%v", result, sends.Load(), e)
				}
			}
			var events []map[string]any
			get := priceAPI(t, r)
			var freshness map[string]any
			get("freshness/latest", &freshness)
			if freshness["eventRecoveryPending"] != false {
				t.Errorf("unrecovered=%v", freshness)
			}
			get(fmt.Sprintf("price-events?cycle_id=%d&appid=220&event_type=PRICE_DROP", eventCycle), &events)
			if len(events) != 1 || events[0]["region"] != "CN" {
				t.Errorf("events=%v", events)
			}
			var drops, candidates, delivered int
			err = db.QueryRow(`SELECT
 (SELECT COUNT(*) FROM price_events WHERE event_type='PRICE_DROP'),
 (SELECT COUNT(*) FROM notification_candidates),
 (SELECT COUNT(*) FROM notification_candidates n JOIN price_events e ON n.event_id=e.id AND n.cycle_id=e.cycle_id
 WHERE n.source_kind='price_event' AND n.event_type='PRICE_DROP' AND n.status='delivered' AND n.cycle_id=? AND n.region_code='CN'
 AND json_extract(e.previous_json,'$.price')=1999 AND json_extract(e.current_json,'$.price')=999)`, eventCycle).Scan(&drops, &candidates, &delivered)
			if err != nil || drops != 1 || candidates != 1 || delivered != 1 {
				t.Fatalf("drops=%d candidates=%d delivered=%d err=%v", drops, candidates, delivered, err)
			}
		})
	}
}
