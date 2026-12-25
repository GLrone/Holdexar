package humblechoice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/occupancy"
)

func storePage(payload string) string {
	encoded, _ := json.Marshal(payload)
	return "self.__next_f.push([1," + string(encoded) + "])"
}

const storeDetailJSON = `{"bundlePage":{"slug":"first","title":"Set","thumbnailImageUrl":"https://hb-prd.imgix.net/header.jpg","startDate":"2026-06-05T01:00:00Z","endDate":"2026-06-15T01:00:00Z","totalItems":3,"tiers":[
 {"price":{"amount":12.25,"currencyCode":"USD"},"bundleItems":[
 {"title":"Base","steamAppId":101,"deliveryMethods":["steam"]},
 {"title":"Extra: Deluxe Edition","deliveryMethods":["steam"]},
 {"title":"Bonus","deliveryMethods":["other_key"]}]},
 {"price":{"amount":5,"currencyCode":"USD"},"bundleItems":["$x:bundlePage:tiers:0:bundleItems:0"]}]}}`

func TestStoreSourcePreservesTiersAndRejectsBrokenDetails(t *testing.T) {
	sold := int64(0)
	listing := storeListing{Slug: "first", Sold: &sold}
	parse := func(text string) (storeBundle, error) {
		return parseStoreDetail([]byte(storePage(text)), listing, time.Now())
	}
	b, err := parse(storeDetailJSON)
	if err != nil || b.Sold == nil || *b.Sold != 0 || b.Image == "" || len(b.Tiers) != 2 {
		t.Fatal(b, err)
	}
	low, high := b.Tiers[0], b.Tiers[1]
	if low.Price != 5 || high.Price != 12.25 || low.Currency != "USD" {
		t.Fatal(low.Price, high.Price)
	}
	if len(low.Games) != 1 || low.Games[0].AppID == nil || *low.Games[0].AppID != 101 ||
		len(high.Games) != 3 || high.Games[2].Platform != "other_key" {
		t.Fatalf("unexpected data %#v %v", b, err)
	}
	for _, key := range [][2]string{{"bundleItems:0", "bundleItems:5"}, {"tiers:0", "tiers:1"}, {"totalItems\":3", "totalItems\":8"}, {"first", "another"}, {"12.25", "0"}, {"USD", "123"}, {"2026-06-15", "2026-02-15"}} {
		if _, err := parse(strings.ReplaceAll(storeDetailJSON, key[0], key[1])); err == nil {
			t.Errorf("accepted %q", key)
		}
	}
	if storeImage("https://hb-prd.imgix.net.example.org/x") != "" || storeImage("http://hb-prd.imgix.net/x") != "" {
		t.Fatal("non-store image")
	}
	for _, src := range []string{`{"feedItems":[]}`, `{"feedItems":[{"value":{"slug":"../other","category":"games"}}]}`} {
		if _, e := parseStoreList([]byte(storePage(src))); e == nil {
			t.Errorf("accepted %q", src)
		}
	}
}

type storeTransport func(*http.Request) string

func (f storeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(r))), Header: make(http.Header)}, nil
}

func TestStoreRefreshAndReadMerge(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	now := time.Date(2026, 6, 6, 1, 0, 0, 0, time.UTC)
	var mode atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	var searches atomic.Int32
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Path {
		case "/games":
			if mode.Load() == 3 {
				return "invalid"
			}
			return storePage(`{"feedItems":[{"value":{"slug":"first","category":"games","numSold":2}},{"value":{"slug":"first","category":"games"}},{"value":{"slug":"second","category":"games"}},{"value":{"slug":"extra","category":"books"}}]}`)
		case "/games/first":
			if mode.Load() == 1 {
				return "unavailable"
			}
			if mode.Load() == 2 {
				close(entered)
				select {
				case <-release:
				case <-r.Context().Done():
					return ""
				}
			}
			return storePage(storeDetailJSON)
		case "/games/second":
			return storePage(strings.NewReplacer("first", "second", "101", "201", "2026-06-15", "2026-06-16").Replace(storeDetailJSON))
		case "/api/storesearch":
			searches.Add(1)
			return `{"items":[{"id":99,"name":"Extra"},{"id":301,"name":"Extra: Deluxe Edition"}]}`
		}
		t.Errorf("unexpected request %s", r.URL.Path)
		return ""
	})}
	var hydrated []int64
	opts := Options{Client: client, Now: func() time.Time { return now }, Hydrate: func(_ context.Context, ids []int64) error { hydrated = ids; return nil }}
	s := New(db, gate, opts)
	defer s.Close(ctx)
	if err := s.persist(ctx, month{Machine: "june_2026_choice"}, "HB慈善包26年6月包", []mark{{101, "Base"}}, nil, "", false); err != nil {
		t.Fatal(err)
	}
	var mux *http.ServeMux
	bind := func(service *Service) { mux = http.NewServeMux(); service.Register(mux) }
	bind(s)
	request := func(path string, status int) storeSnapshot {
		t.Helper()
		method := "POST"
		if path == "" {
			method = "GET"
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/metadata/hb/bundles"+path, nil))
		var out struct {
			storeSnapshot
			Automatic bool `json:"automatic"`
		}
		if rec.Code != status || status == 200 && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("%s got %d: %s", path, rec.Code, rec.Body.String())
		}
		if status == 200 {
			enabled, err := s.moduleEnabled(ctx)
			if err != nil || out.Automatic != enabled {
				t.Fatalf("automatic %t, module %t: %v", out.Automatic, enabled, err)
			}
		}
		return out.storeSnapshot
	}
	if out := request("", 200); out.Items == nil || len(out.Items) != 0 || out.Failed == nil {
		t.Fatal(out)
	}
	request("/missing/refresh", 404)
	request("/missing/seen", 404)
	out := request("/refresh", 200)
	if len(out.Items) != 2 || out.Items[0].Seen || *out.Items[0].Sold != 2 || out.Items[1].Sold != nil || searches.Load() != 1 || !slices.Equal(hydrated, []int64{101, 301, 201}) {
		t.Fatal(out, searches.Load(), hydrated)
	}
	games := out.Items[0].Tiers[1].Games
	if !games[0].Catalogued || games[1].Catalogued || *games[1].AppID != 301 || games[2].AppID != nil {
		t.Fatal(games)
	}
	mode.Store(1)
	now = now.Add(time.Hour)
	request("/first/refresh", 502)
	partial := request("/refresh", 200)
	if !slices.Equal(partial.Failed, []string{"first"}) || len(partial.Items) != 2 || partial.Items[0].UpdatedAt != out.Items[0].UpdatedAt || partial.Items[1].UpdatedAt == out.Items[1].UpdatedAt {
		t.Fatal(partial)
	}
	mode.Store(2)
	done := make(chan error, 1)
	go func() { _, err := s.SyncStore(ctx); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	request("/refresh", 409)
	request("/first/seen", 200)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mode.Store(3)
	request("/refresh", 502)
	other := New(db, gate, opts)
	defer other.Close(ctx)
	bind(other)
	state := request("", 200)
	if len(state.Items) != 2 || !state.Items[0].Seen || state.Items[1].Seen || len(state.Failed) != 0 {
		t.Fatal(state)
	}
	now = now.Add(time.Hour)
	single := request("/second/refresh", 200)
	if single.Items[0].UpdatedAt != state.Items[0].UpdatedAt || single.Items[1].UpdatedAt == state.Items[1].UpdatedAt || !slices.Equal(hydrated, []int64{201, 301}) {
		t.Fatal(single, hydrated)
	}
	if err := other.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	request("/refresh", 409)
	if result, err := other.SyncStore(ctx); err != nil || result["skipped"] == nil {
		t.Fatal(result, err)
	}
	now = time.Date(2026, 6, 15, 1, 0, 0, 0, time.UTC)
	if remaining := request("", 200); len(remaining.Items) != 1 || remaining.Items[0].Slug != "second" {
		t.Fatal(remaining)
	}
	hbCount(t, db, "SELECT count(*) FROM app_settings WHERE key='hb_store.bundles'", 1)
	hbCount(t, db, "SELECT count(*) FROM games WHERE is_hb=1", 1)
}

func TestStoreFrontsKeepSeparate(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	s := New(db, gate, Options{})
	defer s.Close(ctx)
	mux := http.NewServeMux()
	s.Register(mux)
	one, two := int64(10), int64(20)
	for id, shop := range s.stores {
		shop.fetch = func(context.Context, string, time.Time, storeSnapshot) (storeSnapshot, error) {
			return storeSnapshot{Items: []storeBundle{{
				Slug: "common", Title: id, EndsAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				Tiers: []storeTier{{Price: 3, Currency: "USD", Pick: 1, Games: []storeGame{
					{Title: "Set", Collection: true, AppID: &two, Members: []storeGame{{Title: "Game", Platform: "steam", AppID: &one}}},
					{Title: "Game", Platform: "steam"},
				}}},
			}}}, nil
		}
	}
	request := func(method, id, action string, status int) storeSnapshot {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/metadata/"+id+"/bundles"+action, nil))
		var result storeSnapshot
		if w.Code != status || (status == 200 && json.Unmarshal(w.Body.Bytes(), &result) != nil) {
			t.Fatalf("%s %s %d %s", id, action, w.Code, w.Body)
		}
		return result
	}
	for id := range s.stores {
		data := request("POST", id, "/refresh", 200)
		if !slices.Equal(data.ids(), []int64{one}) || data.Items[0].Tiers[0].Games[1].AppID == nil {
			t.Fatal(data)
		}
	}
	request("POST", "fanatical", "/common/seen", 200)
	request("POST", "gmg", "/unknown/refresh", 404)
	request("GET", "unknown", "", 404)
	s.stores["fanatical"].fetch = func(context.Context, string, time.Time, storeSnapshot) (storeSnapshot, error) {
		return storeSnapshot{}, errStoreData
	}
	request("POST", "fanatical", "/common/refresh", 502)
	for id := range s.stores {
		result := request("GET", id, "", 200)
		if len(result.Items) != 1 || result.Items[0].Title != id || result.Items[0].Seen != (id == "fanatical") {
			t.Fatal(result)
		}
	}
}

func TestStoreOnlyReusesUniqueEdition(t *testing.T) {
	a, b := int64(1), int64(2)
	pack := func(entries ...storeGame) storeSnapshot {
		return storeSnapshot{Items: []storeBundle{{Tiers: []storeTier{{Games: entries}}}}}
	}
	previous := pack(storeGame{Title: "Same", Platform: "steam", AppID: &a}, storeGame{Title: "Same", Platform: "steam", AppID: &b}, storeGame{Title: "Game", Platform: "steam", AppID: &a})
	next := pack(storeGame{Title: "Same", Platform: "steam"}, storeGame{Title: "Game", Platform: "steam"}, storeGame{Title: "Game Deluxe", Platform: "steam"}, storeGame{Title: "Game", Platform: "epic"})
	reuseLinkedGames(previous, next)
	for i, g := range next.Items[0].Tiers[0].Games {
		if (i == 1) != (g.AppID != nil) || (g.AppID != nil && *g.AppID != a) {
			t.Fatal(i, g)
		}
	}
}

func TestRunBoundedRespectsLimit(t *testing.T) {
	var current, peak atomic.Int32
	runBounded(t.Context(), 12, 3, func(int) {
		n := current.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		current.Add(-1)
	})
	if peak.Load() > 3 || peak.Load() < 1 {
		t.Fatalf("expected peak concurrency in [1,3], got %d", peak.Load())
	}
}

func TestHistoryHydrateCrawlerBusyIsDeferred(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	if err := db.QueryRowContext(ctx, "SELECT 1").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO games(appid,name,is_hb,hb_data,is_epic,family_sharing,trading_cards,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(101,'Game',1,'2026年6月',0,0,0,0,0,0,0,0,0,0,0,0)`); err != nil {
		t.Fatal(err)
	}
	var logs []string
	s := New(db, gate, Options{
		AutoHistory: true,
		Client: &http.Client{Transport: storeTransport(func(r *http.Request) string {
			if strings.Contains(r.URL.Path, "ajaxgetlists") {
				return `{"total_count":1,"list_details":[{"listid":"174004","title":"Humble Choice JUNE 2026"}]}`
			}
			return `<div data-curatorlistdata="[{&quot;multi_detail_lists&quot;:[{&quot;apps&quot;:[{&quot;recommended_app&quot;:{&quot;appid&quot;:101}}]}]}]"></div>`
		})},
		Hydrate: func(context.Context, []int64) error { return occupancy.ErrCrawlerBusy },
		Log:     func(format string, args ...any) { logs = append(logs, format) },
	})
	defer s.Close(ctx)
	if err := s.saveHistoryState(ctx, historyState{PreCurator: true, C12h: true, Lists: map[string]string{"174004": "2026-06"}}); err != nil {
		t.Fatal(err)
	}
	res, err := s.SyncHistory(ctx, false)
	if err != nil {
		t.Fatalf("expected deferred nil error, got res=%v err=%v", res, err)
	}
	if res["deferred"] != true || res["complete"] != false || res["ok"] != true {
		t.Fatalf("unexpected deferred result: %v", res)
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "让位") {
		t.Fatalf("expected yield log, got %v", logs)
	}
}
