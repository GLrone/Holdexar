package wishlist_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/crawl"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
	"holdexar/server-go/internal/wishlist"
)

func extPoolFixture(t *testing.T) (*wishlist.Pool, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, e := store.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if e = store.InitializeFreshDatabase(context.Background(), db); e != nil {
		t.Fatal(e)
	}
	gate := store.NewWriteGate(db, path)
	return wishlist.NewPool(db, gate, monitoring.New(db, gate)), db
}

func TestBusyFirstCrawlContinuesOnIdleAndFillsMissingGlobalRegion(t *testing.T) {
	pool, db := extPoolFixture(t)
	ctx := context.Background()
	if _, e := db.Exec(`UPDATE crawl_regions SET enabled=(code='cn'); INSERT INTO tracked_accounts(steamid,kinds_json,created_at) VALUES('a','{"wishlist":true,"owned":false}','2026-11-01'),('b','{"wishlist":true,"owned":false}','2026-11-02'); INSERT INTO app_settings(key,value_json) VALUES('crawl.owned_regions','["us"]') ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json; INSERT INTO game_current_prices(appid,region_code,currency,price,cny_fen,original_price,discount_percent,price_status,fail_count) VALUES(221,'US','USD',10,70,10,0,'ok',0)`); e != nil {
		t.Fatal(e)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := 220
		if r.URL.Query().Get("steamid") == "b" {
			id = 221
		}
		fmt.Fprintf(w, `{"response":{"items":[{"appid":%d}]}}`, id)
	}))
	defer upstream.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	var block, unblock sync.Once
	var s *wishlist.Service
	runtime := crawl.New(db, pool.Gate, nil, crawl.Options{AfterIdle: func(stopped bool) { s.PricesIdle(stopped) }, Fetch: func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
		if len(ids) > 0 && ids[0] == 220 {
			block.Do(func() { close(entered) })
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		items := map[int64]storebrowse.Item{}
		for _, id := range ids {
			items[id] = storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": "fixture", "purchase_options": []any{map[string]any{"packageid": "39", "final_price_in_cents": "999", "original_price_in_cents": "1999", "discount_pct": "50"}}}
		}
		return items, nil
	}})
	s = wishlist.NewService(ctx, pool, wishlist.ServiceOptions{Steam: wishlist.NewSteam(wishlist.SteamOptions{HTTPClient: upstream.Client(), WishlistURL: upstream.URL}), Crawl: func(_ context.Context, w, o []int64) (bool, error) { return runtime.StartAccountDiscovery(ctx, w, o) }, CrawlBusy: func(e error) bool { return errors.Is(e, crawl.ErrBusy) }})
	t.Cleanup(func() { unblock.Do(func() { close(release) }); s.Close(ctx); runtime.Close(ctx) })
	if _, e := s.SyncAccount(ctx, "a", true); e != nil {
		t.Fatal(e)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first crawl absent")
	}
	b, e := s.SyncAccount(ctx, "b", true)
	if e != nil || b["crawlTriggered"] != false {
		t.Fatalf("busy not observed %v %v", b, e)
	}
	unblock.Do(func() { close(release) })
	deadline := time.Now().Add(4 * time.Second)
	for {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=221 AND region_code='CN'`).Scan(&n)
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("busy handoff lost or US price hid missing CN")
		}
		time.Sleep(time.Millisecond)
	}
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e = runtime.Close(ctx); e != nil {
		t.Fatal(e)
	}
	var jobs int
	db.QueryRow(`SELECT COUNT(*) FROM crawl_jobs WHERE kind='wishlist_sync'`).Scan(&jobs)
	if jobs != 2 {
		t.Fatalf("handoff duplicated jobs %d", jobs)
	}
}

func TestInvalidOwnedRegionPlanningDoesNotLoopOnIdle(t *testing.T) {
	pool, db := extPoolFixture(t)
	ctx := context.Background()
	if _, e := db.Exec(`UPDATE crawl_regions SET enabled=(code='cn'); INSERT INTO tracked_accounts(steamid,created_at) VALUES('a','2026-11-01'); INSERT INTO wishlist_items(steamid,appid,active,owned,wishlisted,manual,excluded,manual_pool,board_pool) VALUES('a',220,1,1,0,0,0,0,0); INSERT INTO app_settings(key,value_json) VALUES('crawl.owned_regions','["cn","unknown"]') ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Monitor.Apply(ctx, "game", []int64{220}, monitoring.Change{AddOnly: true, Sources: map[int64][]string{220: {"owned"}}}); e != nil {
		t.Fatal(e)
	}
	var s *wishlist.Service
	var calls atomic.Int32
	runtime := crawl.New(db, pool.Gate, nil, crawl.Options{AfterIdle: func(stopped bool) { s.PricesIdle(stopped) }})
	s = wishlist.NewService(ctx, pool, wishlist.ServiceOptions{CrawlBusy: func(e error) bool { return errors.Is(e, crawl.ErrBusy) }, Crawl: func(_ context.Context, w, o []int64) (bool, error) {
		calls.Add(1)
		return runtime.StartAccountDiscovery(ctx, w, o)
	}})
	t.Cleanup(func() { s.Close(ctx); runtime.Close(ctx) })
	if _, e := s.Backfill(ctx); e == nil {
		t.Fatal("invalid configuration accepted")
	}
	time.Sleep(40 * time.Millisecond)
	if e := s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	pending := s.PricePendingForTest()
	if calls.Load() > 2 || pending != 0 {
		t.Fatalf("planning failure idle loop: %d, pending=%d", calls.Load(), pending)
	}
}
