package crawl

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/storebrowse"
)

func TestMissingCycleExactRegions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stage      Spec
		want       int
		disabledJP bool
	}{
		{"repeated missing", Spec{Kind: "missing"}, 1, false},
		{"monitor overlap", Spec{Scope: "pool"}, 17, false},
		{"distinct monitored game", Spec{Scope: "appids", AppIDs: []int64{221, 221}}, 18, false},
		{"late specials overlap", Spec{Scope: "specials", ResolvedAppIDs: []int64{220}}, 17, false},
		{"prior region outside monitored regions", Spec{Scope: "pool"}, 18, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, gate := runtimeFixture(t)
			defer gate.Close()
			priceFixture(t, db, gate)
			planExec(t, db, `UPDATE crawl_regions SET enabled=(code IN (SELECT code FROM crawl_regions ORDER BY code='jp' DESC,code LIMIT 17));
UPDATE game_current_prices SET region_code='JP',currency='JPY',price_status='missing';
UPDATE game_price_history SET region_code='JP',currency='JPY'`)
			if tc.disabledJP {
				planExec(t, db, `UPDATE crawl_regions SET enabled=(code IN (SELECT code FROM crawl_regions WHERE code!='jp' ORDER BY code LIMIT 17))`)
			}
			var requests, jp atomic.Int32
			r := New(db, gate, nil, Options{Fetch: func(_ context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
				items := map[int64]storebrowse.Item{}
				for _, id := range ids {
					if !extras {
						requests.Add(1)
						if id == 220 && cc == "jp" {
							jp.Add(1)
						}
					}
					items[id] = discountedItem(id)
				}
				return items, nil
			}})
			get := priceAPI(t, r)
			var live map[string]any
			r.opts.AfterJob = func(context.Context, []int64) error {
				get("cycles/1/coverage", &live)
				if live["ok"] != float64(requests.Load()) {
					t.Errorf("before finalization requests=%d coverage=%+v", requests.Load(), live)
				}
				return nil
			}
			id, err := r.Run(t.Context(), "scheduled", []Spec{{Kind: "missing"}, tc.stage})
			if err != nil {
				t.Fatal(err)
			}
			stats := readDataStats(t, db, id)
			if live["expectedUnits"] != float64(tc.want) || live["unobserved"] != 0.0 {
				t.Errorf("last stage coverage=%+v", live)
			}
			var cycles, drops []map[string]any
			get("cycles?limit=1", &cycles)
			get(fmt.Sprintf("price-events?cycle_id=%d&appid=220&event_type=PRICE_DROP", id), &drops)
			if int(requests.Load()) != tc.want || jp.Load() != 1 || stats.expected != tc.want || stats.ok != tc.want || stats.unobserved != 0 || stats.done != stats.total {
				t.Errorf("requests=%d jp=%d stats=%+v", requests.Load(), jp.Load(), stats)
			}
			if len(cycles) != 1 || cycles[0]["expectedUnits"] != float64(tc.want) || cycles[0]["batchesExpected"] != cycles[0]["batchesDone"] || len(drops) != 1 || drops[0]["region"] != "JP" {
				t.Errorf("cycles=%+v drops=%+v", cycles, drops)
			}
		})
	}
}

func TestSparseCoverageLiveAndFrozen(t *testing.T) {
	db, gate := runtimeFixture(t)
	defer gate.Close()
	r := New(db, gate, nil, Options{})
	now := time.Now().In(beijing)
	planExec(t, db, `INSERT INTO price_cycles(id,kind,status,scope,started_at,expected_json) VALUES(1,'scheduled','running','pool',?,'{"appids":[220,221],"regions":["cn","us"],"sparse":{"220":["jp","JP","de"]}}')`, timestamp(now.Add(-time.Minute)))
	for _, region := range []string{"CN", "US", "JP"} {
		dataObservation(t, db, 220, region, "ok", "success", "ok", timestamp(now), timestamp(now))
	}
	for _, region := range []string{"CN", "US"} {
		dataObservation(t, db, 221, region, "ok", "success", "ok", timestamp(now), timestamp(now))
	}
	get := priceAPI(t, r)
	for _, frozen := range []bool{false, true} {
		if frozen {
			if err := r.freezeStats(t.Context(), 1, nil, nil, now.Add(-time.Minute), now); err != nil {
				t.Fatal(err)
			}
		}
		var payload map[string]any
		get("cycles/1/coverage", &payload)
		if payload["expectedUnits"] != 4.0 || payload["ok"] != 3.0 || payload["targetsDone"] != 1.0 || payload["unobserved"] != 1.0 {
			t.Errorf("frozen=%v coverage=%+v", frozen, payload)
		}
	}
}

func TestRepairVisibilityAndRecovery(t *testing.T) {
	for _, mode := range []string{"only jp", "all", "none", "needs name", "network failure"} {
		t.Run(mode, func(t *testing.T) {
			db, gate := runtimeFixture(t)
			defer gate.Close()
			planExec(t, db, `INSERT INTO crawl_jobs(kind,status,stats_json) VALUES('repair','failed','{"targets":{"tasks":[{"region":"JP","appids":[220,221]}]},"targetStartedAt":"2026-01-01T00:00:00"}')`)
			var regional, metadata atomic.Int32
			r := New(db, gate, nil, Options{Fetch: func(_ context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
				items := map[int64]storebrowse.Item{}
				if cc == "jp" {
					if extras {
						metadata.Add(1)
					} else {
						regional.Add(1)
					}
					if mode == "network failure" {
						return nil, errors.New("temporary network failure")
					}
				}
				if mode == "none" || (mode != "all" && cc != "jp") {
					return items, nil
				}
				for _, id := range ids {
					item := overridesItem(id, "Game")
					if mode == "needs name" && !extras {
						delete(item, "name")
					}
					if extras {
						delete(item, "purchase_options")
					}
					items[id] = item
				}
				return items, nil
			}})
			get := priceAPI(t, r)
			type job struct {
				ID     int
				Status string
				Stats  struct{ SkipUnits, UnpersistedUnits []string }
			}
			latest := func() job {
				var jobs []job
				get("jobs?limit=1", &jobs)
				if len(jobs) != 1 {
					t.Fatalf("jobs=%v", jobs)
				}
				return jobs[0]
			}
			if mode == "network failure" {
				for i := range 2 {
					err := r.RunRepair(t.Context(), 0)
					current := latest()
					if err == nil || current.ID != i+2 || current.Status != "failed" || len(current.Stats.SkipUnits) != 0 || len(current.Stats.UnpersistedUnits) != 2 {
						t.Fatalf("attempt=%d job=%+v err=%v", i, current, err)
					}
				}
				mode = "only jp"
				regional.Store(0)
			}
			for range 2 {
				if err := r.RunRepair(t.Context(), 0); err != nil {
					t.Fatal(err)
				}
			}
			var games, prices, history int
			err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM games WHERE name='Game'),
 (SELECT COUNT(*) FROM game_current_prices WHERE region_code='JP' AND price=1999),
 (SELECT COUNT(*) FROM game_price_history WHERE region_code='JP' AND price=1999)`).Scan(&games, &prices, &history)
			if err != nil {
				t.Fatal(err)
			}
			pending, err := r.planner.Missing(t.Context(), 0)
			want, extra := 2, int32(0)
			if mode == "none" {
				want = 0
			}
			if mode == "needs name" {
				extra = 1
			}
			current := latest()
			if current.Status != "done" || len(current.Stats.SkipUnits) != 2-want || len(current.Stats.UnpersistedUnits) != 0 {
				t.Errorf("job=%+v", current)
			}
			if err != nil || len(pending) != 0 || games != want || prices != want || history != want || regional.Load() != 1 || metadata.Load() != extra {
				t.Fatalf("games=%d current=%d history=%d price requests=%d metadata=%d pending=%+v err=%v", games, prices, history, regional.Load(), metadata.Load(), pending, err)
			}
		})
	}
}
