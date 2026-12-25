package boards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func noBoardDelay(context.Context, time.Duration) error { return nil }

func TestCachedTop100ReadsOnlyCurrentSnapshot(t *testing.T) {
	now := time.Now()
	c := New(Options{Now: func() time.Time { return now }})
	s := c.states["topsellers"]
	s.ids, s.at = make([]int64, 110), now
	s.ids[0] = 42
	ids := c.CachedTop100()
	if len(ids) != 100 || ids[0] != 42 {
		t.Fatalf("snapshot: %v", ids)
	}
	ids[0] = 0
	if s.ids[0] != 42 {
		t.Fatal("export modified the board")
	}
	now = now.Add(StaleTTL + time.Second)
	if len(c.CachedTop100()) != 0 {
		t.Fatal("expired ranking")
	}
}

func boardItems(w http.ResponseWriter, ids ...int64) {
	items := []map[string]string{}
	for _, id := range ids {
		items = append(items, map[string]string{"logo": fmt.Sprintf("https://cdn.example/apps/%d/capsule.jpg", id)})
	}
	json.NewEncoder(w).Encode(map[string]any{"items": items})
}

func TestSpecialsPaginationDeduplicatesRankOrder(t *testing.T) {
	starts := []int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("start"))
		starts = append(starts, start)
		for k, want := range map[string]string{"count": "100", "json": "1", "specials": "1", "sort_by": "Global_Topsellers", "hidef2p": "1", "category1": "998", "l": "english"} {
			if q.Get(k) != want {
				t.Errorf("query %s=%q want %q", k, q.Get(k), want)
			}
		}
		if r.Header.Get("Cookie") != "birthtime=315532800; mature_content=1" || r.Header.Get("Accept-Language") == "" {
			t.Error("missing public content request headers")
		}
		switch start {
		case 0:
			json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]string{"logo": "/apps/12/a"}, map[string]string{"logo": "/apps/10/a"}, map[string]string{"logo": "/bundles/99/a"}}})
		case 100:
			boardItems(w, 12, 15)
		default:
			boardItems(w)
		}
	}))
	defer srv.Close()
	c := New(Options{Endpoint: srv.URL, HTTPClient: srv.Client(), Sleep: noBoardDelay})
	got, err := c.Get(context.Background(), "specials")
	if err != nil || !reflect.DeepEqual(got, []int64{12, 10, 15}) {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if !reflect.DeepEqual(starts, []int{0, 100, 200, 300, 400}) {
		t.Fatalf("pagination=%v", starts)
	}
}

func TestBoardParametersAndFivePageLimit(t *testing.T) {
	for key, def := range definitions {
		if key == "specials" {
			continue
		}
		t.Run(key, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				for k, v := range def.params {
					if q.Get(k) != v[0] {
						t.Errorf("%s=%q want %q", k, q.Get(k), v[0])
					}
				}
				start, _ := strconv.Atoi(q.Get("start"))
				ids := make([]int64, 100)
				for i := range ids {
					ids[i] = int64(start + i + 1)
				}
				boardItems(w, ids...)
			}))
			defer srv.Close()
			c := New(Options{Endpoint: srv.URL, Sleep: noBoardDelay})
			got, err := c.Get(context.Background(), key)
			if err != nil || len(got) != 500 || calls != 5 || got[0] != 1 || got[499] != 500 {
				t.Fatalf("len=%d calls=%d err=%v", len(got), calls, err)
			}
		})
	}
}

func TestBoardHotStaleFailureAndForcedRefresh(t *testing.T) {
	var failed atomic.Bool
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failed.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		if r.URL.Query().Get("start") == "0" {
			boardItems(w, 20, 30)
		} else {
			boardItems(w)
		}
	}))
	defer srv.Close()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	c := New(Options{Endpoint: srv.URL, Now: func() time.Time { return now }, Sleep: noBoardDelay})
	got, err := c.Get(context.Background(), "topsellers")
	if err != nil || len(got) != 2 {
		t.Fatalf("initial=%v err=%v", got, err)
	}
	got[0] = 99
	failed.Store(true)
	now = now.Add(HotTTL - time.Nanosecond)
	got, err = c.Get(context.Background(), "topsellers")
	if err != nil || got[0] != 20 || calls.Load() != 2 {
		t.Fatalf("hot=%v calls=%d err=%v", got, calls.Load(), err)
	}
	now = now.Add(time.Nanosecond)
	got, err = c.Get(context.Background(), "topsellers")
	if err != nil || got[0] != 20 || calls.Load() != 3 {
		t.Fatalf("stale=%v calls=%d err=%v", got, calls.Load(), err)
	}
	now = now.Add(23 * time.Hour)
	got, err = c.Get(context.Background(), "topsellers")
	if err != nil || len(got) != 0 {
		t.Fatalf("expired=%v err=%v", got, err)
	}
	got, err = c.Refresh(context.Background(), "topsellers")
	if err != nil || !reflect.DeepEqual(got, []int64{20, 30}) {
		t.Fatalf("forced refresh fallback=%v err=%v", got, err)
	}
	got, err = c.Get(context.Background(), "popularnew")
	if err != nil || len(got) != 0 {
		t.Fatalf("board caches mixed: %v %v", got, err)
	}
}

func TestBoardPartialFailurePreservesCollectedSnapshot(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("start") == "0" {
			boardItems(w, 42)
			return
		}
		http.Error(w, "limited", 429)
	}))
	defer srv.Close()
	c := New(Options{Endpoint: srv.URL, Sleep: noBoardDelay})
	got, err := c.Get(context.Background(), "specials")
	if err != nil || !reflect.DeepEqual(got, []int64{42}) || calls.Load() != 2 {
		t.Fatalf("partial=%v calls=%d err=%v", got, calls.Load(), err)
	}
	got, err = c.Get(context.Background(), "specials")
	if err != nil || len(got) != 1 || calls.Load() != 2 {
		t.Fatalf("partial not cached: %v %v", got, err)
	}
}

func TestBoardConcurrentMissAndCancellation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("start") == "0" {
			boardItems(w, 7)
		} else {
			boardItems(w)
		}
	}))
	defer srv.Close()
	c := New(Options{Endpoint: srv.URL, Sleep: noBoardDelay})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := c.Get(context.Background(), "topsellers")
			if err != nil || !reflect.DeepEqual(got, []int64{7}) {
				t.Errorf("concurrent=%v %v", got, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatalf("duplicate fetches=%d", calls.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Get(ctx, "topsellers"); err != context.Canceled {
		t.Fatalf("cancel=%v", err)
	}
	if _, err := c.Get(context.Background(), "unknown"); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestBoardProxyResolverUsesExistingPublicChannel(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("start") == "0" {
			boardItems(w, 88)
		} else {
			boardItems(w)
		}
	}))
	defer srv.Close()
	c := New(Options{Endpoint: "http://steam.invalid/search/results", Proxy: func(context.Context) (string, error) { return srv.URL, nil }, Sleep: noBoardDelay})
	got, err := c.Get(context.Background(), "topsellers")
	if err != nil || !reflect.DeepEqual(got, []int64{88}) || calls.Load() != 2 {
		t.Fatalf("proxy=%v calls=%d err=%v", got, calls.Load(), err)
	}
}

func TestBoardFetchLiveAndGetStrictSurfaceColdFailures(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "upstream down", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Query().Get("start") == "0" {
			boardItems(w, 101, 102)
		} else {
			boardItems(w)
		}
	}))
	defer srv.Close()
	c := New(Options{Endpoint: srv.URL, HTTPClient: srv.Client(), Sleep: noBoardDelay})
	if _, err := c.FetchLive(context.Background(), "topsellers"); err == nil {
		t.Fatal("FetchLive should surface HTTP 503 on empty cache")
	}
	if _, err := c.GetStrict(context.Background(), "specials"); err == nil {
		t.Fatal("GetStrict should surface HTTP 503 on cold cache miss")
	}
	down.Store(false)
	got, err := c.GetStrict(context.Background(), "specials")
	if err != nil || !reflect.DeepEqual(got, []int64{101, 102}) {
		t.Fatalf("GetStrict recovery=%v err=%v", got, err)
	}
	down.Store(true)
	got, err = c.GetStrict(context.Background(), "specials")
	if err != nil || !reflect.DeepEqual(got, []int64{101, 102}) {
		t.Fatalf("GetStrict warm cache=%v err=%v", got, err)
	}
	if _, err := c.FetchLive(context.Background(), "topsellers"); err == nil {
		t.Fatal("FetchLive should still surface HTTP error when topsellers uncached")
	}
}

func TestBoardsStoreQueryAndChartsFailover(t *testing.T) {
	var primaryCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search", "/featured":
			primaryCalls.Add(1)
			http.Error(w, "store blocked", http.StatusServiceUnavailable)
		case "/storequery":
			var spec struct {
				Query struct {
					Sort    int `json:"sort"`
					Filters struct {
						PriceFilters *struct {
							MinDiscount int `json:"min_discount_percent"`
						} `json:"price_filters"`
						ComingSoon bool `json:"coming_soon_only"`
					} `json:"filters"`
				} `json:"query"`
			}
			_ = json.Unmarshal([]byte(r.URL.Query().Get("input_json")), &spec)
			var ids []map[string]any
			switch {
			case spec.Query.Filters.PriceFilters != nil && spec.Query.Filters.PriceFilters.MinDiscount >= 1:
				ids = []map[string]any{{"appid": 301}, {"appid": 302}}
			case spec.Query.Sort == 20:
				ids = []map[string]any{{"appid": 303}}
			case spec.Query.Sort == 40:
				ids = []map[string]any{{"appid": 304}}
			case spec.Query.Filters.ComingSoon:
				ids = []map[string]any{{"appid": 305}}
			default:
				ids = []map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"ids": ids}})
		case "/charts":
			_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"ranks": []map[string]any{{"appid": 401}, {"appid": 402}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 11, 22, 16, 30, 0, 0, time.UTC)
	c := New(Options{
		Endpoint:         srv.URL + "/search",
		FeaturedEndpoint: srv.URL + "/featured",
		QueryEndpoint:    srv.URL + "/storequery",
		ChartsEndpoint:   srv.URL + "/charts",
		HTTPClient:       srv.Client(),
		Now:              func() time.Time { return now },
		Sleep:            noBoardDelay,
	})

	specIDs, err := c.GetStrict(context.Background(), "specials")
	if err != nil || !reflect.DeepEqual(specIDs, []int64{301, 302}) {
		t.Fatalf("specials failover=%v err=%v", specIDs, err)
	}
	if primaryCalls.Load() != 1 {
		t.Fatalf("expected 1 primary hit before cooldown, got %d", primaryCalls.Load())
	}
	topIDs, err := c.FetchLive(context.Background(), "topsellers")
	if err != nil || !reflect.DeepEqual(topIDs, []int64{401, 402}) {
		t.Fatalf("topsellers charts failover=%v err=%v", topIDs, err)
	}
	revIDs, err := c.Search(context.Background(), url.Values{"sort_by": {"Reviews_DESC"}}, 100, 1)
	if err != nil || !reflect.DeepEqual(revIDs, []int64{304}) {
		t.Fatalf("search reviews failover=%v err=%v", revIDs, err)
	}
	feat, err := c.FeaturedCategories(context.Background(), "CN")
	if err != nil || !reflect.DeepEqual(feat["specials"], []int64{301, 302}) || !reflect.DeepEqual(feat["top_sellers"], []int64{401, 402}) || !reflect.DeepEqual(feat["new_releases"], []int64{303}) || !reflect.DeepEqual(feat["coming_soon"], []int64{305}) {
		t.Fatalf("featured failover=%v err=%v", feat, err)
	}
	if primaryCalls.Load() != 1 {
		t.Fatalf("cooldown should prevent extra store requests during failover window, got %d", primaryCalls.Load())
	}
}

func TestBoardConcurrentFetchDoesNotHoldMutexAcrossIO(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	var topCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("filter") == "popularnew" {
			if r.URL.Query().Get("start") == "0" {
				boardItems(w, 55)
			} else {
				boardItems(w)
			}
			return
		}
		topCalls.Add(1)
		if r.URL.Query().Get("start") == "0" {
			enterOnce.Do(func() { close(entered) })
			<-release
			boardItems(w, 7)
			return
		}
		boardItems(w)
	}))
	defer srv.Close()

	c := New(Options{Endpoint: srv.URL, HTTPClient: srv.Client(), Sleep: noBoardDelay})
	type result struct {
		ids []int64
		err error
	}
	leaderCh := make(chan result, 1)
	go func() {
		ids, err := c.Get(context.Background(), "topsellers")
		leaderCh <- result{ids, err}
	}()
	<-entered

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Get(timeoutCtx, "topsellers"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("follower should time out without waiting for leader I/O, got %v", err)
	}

	popIDs, err := c.Get(context.Background(), "popularnew")
	if err != nil || !reflect.DeepEqual(popIDs, []int64{55}) {
		t.Fatalf("independent board failed while topsellers in-flight: %v %v", popIDs, err)
	}

	waiterCh := make(chan result, 1)
	go func() {
		ids, err := c.Get(context.Background(), "topsellers")
		waiterCh <- result{ids, err}
	}()
	time.Sleep(15 * time.Millisecond)
	close(release)

	r1 := <-leaderCh
	r2 := <-waiterCh
	if r1.err != nil || !reflect.DeepEqual(r1.ids, []int64{7}) {
		t.Fatalf("leader=%v err=%v", r1.ids, r1.err)
	}
	if r2.err != nil || !reflect.DeepEqual(r2.ids, []int64{7}) {
		t.Fatalf("waiter=%v err=%v", r2.ids, r2.err)
	}
	r1.ids[0] = 999
	if r2.ids[0] != 7 {
		t.Fatalf("waiter slice aliased leader slice: %v", r2.ids)
	}
	if topCalls.Load() != 2 {
		t.Fatalf("expected deduplicated single fetch (2 HTTP pages), got %d", topCalls.Load())
	}
}

func TestBoardLeaderCancelAllowsFollowerTakeover(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("start") != "0" {
			boardItems(w)
			return
		}
		if attempt.Add(1) == 1 {
			close(entered)
			<-release
			http.Error(w, "aborted", http.StatusServiceUnavailable)
			return
		}
		boardItems(w, 99)
	}))
	defer srv.Close()

	c := New(Options{Endpoint: srv.URL, HTTPClient: srv.Client(), Sleep: noBoardDelay})
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderCh := make(chan error, 1)
	go func() {
		_, err := c.Get(leaderCtx, "topsellers")
		leaderCh <- err
	}()
	<-entered

	followerCh := make(chan []int64, 1)
	go func() {
		ids, err := c.Get(context.Background(), "topsellers")
		if err != nil {
			t.Errorf("follower failed after leader cancel: %v", err)
		}
		followerCh <- ids
	}()
	time.Sleep(15 * time.Millisecond)
	cancelLeader()
	close(release)

	if err := <-leaderCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err=%v want context.Canceled", err)
	}
	if got := <-followerCh; !reflect.DeepEqual(got, []int64{99}) {
		t.Fatalf("follower takeover got=%v want [99]", got)
	}
}

func TestBoardProxyTransportReuseAndRotation(t *testing.T) {
	var proxyAddr atomic.Value
	proxyAddr.Store("http://127.0.0.1:18081")
	c := New(Options{
		Proxy: func(context.Context) (string, error) {
			return proxyAddr.Load().(string), nil
		},
	})
	c1, _, err := c.httpClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := c.httpClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("expected proxy client reuse for identical proxy URL")
	}
	proxyAddr.Store("http://127.0.0.1:18082")
	c3, _, err := c.httpClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c3 == c1 {
		t.Fatalf("expected new client when proxy URL changes")
	}
	proxyAddr.Store("")
	c4, _, err := c.httpClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c4 != c.opts.HTTPClient {
		t.Fatalf("expected base HTTP client when proxy clears")
	}
}

func TestFetchStoreQueryForwardsTagsHideF2PAndSkipsLastSleep(t *testing.T) {
	var seenInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			if r.URL.Query().Get("start") == "0" {
				boardItems(w, 101)
			} else {
				boardItems(w)
			}
		case "/storequery":
			seenInput = r.URL.Query().Get("input_json")
			_, _ = w.Write([]byte(`{"response":{"ids":[{"appid":501}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var sleeps atomic.Int32
	c := New(Options{
		Endpoint:      srv.URL + "/search",
		QueryEndpoint: srv.URL + "/storequery",
		HTTPClient:    srv.Client(),
		Sleep: func(context.Context, time.Duration) error {
			sleeps.Add(1)
			return nil
		},
	})
	if _, err := c.Search(context.Background(), url.Values{"specials": {"1"}}, 100, 1); err != nil {
		t.Fatal(err)
	}
	if sleeps.Load() != 0 {
		t.Fatalf("last page should not sleep, got %d sleeps", sleeps.Load())
	}

	ids, err := c.fetchStoreQuery(context.Background(), "custom", url.Values{
		"tags":    {"492, 19"},
		"hidef2p": {"1"},
	}, 50, 1)
	if err != nil || !reflect.DeepEqual(ids, []int64{501}) {
		t.Fatalf("fetchStoreQuery got=%v err=%v", ids, err)
	}
	var decoded struct {
		Query struct {
			Filters struct {
				Tags        []int64 `json:"tagids_must_match"`
				PriceFilter struct {
					ExcludeFree bool `json:"exclude_free_items"`
				} `json:"price_filters"`
			} `json:"filters"`
		} `json:"query"`
	}
	if err := json.Unmarshal([]byte(seenInput), &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Query.Filters.Tags, []int64{492, 19}) || !decoded.Query.Filters.PriceFilter.ExcludeFree {
		t.Fatalf("unexpected fallback filters: %s", seenInput)
	}
}
