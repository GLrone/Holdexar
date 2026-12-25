package htmlreport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/games"
	"holdexar/server-go/internal/htmlreport"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

func TestHTMLReportImportRoundTrip(t *testing.T) {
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
	_, err = srcDB.Exec(`INSERT INTO fx_rates(currency_code, rate_to_cny, fetched_at) VALUES ('USD', 7.12, '2026-12-24 10:00:00')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = srcDB.Exec(`INSERT INTO games(
		appid, name, name_cn, name_en, type, family_sharing, trading_cards,
		is_epic, is_hb, hl_flag, pp_flag, min_cny_fen, diff_fen, smart_score,
		is_adult, is_visual_novel, removed_strikes, positive_rate, positive_reviews, review_count,
		view_count, created_at, updated_at, is_imported, imported_source
	) VALUES (1245620, 'Elden Ring', '艾尔登法环', 'Elden Ring', 'GAME', 1, 1, 0, 0, 1, 0, 17800, 2000, 0.876543, 0, 0, 0, 9300, 9300, 10000, 0, '2026-12-24 10:00:00', '2026-12-24 10:00:00', 0, '')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = srcDB.Exec(`INSERT INTO game_tags(appid, tagid, weight) VALUES (1245620, 19, 10), (1245620, 21, 5)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = srcDB.Exec(`INSERT INTO game_current_prices(
		appid, region_code, currency, price, discount_percent, price_status,
		fail_count, cny_fen, attempt_outcome, updated_at
	) VALUES (1245620, 'CN', 'CNY', 19800, 30, 'ok', 0, 19800, 'success', '2026-12-24 10:00:00'),
	         (1245620, 'US', 'USD', 2500, 30, 'ok', 0, 17800, 'success', '2026-12-24 10:00:00')`)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := srcDB.Exec(`UPDATE crawl_regions SET enabled=1 WHERE LOWER(code)='us'`); err != nil {
		t.Fatal(err)
	}
	res, err := htmlreport.CreateIn(context.Background(), srcDB, srcDir, htmlreport.Options{Title: "RoundTrip"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}

	dstDir := t.TempDir()
	dstPath := filepath.Join(dstDir, "dst.db")
	dstDB, err := store.Open(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dstDB.Close()
	if err := store.InitializeFreshDatabase(context.Background(), dstDB); err != nil {
		t.Fatal(err)
	}
	// Enable US on dstDB so diff_fen includes the imported US lower price.
	if _, err := dstDB.Exec(`UPDATE crawl_regions SET enabled=1 WHERE LOWER(code)='us'`); err != nil {
		t.Fatal(err)
	}
	// Seed a fresher EUR rate to confirm INSERT OR IGNORE keeps existing rates while importing missing USD.
	if _, err := dstDB.Exec(`INSERT INTO fx_rates(currency_code, rate_to_cny, fetched_at) VALUES ('EUR', 8.01, '2026-12-24 11:00:00')`); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(dstDB, dstPath)
	mux := http.NewServeMux()
	games.Register(mux, dstDB, nil, games.Options{Writes: &games.WriteDeps{Gate: gate}})

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", res.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/games/import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("import html status=%d body=%s", rec.Code, rec.Body.String())
	}
	var imported struct {
		Format         string `json:"format"`
		Inserted       int    `json:"inserted"`
		PriceRows      int    `json:"priceRows"`
		RegionsMatched int    `json:"regionsMatched"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	if imported.Format != "html" || imported.Inserted != 1 || imported.PriceRows < 2 || imported.RegionsMatched < 2 {
		t.Fatalf("unexpected html import result: %+v", imported)
	}

	var score float64
	var posReviews, origPrice int64
	var tagCount int
	var usdRate, eurRate float64
	if err := dstDB.QueryRow(`SELECT smart_score, positive_reviews FROM games WHERE appid=1245620`).Scan(&score, &posReviews); err != nil {
		t.Fatal(err)
	}
	diff, rateBP, revs, hl, disc := int64(2000), int64(9300), int64(10000), int64(1), int64(30)
	wantScore := derived.SmartScore(&diff, &rateBP, &revs, &hl, &disc, nil, "艾尔登法环", "艾尔登法环", timeutil.Now())
	if diffAbs := score - wantScore; diffAbs > 0.002 || diffAbs < -0.002 {
		t.Fatalf("imported smart_score=%.6f, want ~%.6f", score, wantScore)
	}
	if posReviews != 9300 {
		t.Fatalf("imported positive_reviews=%d, want 9300", posReviews)
	}
	if err := dstDB.QueryRow(`SELECT COALESCE(original_price, 0) FROM game_current_prices WHERE appid=1245620 AND region_code='CN'`).Scan(&origPrice); err != nil || origPrice <= 19800 {
		t.Fatalf("CN original_price=%d err=%v, want > 19800", origPrice, err)
	}
	var usDiscount, usOrigPrice int64
	if err := dstDB.QueryRow(`SELECT discount_percent, COALESCE(original_price, 0) FROM game_current_prices WHERE appid=1245620 AND region_code='US'`).Scan(&usDiscount, &usOrigPrice); err != nil || usDiscount != 30 || usOrigPrice <= 2500 {
		t.Fatalf("US discount/original_price=%d/%d err=%v, want 30 and >2500", usDiscount, usOrigPrice, err)
	}
	if err := dstDB.QueryRow(`SELECT COUNT(*) FROM game_tags WHERE appid=1245620`).Scan(&tagCount); err != nil || tagCount != 2 {
		t.Fatalf("game_tags count=%d err=%v, want 2", tagCount, err)
	}
	if err := dstDB.QueryRow(`SELECT rate_to_cny FROM fx_rates WHERE currency_code='USD'`).Scan(&usdRate); err != nil || usdRate != 7.12 {
		t.Fatalf("imported USD fx_rate=%v err=%v, want 7.12", usdRate, err)
	}
	if err := dstDB.QueryRow(`SELECT rate_to_cny FROM fx_rates WHERE currency_code='EUR'`).Scan(&eurRate); err != nil || eurRate != 8.01 {
		t.Fatalf("existing EUR fx_rate overwritten=%v err=%v, want 8.01", eurRate, err)
	}

	// Verify imported games do not leak back out when exporting HTML reports.
	reexport, err := htmlreport.CreateIn(context.Background(), dstDB, dstDir, htmlreport.Options{Title: "Clean"})
	if err != nil {
		t.Fatal(err)
	}
	if reexport.GameCount != 0 {
		t.Fatalf("expected 0 games in re-export of imported-only DB, got %d", reexport.GameCount)
	}

	// Verify DELETE /api/v1/games/import also removes imported game_tags.
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v1/games/import", nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	if err := dstDB.QueryRow(`SELECT COUNT(*) FROM game_tags WHERE appid=1245620`).Scan(&tagCount); err != nil || tagCount != 0 {
		t.Fatalf("game_tags left after clear: count=%d err=%v", tagCount, err)
	}
}
