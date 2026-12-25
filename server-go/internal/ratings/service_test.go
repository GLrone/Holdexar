package ratings

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type fakeUpstream struct {
	mu          sync.Mutex
	details     map[int64]string
	detailsCode map[int64]int
	augmented   map[int64]string
	augCode     map[int64]int
	detailsHits map[int64]int
	augHits     map[int64]int
}

func newFakeUpstream() *fakeUpstream {
	return &fakeUpstream{
		details:     map[int64]string{},
		detailsCode: map[int64]int{},
		augmented:   map[int64]string{},
		augCode:     map[int64]int{},
		detailsHits: map[int64]int{},
		augHits:     map[int64]int{},
	}
}

func (f *fakeUpstream) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/appdetails", func(w http.ResponseWriter, r *http.Request) {
		appid, _ := strconv.ParseInt(r.URL.Query().Get("appids"), 10, 64)
		f.mu.Lock()
		f.detailsHits[appid]++
		body, ok := f.details[appid]
		code := f.detailsCode[appid]
		f.mu.Unlock()
		if code == 0 {
			code = http.StatusOK
		}
		if !ok {
			body = fmt.Sprintf(`{"%d":{"success":false}}`, appid)
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})
	mux.HandleFunc("/app/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		var appid int64
		if len(parts) >= 2 {
			appid, _ = strconv.ParseInt(parts[1], 10, 64)
		}
		f.mu.Lock()
		f.augHits[appid]++
		body, ok := f.augmented[appid]
		code := f.augCode[appid]
		f.mu.Unlock()
		if code == 0 {
			code = http.StatusOK
		}
		if !ok {
			body = `{"reviews":{"metauser":null,"opencritic":null}}`
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})
	return mux
}

func (f *fakeUpstream) setDetails(appid int64, body string) {
	f.mu.Lock()
	f.details[appid] = body
	f.mu.Unlock()
}

func (f *fakeUpstream) setDetailsCode(appid int64, code int) {
	f.mu.Lock()
	f.detailsCode[appid] = code
	f.mu.Unlock()
}

func (f *fakeUpstream) setAugmented(appid int64, body string) {
	f.mu.Lock()
	f.augmented[appid] = body
	f.mu.Unlock()
}

func (f *fakeUpstream) setAugCode(appid int64, code int) {
	f.mu.Lock()
	f.augCode[appid] = code
	f.mu.Unlock()
}

func fastClient(augmented bool) *steamhttp.Client {
	cfg := steamhttp.Config{
		Timeout:          2 * time.Second,
		MaxRetries:       1,
		BackoffOtherBase: time.Millisecond,
		Backoff429Base:   time.Millisecond,
		JitterMax:        -1,
		RateLimits:       crawler.NewExitRateLimits(nil, 2000, 300*time.Second, crawler.NewRateLimiter(2000, 300*time.Second)),
		Breakers:         crawler.NewExitBreakers(nil, crawler.NewBreaker429()),
	}
	if augmented {
		cfg.Phantom = noPhantom
	}
	return steamhttp.New(cfg)
}

func newRatingTestEnv(t *testing.T, upstream *fakeUpstream) (*sql.DB, *Service) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "holdexar.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(db, dbPath)
	srv := httptest.NewServer(upstream.handler())
	t.Cleanup(srv.Close)
	svc := NewService(db, gate)
	svc.Now = func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, timeutil.Beijing) }
	svc.DetailsURL = srv.URL + "/api/appdetails"
	svc.AugmentedURL = srv.URL
	svc.steamClient = fastClient(false)
	svc.augClient = fastClient(true)
	return db, svc
}

func insertGame(t *testing.T, db *sql.DB, appid int64, typ string, removedAt any) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,removed_at,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,updated_at)
 VALUES(?,?,?,?,0,0,0,0,0,0,0,0,0,0,0,0,0,'2026-12-01 00:00:00')`,
		appid, fmt.Sprintf("Game %d", appid), typ, removedAt); err != nil {
		t.Fatal(err)
	}
}

func insertCycle(t *testing.T, db *sql.DB, id int64, expected any) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO price_cycles(id,kind,status,scope,expected_json) VALUES(?,'scheduled','completed','pool',?)`, id, expected); err != nil {
		t.Fatal(err)
	}
}

type ratingRow struct {
	mcScore   sql.NullInt64
	mcURL     sql.NullString
	muScore   sql.NullInt64
	muVerdict sql.NullString
	muURL     sql.NullString
	ocScore   sql.NullInt64
	ocVerdict sql.NullString
	ocURL     sql.NullString
	updated   sql.NullString
}

func readRating(t *testing.T, db *sql.DB, appid int64) ratingRow {
	t.Helper()
	var row ratingRow
	if err := db.QueryRow(`SELECT metacritic_score,metacritic_url,metacritic_user_score,metacritic_user_verdict,metacritic_user_url,opencritic_score,opencritic_verdict,opencritic_url,CAST(ratings_updated_at AS TEXT) FROM games WHERE appid=?`, appid).Scan(
		&row.mcScore, &row.mcURL, &row.muScore, &row.muVerdict, &row.muURL, &row.ocScore, &row.ocVerdict, &row.ocURL, &row.updated); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestRefreshCycleWritesAndClearsScores(t *testing.T) {
	ctx := context.Background()
	upstream := newFakeUpstream()
	upstream.setDetails(641990, `{"641990":{"success":true,"data":{"metacritic":{"score":75,"url":"https://www.metacritic.com/game/pc/the-escapists-2?ftag=MCD-06-10aaa1f"}}}}`)
	upstream.setAugmented(641990, `{"family_sharing":true,"reviews":{"metauser":{"score":72,"verdict":"Mixed or average","url":"https://metacritic.com/game/the-escapists-2/user-reviews/?platform=pc"},"opencritic":{"score":75,"verdict":"Strong","url":"https://opencritic.com/game/4619/the-escapists-2"}}}`)
	upstream.setDetails(10, `{"10":{"success":true,"data":[]}}`)
	upstream.setAugmented(10, `{"family_sharing":true,"reviews":{"metauser":{"score":80,"verdict":"Generally favorable","url":"https://metacritic.com/game/counter-strike/user-reviews/?platform=pc"},"opencritic":null}}`)
	upstream.setDetails(730, `{"730":{"success":true,"data":[]}}`)
	upstream.setDetails(440, `{"440":{"success":true,"data":{"metacritic":{"score":0,"url":"https://www.metacritic.com/game/pc/empty"}}}}`)
	upstream.setDetails(999, `{"999":{"success":false}}`)

	db, svc := newRatingTestEnv(t, upstream)
	for _, id := range []int64{641990, 10, 730, 440, 999, 777, 666} {
		insertGame(t, db, id, "GAME", nil)
	}
	insertGame(t, db, 888, "DLC", nil)
	if _, err := db.Exec(`UPDATE games SET removed_at='2026-12-01 00:00:00' WHERE appid=777`); err != nil {
		t.Fatal(err)
	}
	// 730 预置旧分，验证本轮无分时清空；999 预置旧媒体分，验证 success:false 时保留；666 近期刷新过，不应入选。
	if _, err := db.Exec(`UPDATE games SET metacritic_score=60,metacritic_url='https://old',metacritic_user_score=40,opencritic_score=50,opencritic_verdict='Fair',opencritic_url='https://old/oc',ratings_updated_at='2026-01-01 00:00:00.000000' WHERE appid=730`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE games SET metacritic_score=33,metacritic_url='https://keep' WHERE appid=999`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE games SET ratings_updated_at='2026-12-17 12:00:00.000000' WHERE appid=666`); err != nil {
		t.Fatal(err)
	}
	insertCycle(t, db, 1, `{"appids":[641990,10,730,440,999,888,777,666],"regions":["cn"]}`)

	summary, err := svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.CycleID != 1 || summary.Selected != 5 || summary.Checked != 5 || summary.Partial != 0 || summary.Failed != 0 || summary.Skipped != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	const stamp = "2026-12-18 12:00:00.000000"

	row := readRating(t, db, 641990)
	if !row.mcScore.Valid || row.mcScore.Int64 != 75 || row.mcURL.String != "https://www.metacritic.com/game/pc/the-escapists-2?ftag=MCD-06-10aaa1f" {
		t.Fatalf("641990 metacritic = %+v", row)
	}
	if row.muScore.Int64 != 72 || row.muVerdict.String != "Mixed or average" || row.muURL.String == "" {
		t.Fatalf("641990 metauser = %+v", row)
	}
	if row.ocScore.Int64 != 75 || row.ocVerdict.String != "Strong" || row.ocURL.String != "https://opencritic.com/game/4619/the-escapists-2" {
		t.Fatalf("641990 opencritic = %+v", row)
	}
	if row.updated.String != stamp {
		t.Fatalf("641990 updated_at = %q", row.updated.String)
	}

	row = readRating(t, db, 730)
	if row.mcScore.Valid || row.mcURL.Valid || row.muScore.Valid || row.ocScore.Valid || row.ocVerdict.Valid || row.ocURL.Valid {
		t.Fatalf("730 should clear scores: %+v", row)
	}
	if row.updated.String != stamp {
		t.Fatalf("730 updated_at = %q", row.updated.String)
	}

	row = readRating(t, db, 10)
	if row.mcScore.Valid || !row.muScore.Valid || row.muScore.Int64 != 80 || row.muVerdict.String != "Generally favorable" || row.ocScore.Valid {
		t.Fatalf("10 ratings = %+v", row)
	}
	if row.updated.String != stamp {
		t.Fatalf("10 updated_at = %q", row.updated.String)
	}

	row = readRating(t, db, 440)
	if !row.mcScore.Valid || row.mcScore.Int64 != 0 || row.mcURL.String != "https://www.metacritic.com/game/pc/empty" {
		t.Fatalf("440 score 0 should be kept: %+v", row)
	}

	row = readRating(t, db, 999)
	if !row.mcScore.Valid || row.mcScore.Int64 != 33 || row.mcURL.String != "https://keep" {
		t.Fatalf("999 success:false must keep old metacritic: %+v", row)
	}
	if row.muScore.Valid || row.ocScore.Valid || row.updated.String != stamp {
		t.Fatalf("999 other fields = %+v", row)
	}

	for _, id := range []int64{666, 777, 888} {
		row = readRating(t, db, id)
		if row.mcScore.Valid || row.muScore.Valid || row.ocScore.Valid {
			t.Fatalf("%d should not be touched: %+v", id, row)
		}
	}
	if row := readRating(t, db, 666); row.updated.String != "2026-12-17 12:00:00.000000" {
		t.Fatalf("666 updated_at changed: %q", row.updated.String)
	}
	upstream.mu.Lock()
	for _, id := range []int64{888, 777, 666} {
		if upstream.detailsHits[id] != 0 || upstream.augHits[id] != 0 {
			t.Fatalf("%d should not be requested", id)
		}
	}
	upstream.mu.Unlock()

	summary, err = svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 0 {
		t.Fatalf("second run should select nothing, got %+v", summary)
	}
}

func TestRefreshCyclePartialKeepsTimestampAndRetries(t *testing.T) {
	ctx := context.Background()
	upstream := newFakeUpstream()
	upstream.setDetails(555, `{"555":{"success":true,"data":{"metacritic":{"score":88,"url":"https://mc/new"}}}}`)
	upstream.setAugCode(555, http.StatusInternalServerError)
	db, svc := newRatingTestEnv(t, upstream)
	insertGame(t, db, 555, "GAME", nil)
	if _, err := db.Exec(`UPDATE games SET metacritic_score=60,metacritic_url='https://mc/old',metacritic_user_score=50,metacritic_user_verdict='Mixed',opencritic_score=55,opencritic_verdict='Fair',opencritic_url='https://oc/old',ratings_updated_at='2026-01-01 00:00:00.000000' WHERE appid=555`); err != nil {
		t.Fatal(err)
	}
	insertCycle(t, db, 1, `{"appids":[555]}`)
	summary, err := svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 1 || summary.Partial != 1 || summary.Checked != 0 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	row := readRating(t, db, 555)
	if !row.mcScore.Valid || row.mcScore.Int64 != 88 || row.mcURL.String != "https://mc/new" {
		t.Fatalf("metacritic should update from answered source: %+v", row)
	}
	if row.ocScore.Int64 != 55 || row.ocVerdict.String != "Fair" || row.muScore.Int64 != 50 {
		t.Fatalf("augmented fields must stay: %+v", row)
	}
	if row.updated.String != "2026-01-01 00:00:00.000000" {
		t.Fatalf("timestamp must not advance on partial: %q", row.updated.String)
	}

	upstream.setAugCode(555, http.StatusOK)
	upstream.setAugmented(555, `{"reviews":{"metauser":{"score":61,"verdict":"Mixed or average","url":"https://mc/user"},"opencritic":null}}`)
	summary, err = svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 1 || summary.Checked != 1 {
		t.Fatalf("stale game should be retried: %+v", summary)
	}
	row = readRating(t, db, 555)
	if row.mcScore.Int64 != 88 || row.muScore.Int64 != 61 || row.ocScore.Valid {
		t.Fatalf("retry result = %+v", row)
	}
	if row.updated.String != "2026-12-18 12:00:00.000000" {
		t.Fatalf("timestamp should advance: %q", row.updated.String)
	}
}

func TestRefreshCycleFailureDoesNotMarkChecked(t *testing.T) {
	ctx := context.Background()
	upstream := newFakeUpstream()
	upstream.setDetailsCode(444, http.StatusInternalServerError)
	upstream.setAugCode(444, http.StatusInternalServerError)
	db, svc := newRatingTestEnv(t, upstream)
	insertGame(t, db, 444, "GAME", nil)
	insertCycle(t, db, 1, `{"appids":[444]}`)
	summary, err := svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 1 || summary.Failed != 1 || summary.Checked != 0 || summary.Partial != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	row := readRating(t, db, 444)
	if row.updated.Valid || row.mcScore.Valid || row.muScore.Valid || row.ocScore.Valid {
		t.Fatalf("failed fetch must not write: %+v", row)
	}
	summary, err = svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 1 {
		t.Fatalf("failed game should remain a candidate: %+v", summary)
	}
}

func TestRefreshCycleCandidatesPriorityAndLimit(t *testing.T) {
	ctx := context.Background()
	upstream := newFakeUpstream()
	db, svc := newRatingTestEnv(t, upstream)
	svc.PerCycle = 3
	for _, id := range []int64{10, 20, 30, 40, 50} {
		insertGame(t, db, id, "GAME", nil)
	}
	if _, err := db.Exec(`UPDATE games SET ratings_updated_at='2026-12-18 11:00:00.000000' WHERE appid=10`); err != nil {
		t.Fatal(err)
	}
	// 20 未刷新，50 很久以前刷新，30 未刷新（不在本轮周期），40 更早但也在本轮周期之后。
	if _, err := db.Exec(`UPDATE games SET ratings_updated_at='2026-01-01 00:00:00.000000' WHERE appid IN (50,40)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE games SET ratings_updated_at='2025-12-01 00:00:00.000000' WHERE appid=40`); err != nil {
		t.Fatal(err)
	}
	insertCycle(t, db, 1, `{"appids":[50,10,20]}`)
	summary, err := svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 3 || summary.Checked != 3 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	upstream.mu.Lock()
	if upstream.detailsHits[20] != 1 || upstream.augHits[20] != 1 {
		upstream.mu.Unlock()
		t.Fatal("never-refreshed cycle game must be selected first")
	}
	if upstream.detailsHits[50] != 1 || upstream.detailsHits[30] != 1 {
		upstream.mu.Unlock()
		t.Fatalf("cycle game first then global backfill: %v", upstream.detailsHits)
	}
	if upstream.detailsHits[40] != 0 || upstream.detailsHits[10] != 0 {
		upstream.mu.Unlock()
		t.Fatalf("non-selected games fetched: %v", upstream.detailsHits)
	}
	upstream.mu.Unlock()
	if row := readRating(t, db, 40); row.updated.String != "2025-12-01 00:00:00.000000" {
		t.Fatalf("40 should not be selected within limit: %+v", row)
	}
	if row := readRating(t, db, 30); row.updated.String != "2026-12-18 12:00:00.000000" {
		t.Fatalf("30 should be backfilled: %+v", row)
	}

	// 周期无目标时以全库最久未刷新补足。
	insertCycle(t, db, 2, nil)
	svc.PerCycle = 10
	summary, err = svc.RefreshCycle(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 1 || summary.Checked != 1 {
		t.Fatalf("global backfill summary = %+v", summary)
	}
	upstream.mu.Lock()
	if upstream.detailsHits[40] != 1 || upstream.detailsHits[10] != 0 {
		upstream.mu.Unlock()
		t.Fatalf("global backfill should pick stale games only: %v", upstream.detailsHits)
	}
	upstream.mu.Unlock()
}

func TestRefreshCycleCandidatesIgnoreInvalidExpectedJSON(t *testing.T) {
	ctx := context.Background()
	upstream := newFakeUpstream()
	db, svc := newRatingTestEnv(t, upstream)
	insertGame(t, db, 70, "GAME", nil)
	insertCycle(t, db, 1, `{"appids":"not-an-array"}`)
	summary, err := svc.RefreshCycle(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 1 {
		t.Fatalf("expected global fallback, got %+v", summary)
	}
}

func TestCustomRatingSchedule(t *testing.T) {
	db, svc := newRatingTestEnv(t, newFakeUpstream())
	insertGame(t, db, 1, "GAME", nil)
	for _, tc := range []struct {
		raw   string
		count int
	}{
		{`{"ratingAuto":false}`, 0}, {`{"ratingEmptyDays":1}`, 1}, {`{"ratingEmptyDays":90}`, 0},
	} {
		if _, err := db.Exec("UPDATE games SET ratings_updated_at=?", svc.now().AddDate(0, 0, -3).Format(time.DateOnly)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT OR REPLACE INTO app_settings(key,value_json,updated_at) VALUES('discovery.config',?,CURRENT_TIMESTAMP)", tc.raw); err != nil {
			t.Fatal(err)
		}
		if ids, err := svc.candidates(t.Context(), 1, svc.now()); err != nil || len(ids) != tc.count {
			t.Fatalf("%s: %v %v", tc.raw, ids, err)
		}
	}
}

func TestParallelSourcesAndUnseenBeforeStale(t *testing.T) {
	db, svc := newRatingTestEnv(t, newFakeUpstream())
	for id := int64(1); id <= 125; id++ {
		insertGame(t, db, id, "GAME", nil)
	}
	if _, err := db.Exec(`UPDATE games SET ratings_updated_at='2024-01-01',metacritic_score=70 WHERE appid=1;
 UPDATE games SET ratings_updated_at='2026-12-05',release_date='2017-01-01',opencritic_score=80 WHERE appid=2;
 UPDATE games SET ratings_updated_at='2026-11-01' WHERE appid=3;
 INSERT INTO catalog_removals(appid,reason) VALUES(4,'manual')`); err != nil {
		t.Fatal(err)
	}
	insertCycle(t, db, 1, `{"appids":[1,5]}`)
	ids, e := svc.candidates(t.Context(), 1, svc.now())
	if e != nil || len(ids) != 122 || ids[0] != 5 || ids[len(ids)-1] != 1 {
		t.Fatalf("order %v %v", ids, e)
	}
	var mu sync.Mutex
	var inFlight, peak, steam, aug int
	ready := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		media := r.URL.Path == "/api/appdetails"
		mu.Lock()
		if media {
			steam++
		} else {
			aug++
		}
		inFlight++
		if inFlight > peak {
			peak = inFlight
		}
		if peak >= crawler.MaxWorkers && steam > 0 && aug > 0 {
			once.Do(func() { close(ready) })
		}
		mu.Unlock()
		defer func() { mu.Lock(); inFlight--; mu.Unlock() }()
		select {
		case <-ready:
		case <-r.Context().Done():
			return
		}
		if media {
			fmt.Fprintf(w, `{"%s":{"success":true,"data":{"metacritic":{"score":86}}}}`, r.URL.Query().Get("appids"))
		} else {
			fmt.Fprint(w, `{"reviews":{"opencritic":{"score":88}}}`)
		}
	}))
	defer server.Close()
	svc.DetailsURL = server.URL + "/api/appdetails"
	svc.AugmentedURL = server.URL
	summary, err := svc.RefreshCycle(t.Context(), 1)
	mu.Lock()
	defer mu.Unlock()
	if err != nil || summary.Checked != 122 || peak != crawler.MaxWorkers || steam != 122 || aug != 122 {
		t.Fatalf("summary=%+v peak=%d steam=%d aug=%d err=%v", summary, peak, steam, aug, err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM games WHERE metacritic_score=86 AND opencritic_score=88 AND ratings_updated_at IS NOT NULL").Scan(&n); err != nil || n != 122 {
		t.Fatalf("saved=%d %v", n, err)
	}
	t.Logf("peak=%d checked=%d requests=%d", peak, n, steam+aug)
}

func TestBackfillSingleFlightCancelAndResume(t *testing.T) {
	upstream := newFakeUpstream()
	db, svc := newRatingTestEnv(t, upstream)
	insertGame(t, db, 44, "GAME", nil)
	initial := svc.AugmentedURL
	entered := make(chan struct{})
	var once sync.Once
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-r.Context().Done()
	}))
	defer slow.Close()
	svc.AugmentedURL = slow.URL
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc.Start(ctx, 0)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("automatic backfill did not start")
	}
	if result, err := svc.RefreshCycle(ctx, 1); err != nil || result.Selected != 0 {
		t.Fatalf("duplicate cycle %+v %v", result, err)
	}
	cancel()
	stop, done := context.WithTimeout(t.Context(), 3*time.Second)
	defer done()
	if err := svc.Close(stop); err != nil {
		t.Fatal(err)
	}
	if readRating(t, db, 44).updated.Valid {
		t.Fatal("cancelled work advanced timestamp")
	}
	svc.AugmentedURL = initial
	svc.Start(t.Context(), 2)
	if err := svc.Close(stop); err != nil {
		t.Fatal(err)
	}
	if !readRating(t, db, 44).updated.Valid {
		t.Fatal("unfinished game did not resume")
	}
}

func TestRefreshCycleSkipsOnNetworkBlockedAndCrawlerBusy(t *testing.T) {
	upstream := newFakeUpstream()
	db, svc := newRatingTestEnv(t, upstream)
	insertGame(t, db, 10, "GAME", nil)

	svc.NetworkBlocked = func(context.Context) bool { return true }
	res, err := svc.RefreshCycle(t.Context(), 0)
	if err != nil || res.Selected != 0 || len(upstream.detailsHits) != 0 {
		t.Fatalf("expected skip when network blocked: %+v err=%v hits=%d", res, err, len(upstream.detailsHits))
	}

	svc.NetworkBlocked = nil
	if err := occupancy.BeginCrawl("test-ratings-yield"); err != nil {
		t.Fatal(err)
	}
	res, err = svc.RefreshCycle(t.Context(), 0)
	occupancy.EndCrawl()
	if err != nil || res.Selected != 0 || len(upstream.detailsHits) != 0 {
		t.Fatalf("expected yield when crawler busy: %+v err=%v hits=%d", res, err, len(upstream.detailsHits))
	}
}

func TestRefreshCycleStopsAfterConsecutiveFailedBatches(t *testing.T) {
	upstream := newFakeUpstream()
	db, svc := newRatingTestEnv(t, upstream)
	total := flushEvery*3 + 5
	for i := 1; i <= total; i++ {
		id := int64(1000 + i)
		insertGame(t, db, id, "GAME", nil)
		upstream.detailsCode[id] = http.StatusBadGateway
		upstream.augCode[id] = http.StatusBadGateway
	}
	res, err := svc.RefreshCycle(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	want := flushEvery * maxConsecutiveFailBatch
	if res.Failed != want || res.Checked != 0 || res.Partial != 0 || res.Skipped != total-want {
		t.Fatalf("expected stop after %d failures, got %+v", want, res)
	}
}
