package games_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/crawl"
	"holdexar/server-go/internal/discovery"
	"holdexar/server-go/internal/games"
	"holdexar/server-go/internal/ratings"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/xlsxreport"
)

func newImportTestEnv(t *testing.T) (*sql.DB, *store.WriteGate, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(db, dbPath)
	mux := http.NewServeMux()
	games.Register(mux, db, nil, games.Options{
		Writes: &games.WriteDeps{Gate: gate},
	})
	return db, gate, mux
}

func seedLiveGame(t *testing.T, db *sql.DB, appid int64, name string, cnFen, usFen int64) {
	t.Helper()
	now := "2026-12-24 12:00:00"
	_, err := db.Exec(`INSERT INTO games(
		appid, name, name_cn, name_en, type, family_sharing, trading_cards,
		is_epic, is_hb, hl_flag, pp_flag, min_cny_fen, diff_fen,
		is_adult, is_visual_novel, removed_strikes, positive_rate, positive_reviews, review_count,
		view_count, created_at, updated_at, is_imported, imported_source
	) VALUES (?, ?, ?, ?, 'GAME', 0, 0, 0, 0, 0, 0, ?, ?, 0, 0, 0, 9200, 920, 1000, 0, ?, ?, 0, '')`,
		appid, name, name, name, min(cnFen, usFen), max(int64(0), cnFen-usFen), now, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		cc, cur string
		fen     int64
	}{
		{"CN", "CNY", cnFen},
		{"US", "USD", usFen},
	} {
		_, err = db.Exec(`INSERT INTO game_current_prices(
			appid, region_code, currency, price, discount_percent, price_status,
			fail_count, cny_fen, attempt_outcome, updated_at
		) VALUES (?, ?, ?, ?, 20, 'ok', 0, ?, 'success', ?)`,
			appid, p.cc, p.cur, p.fen, p.fen, now)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func uploadImport(t *testing.T, mux *http.ServeMux, filename string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/games/import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestImportXLSXRoundTripSkipUpdateIsolationAndClear(t *testing.T) {
	// 1. Generate a real .xlsx from source DB using xlsxreport.CreateIn.
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "src.db")
	srcDB, err := store.Open(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer srcDB.Close()
	if err := store.InitializeFreshDatabase(context.Background(), srcDB); err != nil {
		t.Fatal(err)
	}
	seedLiveGame(t, srcDB, 620, "Portal 2", 4200, 3500)
	seedLiveGame(t, srcDB, 1091500, "Cyberpunk 2077", 14900, 12000)

	exported, err := xlsxreport.CreateIn(context.Background(), srcDB, srcDir, xlsxreport.Options{FileName: "export-test"})
	if err != nil {
		t.Fatal(err)
	}
	xlsxBytes, err := os.ReadFile(exported.Path)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Import into target DB where 620 already exists as a live game (must be skipped!).
	db, gate, mux := newImportTestEnv(t)
	seedLiveGame(t, db, 620, "Live Portal 2", 9900, 9900)

	rec := uploadImport(t, mux, "nested/path/prices.xlsx", xlsxBytes)
	if rec.Code != http.StatusOK {
		t.Fatalf("import xlsx status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res struct {
		Source          string `json:"source"`
		Format          string `json:"format"`
		TotalParsed     int    `json:"totalParsed"`
		Inserted        int    `json:"inserted"`
		Updated         int    `json:"updated"`
		SkippedExisting int    `json:"skippedExisting"`
		PriceRows       int    `json:"priceRows"`
		RegionsMatched  int    `json:"regionsMatched"`
		Warning         string `json:"warning"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Source != "prices.xlsx" || res.Format != "xlsx" || res.TotalParsed != 2 || res.Inserted != 1 || res.SkippedExisting != 1 || res.RegionsMatched < 2 || res.Warning == "" {
		t.Fatalf("unexpected import result: %+v", res)
	}

	// Verify live game 620 was untouched.
	var liveName string
	var liveImp int
	if err := db.QueryRow(`SELECT name, is_imported FROM games WHERE appid=620`).Scan(&liveName, &liveImp); err != nil || liveName != "Live Portal 2" || liveImp != 0 {
		t.Fatalf("live game overwritten: name=%q imp=%d err=%v", liveName, liveImp, err)
	}

	// Verify list & detail expose isImported/importedSource only on imported game.
	detailRec := httptest.NewRecorder()
	mux.ServeHTTP(detailRec, httptest.NewRequest(http.MethodGet, "/api/v1/games/1091500", nil))
	if detailRec.Code != http.StatusOK {
		t.Fatalf("detail 1091500 status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail["isImported"] != true || detail["importedSource"] != "prices.xlsx" {
		t.Fatalf("expected imported metadata on detail: %#v", detail)
	}
	liveDetailRec := httptest.NewRecorder()
	mux.ServeHTTP(liveDetailRec, httptest.NewRequest(http.MethodGet, "/api/v1/games/620", nil))
	var liveDetail map[string]any
	_ = json.Unmarshal(liveDetailRec.Body.Bytes(), &liveDetail)
	if _, has := liveDetail["isImported"]; has {
		t.Fatalf("live game must not expose isImported: %#v", liveDetail["isImported"])
	}

	// Re-importing the same xlsx updates imported game 1091500 and still skips live 620.
	rec2 := uploadImport(t, mux, "prices-v2.xlsx", xlsxBytes)
	if rec2.Code != http.StatusOK {
		t.Fatalf("re-import status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var res2 struct {
		Inserted        int `json:"inserted"`
		Updated         int `json:"updated"`
		SkippedExisting int `json:"skippedExisting"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &res2)
	if res2.Inserted != 0 || res2.Updated != 1 || res2.SkippedExisting != 1 {
		t.Fatalf("unexpected re-import result: %+v", res2)
	}

	// Verify strict isolation across crawl.Planner, discovery.Stats, and ratings.
	planner := &crawl.Planner{DB: db, Gate: gate}
	for _, scope := range []string{"catalog", "pool"} {
		ids, err := planner.ResolveScope(context.Background(), scope, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if id == 1091500 {
				t.Fatalf("imported game 1091500 leaked into crawl scope %s", scope)
			}
		}
	}
	missing, err := planner.Missing(context.Background(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, batch := range missing {
		for _, id := range batch.AppIDs {
			if id == 1091500 {
				t.Fatalf("imported game 1091500 leaked into planner.Missing")
			}
		}
	}
	discSvc := discovery.New(db, gate, discovery.Options{})
	stats, err := discSvc.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.RatingTotal != 1 {
		t.Fatalf("discovery stats RatingTotal=%d, want 1 (live game only)", stats.RatingTotal)
	}
	ratingSvc := ratings.NewService(db, gate)
	// Confirm imported game 1091500 is never picked by ratings (no external call needed because Budget/URL unused if 0 candidates).
	// Mark live game 620 as recently rated so only an imported leak could yield a candidate.
	if _, err := db.Exec(`UPDATE games SET ratings_updated_at='2026-12-24 12:00:00', metacritic_score=95 WHERE appid=620`); err != nil {
		t.Fatal(err)
	}
	summary, err := ratingSvc.RefreshCycle(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Selected != 0 {
		t.Fatalf("ratings selected %d games (imported game leaked!)", summary.Selected)
	}

	// Verify GET /api/v1/games/import/status.
	statusRec := httptest.NewRecorder()
	mux.ServeHTTP(statusRec, httptest.NewRequest(http.MethodGet, "/api/v1/games/import/status", nil))
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status struct {
		Count   int `json:"count"`
		Sources []struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Count != 1 || len(status.Sources) != 1 || status.Sources[0].Name != "prices-v2.xlsx" {
		t.Fatalf("unexpected status: %+v", status)
	}

	// Verify DELETE /api/v1/games/import removes only imported rows.
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v1/games/import", nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	var del struct {
		Deleted int `json:"deleted"`
	}
	_ = json.Unmarshal(delRec.Body.Bytes(), &del)
	if del.Deleted != 1 {
		t.Fatalf("deleted=%d, want 1", del.Deleted)
	}
	var remainingLive, remainingImpPrices int
	_ = db.QueryRow(`SELECT COUNT(*) FROM games WHERE appid=620`).Scan(&remainingLive)
	_ = db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=1091500`).Scan(&remainingImpPrices)
	if remainingLive != 1 || remainingImpPrices != 0 {
		t.Fatalf("after clear: remainingLive=%d remainingImpPrices=%d", remainingLive, remainingImpPrices)
	}
}

func TestImportFillsEmptyCatalogSkeletonAndPreservesOnClear(t *testing.T) {
	db, _, mux := newImportTestEnv(t)
	now := "2026-12-25 08:00:00"
	// Seed an empty mini_seed-style catalog skeleton (is_imported=0, no price rows, review_count=0).
	if _, err := db.Exec(`INSERT INTO games(
		appid, name, name_cn, name_en, type, family_sharing, trading_cards,
		is_epic, is_hb, hl_flag, pp_flag, min_cny_fen, diff_fen, smart_score,
		is_adult, is_visual_novel, removed_strikes, positive_rate, positive_reviews, review_count,
		view_count, created_at, updated_at, is_imported, imported_source
	) VALUES (1593500, 'God of War', '战神', 'God of War', 'GAME', 0, 0, 0, 0, 0, 0, NULL, 0, 0.343, 0, 0, 0, NULL, 0, 0, 0, ?, ?, 0, '')`, now, now); err != nil {
		t.Fatal(err)
	}
	// Seed a live fetched game that must stay untouched.
	seedLiveGame(t, db, 620, "Live Portal 2", 9900, 9900)

	html := `<html><script id="holdexar-report-data" type="application/json">{
		"regions":[{"c":"cn","n":"中国","u":"CNY"},{"c":"ua","n":"乌克兰","u":"UAH"}],
		"games":[
			{"id":1593500,"n":"战神","ne":"God of War","r":95,"rc":132658,"d":60,"hl":2,"p":{"cn":[13800,"¥138.00",0,1,13800],"ua":[7125,"480.00 ₴",0,1,48000]}},
			{"id":620,"n":"Other Portal 2","r":99,"rc":999999,"d":90,"hl":1,"p":{"cn":[100,"¥1.00",0,2,100]}}
		]
	}</script></html>`
	rec := uploadImport(t, mux, "report.html", []byte(html))
	if rec.Code != http.StatusOK {
		t.Fatalf("import status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res struct {
		Updated         int `json:"updated"`
		SkippedExisting int `json:"skippedExisting"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Updated != 1 || res.SkippedExisting != 1 {
		t.Fatalf("expected skeleton updated & live skipped, got %+v", res)
	}

	var isImp, rev, diff int64
	var score float64
	var src string
	if err := db.QueryRow(`SELECT COALESCE(is_imported,0), review_count, diff_fen, smart_score, COALESCE(imported_source,'') FROM games WHERE appid=1593500`).Scan(&isImp, &rev, &diff, &score, &src); err != nil {
		t.Fatal(err)
	}
	if isImp != 0 || rev != 132658 || diff != 6675 || score < 0.88 || src != "report.html" {
		t.Fatalf("skeleton not backfilled correctly: isImp=%d rev=%d diff=%d score=%.4f src=%q", isImp, rev, diff, score, src)
	}
	var liveName string
	if err := db.QueryRow(`SELECT name FROM games WHERE appid=620`).Scan(&liveName); err != nil || liveName != "Live Portal 2" {
		t.Fatalf("live game modified: %q err=%v", liveName, err)
	}

	// Clearing imported data removes imported prices and resets skeleton metadata WITHOUT deleting the catalog row.
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v1/games/import", nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("clear status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	var stillExists, impPrices int
	if err := db.QueryRow(`SELECT COUNT(*), MAX(review_count) FROM games WHERE appid=1593500`).Scan(&stillExists, &rev); err != nil || stillExists != 1 || rev != 0 {
		t.Fatalf("skeleton deleted or not reset: exists=%d rev=%d err=%v", stillExists, rev, err)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=1593500`).Scan(&impPrices)
	if impPrices != 0 {
		t.Fatalf("imported prices left on skeleton after clear: %d", impPrices)
	}
}

func TestImportValidationErrors(t *testing.T) {
	_, _, mux := newImportTestEnv(t)
	cases := []struct {
		name string
		data []byte
	}{
		{"bad.txt", []byte("hello")},
		{"empty.html", []byte("")},
		{"no-marker.html", []byte("<html><body>plain</body></html>")},
		{"bad-json.html", []byte(`<script id="holdexar-report-data" type="application/json">{bad</script>`)},
		{"corrupt.xlsx", []byte("not a zip")},
	}
	for _, tc := range cases {
		rec := uploadImport(t, mux, tc.name, tc.data)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got status %d (%s), want 400", tc.name, rec.Code, rec.Body.String())
		}
	}
}
