package epicfree

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/notifications"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/store"
)

func epicServiceDB(t *testing.T) (*sql.DB, *store.WriteGate) {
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
	return db, store.NewWriteGate(db, path)
}

func TestColdOffersReturnBeforeFetchAndBackOffAfterFailure(t *testing.T) {
	db, gate := epicServiceDB(t)
	ctx := t.Context()
	var calls atomic.Int32
	var elapsed atomic.Int64
	started := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	noMobile := func(context.Context) (*MobileOffer, error) { return nil, nil }
	s := New(ctx, db, gate, Options{
		Now: func() time.Time { return time.Unix(elapsed.Load(), 0) },
		Fetch: func(ctx context.Context) ([]Offer, error) {
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return nil, errors.New("fixture unavailable")
			}
			return []Offer{}, nil
		},
		Mobile: noMobile, Breaker: noMobile,
	})
	defer s.Close(context.Background())
	defer unblock()
	mux := http.NewServeMux()
	s.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	get := func(timeout time.Duration) (string, error) {
		resp, err := (&http.Client{Timeout: timeout}).Get(srv.URL + "/api/v1/metadata/epic/offers")
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return string(body), err
	}
	body, err := get(500 * time.Millisecond)
	if err != nil || !strings.Contains(body, `"offers":[]`) || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"stale":true`) {
		unblock()
		t.Fatalf("cold offers blocked or returned no polling state: %s %v", body, err)
	}
	<-started
	s.mu.Lock()
	first := s.active
	s.mu.Unlock()
	if _, err := get(500 * time.Millisecond); err != nil || calls.Load() != 1 {
		t.Fatalf("concurrent cold offers: fetches=%d, err=%v", calls.Load(), err)
	}
	unblock()
	<-first.done
	if _, err := get(500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if active != nil || calls.Load() != 1 {
		t.Fatalf("cold request retried during cooldown: fetches=%d", calls.Load())
	}
	elapsed.Store(120)
	if _, err := get(500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := s.wait(waitCtx); err != nil {
		t.Fatal(err)
	}
	body, err = get(500 * time.Millisecond)
	if err != nil || !strings.Contains(body, `"cached":true`) || strings.Contains(body, `"stale":true`) || calls.Load() != 2 {
		t.Fatalf("recovered offers: fetches=%d, body=%s, err=%v", calls.Load(), body, err)
	}
}

func TestOffersAndRefreshSharePromotionHistoryAndNotificationIdentity(t *testing.T) {
	ctx := context.Background()
	db, gate := epicServiceDB(t)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('notifications.prefs','{"enabled":true}'),
		('smtp.host','"capture"'),('smtp.user','"sender@example.test"'),('smtp.password','"capture-only"'),
		('smtp.to_addr','"capture@example.test"')`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 8, 11, 0, 0, 0, time.UTC)
	var polls, phase atomic.Int32
	noMobile := func(context.Context) (*MobileOffer, error) { return nil, nil }
	opts := Options{
		Now: func() time.Time { return now },
		Fetch: func(context.Context) ([]Offer, error) {
			polls.Add(1)
			return []Offer{
				{Title: "First Game", Start: "2026-11-5", End: "2026-11-12"},
				{Title: "Second Game", TitleCn: "第二款", Start: "2026-11-8", End: "2026-11-18", Upcoming: phase.Load() == 0},
			}, nil
		},
		Match: func(_ context.Context, offers []Offer) []Offer {
			for i := range offers {
				id := int64(220 + i)
				offers[i].AppID = &id
			}
			return offers
		},
		Mobile: noMobile, Breaker: noMobile,
		MobileFromPC: func(context.Context, []Offer) (*MobileOffer, error) { return nil, nil },
	}
	s := New(ctx, db, gate, opts)
	defer s.Close(ctx)
	initial, err := s.Offers(ctx, true)
	if err != nil || !initial.OK || len(initial.Offers) != 2 {
		t.Fatalf("initial view: %+v %v", initial, err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='epic_free'", 0)
	if result, err := s.Refresh(ctx); err != nil || result["ok"] != true {
		t.Fatalf("initial marking: %v %v", result, err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE is_epic=1 AND updated_at IS NULL", 2)
	assertEpicCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='epic_free'", 1)
	var captured []string
	delivery := notifications.NewDelivery(db, gate, notifications.DeliveryOptions{
		Now: func() time.Time { return now.Add(time.Minute).In(sched.DefaultLoc) },
		Send: func(_ context.Context, smtp notifications.SMTPConfig, subject, body string) (bool, string) {
			if smtp.ToAddr != "capture@example.test" {
				t.Errorf("wrong fixture recipient: %s", smtp.ToAddr)
			}
			captured = append(captured, subject+" "+body)
			return true, ""
		},
	})
	if _, err := delivery.Dispatch(ctx, nil); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	if _, err := s.Offers(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='epic_free'", 2)
	assertEpicCount(t, db, "SELECT count(*) FROM notification_candidates WHERE event_type='EPIC_FREE' AND recipient='capture@example.test'", 2)
	for range 2 {
		if _, err := delivery.Dispatch(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(captured) != 2 || !strings.Contains(captured[0], "First Game") || !strings.Contains(captured[1], "第二款") {
		t.Fatalf("Epic reminders were omitted or duplicated: %d", len(captured))
	}
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=221 AND epic_date='2026-11-8'", 1)
	if _, err := db.Exec("INSERT INTO app_settings(key,value_json) VALUES('fetch.epic_free','false') ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json"); err != nil {
		t.Fatal(err)
	}
	before := polls.Load()
	restarted := New(ctx, db, gate, opts)
	defer restarted.Close(ctx)
	loaded, err := restarted.Offers(ctx, false)
	if err != nil || !loaded.Cached || !loaded.Stale || len(loaded.Offers) != 2 || polls.Load() != before {
		t.Fatalf("disabled restart: %+v %v; polls=%d", loaded, err, polls.Load())
	}
}

func TestLegacyNoticeAndFailedCandidateCanRetryWithoutDuplicate(t *testing.T) {
	db, gate := epicServiceDB(t)
	ctx := context.Background()
	s := New(ctx, db, gate, Options{})
	defer s.Close(ctx)
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('notifications.prefs','{"enabled":true}'),
		('smtp.to_addr','"capture@example.test"');
		INSERT INTO fact_notices(source,kind,fact_key) VALUES('epic_free','free_rotation','epic_free:title:older|title:known');
		CREATE TRIGGER epic_candidate_fixture BEFORE INSERT ON notification_candidates
		BEGIN SELECT RAISE(ABORT,'fixture rejected candidate'); END`); err != nil {
		t.Fatal(err)
	}
	offers := []Offer{{Title: "Known"}, {Title: "New"}}
	if _, err := s.recordNotices(ctx, offers, time.Now().In(sched.DefaultLoc)); err == nil {
		t.Fatal("candidate failure was swallowed")
	}
	assertEpicCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='epic_free'", 1)
	if _, err := db.Exec("DROP TRIGGER epic_candidate_fixture"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.recordNotices(ctx, offers, time.Now().In(sched.DefaultLoc)); err != nil || n != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='epic_free'", 2)
	assertEpicCount(t, db, "SELECT count(*) FROM notification_candidates WHERE event_type='EPIC_FREE'", 1)
}

func TestImportHTTPRetainsFirstGiftAndSteamOffersReadPriceState(t *testing.T) {
	db, gate := epicServiceDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 8, 5, 0, 0, 0, time.UTC)
	s := New(ctx, db, gate, Options{Now: func() time.Time { return now }})
	defer s.Close(ctx)
	mux := http.NewServeMux()
	s.Register(mux)
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/metadata/epic/list", strings.NewReader(body)))
		return rec
	}
	if w := post(`{"games":[{"appid":"220","title":"Saved name","free_start":"2026年5月08日"},{"appid":221,"free_start":"2026-02-31"}]}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"freeStart":"2026-5-8"`) {
		t.Fatalf("historical list: %d %s", w.Code, w.Body)
	}
	if w := post(`{"games":[{"appid":220,"title":"New name","free_start":"2026/12/1"}]}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"marked":[]`) {
		t.Fatalf("repeat history import: %d %s", w.Code, w.Body)
	}
	if w := post(`{"games":[{"appid":900},{"appid":"bad"}]}`); w.Code != 422 {
		t.Fatalf("invalid list accepted: %d %s", w.Code, w.Body)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=220 AND name='Saved name' AND epic_date='2026-5-8'", 1)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=221 AND epic_date IS NULL AND is_epic=1", 1)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=900", 0)
	if _, err := db.Exec("UPDATE games SET free_kind='promo',promo_end_at=? WHERE appid=220", now.Unix()+3600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE games SET free_kind='promo',promo_end_at=? WHERE appid=221", now.Unix()-1); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/metadata/steam/offers", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"appid":220`) || strings.Contains(w.Body.String(), `"appid":221`) {
		t.Fatalf("Steam offer query: %d %s", w.Code, w.Body)
	}
}

func assertEpicCount(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got=%d want=%d err=%v", query, got, want, err)
	}
}

func TestTitleIdentityUsesAppIDWhenPresent(t *testing.T) {
	id := int64(220)
	if got := titleIdentity(Offer{Title: "Half-Life 2", AppID: &id}); got != "appid:220" {
		t.Fatalf("got %q, want appid:220", got)
	}
	if got := titleIdentity(Offer{Title: "  Free Game  "}); got != "title:free game" {
		t.Fatalf("got %q, want title:free game", got)
	}
	db, gate := epicServiceDB(t)
	ctx := context.Background()
	s := New(ctx, db, gate, Options{})
	defer s.Close(ctx)
	if n, err := s.recordNotices(ctx, []Offer{{Title: "Localized V1", AppID: &id}}, time.Now()); err != nil || n != 1 {
		t.Fatalf("first appid notice: n=%d err=%v", n, err)
	}
	if n, err := s.recordNotices(ctx, []Offer{{Title: "Localized V2", AppID: &id}}, time.Now()); err != nil || n != 0 {
		t.Fatalf("same appid with changed title should dedupe: n=%d err=%v", n, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBoundedSteamAndMobileFanouts(t *testing.T) {
	var activeSteam, maxSteam atomic.Int32
	steamClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		switch req.URL.Path {
		case "/api/storesearch/":
			cur := activeSteam.Add(1)
			for {
				prev := maxSteam.Load()
				if cur <= prev || maxSteam.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			activeSteam.Add(-1)
			term := q.Get("term")
			idx := strings.TrimPrefix(term, "Game ")
			body := fmt.Sprintf(`{"items":[{"type":"app","id":%s,"name":%q}]}`, idx, term)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/api/appdetails":
			id := q.Get("appids")
			body := fmt.Sprintf(`{%q:{"success":true,"data":{"steam_appid":%s,"type":"game","name":"Game %s"}}}`, id, id, id)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}

	offers := make([]Offer, 12)
	for i := range offers {
		offers[i] = Offer{Title: fmt.Sprintf("Game %d", i+100), OfferType: "BASE_GAME"}
	}
	matched := MatchSteam(context.Background(), steamClient, offers)
	if len(matched) != len(offers) {
		t.Fatalf("matched len=%d want %d", len(matched), len(offers))
	}
	for i, m := range matched {
		want := int64(i + 100)
		if m.AppID == nil || *m.AppID != want {
			t.Fatalf("matched[%d]=%+v want AppID %d", i, m, want)
		}
	}
	if maxSteam.Load() > 4 {
		t.Fatalf("MatchSteam concurrency exceeded 4: max=%d", maxSteam.Load())
	}

	var mu sync.Mutex
	activeNS := map[string]int{}
	maxNS := 0
	mobileClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		ns := ""
		if len(parts) >= 6 {
			ns = parts[4]
		}
		mu.Lock()
		activeNS[ns]++
		if len(activeNS) > maxNS {
			maxNS = len(activeNS)
		}
		mu.Unlock()
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		activeNS[ns]--
		if activeNS[ns] <= 0 {
			delete(activeNS, ns)
		}
		mu.Unlock()
		if ns == "ns-5" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(mobileClaimFixture(ns, "offer-5", "0", "2026-10-20")))}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}

	games := make([]Offer, 12)
	for i := range games {
		games[i] = Offer{Title: fmt.Sprintf("Mobile %d", i), Namespace: fmt.Sprintf("ns-%d", i)}
	}
	best, err := ResolveMobileFromPC(context.Background(), mobileClient, games)
	if err != nil || best == nil || best.Title == nil || *best.Title != "Mobile 5" {
		t.Fatalf("ResolveMobileFromPC=%+v err=%v", best, err)
	}
	if maxNS > 4 {
		t.Fatalf("ResolveMobileFromPC namespace concurrency exceeded 4: max=%d", maxNS)
	}
}
