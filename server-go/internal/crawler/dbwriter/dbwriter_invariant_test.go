package dbwriter

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func openFreshInvariantDB(t *testing.T) (*sql.DB, *store.WriteGate, *Writer) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "dbwriter_invariant.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatalf("InitializeFreshDatabase failed: %v", err)
	}
	wdb, err := store.OpenWrite(dbPath)
	if err != nil {
		t.Fatalf("store.OpenWrite failed: %v", err)
	}
	t.Cleanup(func() { wdb.Close() })
	gate := store.NewWriteGate(wdb, dbPath)
	t.Cleanup(func() { gate.Close() })
	w := NewWriter(db, gate)
	w.Now = func() time.Time { return time.Date(2026, 6, 1, 12, 0, 0, 0, beijingFixedZone) }
	w.FxRates = map[string]float64{"CNY": 1.0, "USD": 7.0}
	return db, gate, w
}

func TestInvariant_CommunityConfirmedSubLocksEditionAndPreservesDecisionA2(t *testing.T) {
	db, _, w := openFreshInvariantDB(t)
	ctx := context.Background()

	if _, err := db.Exec(`INSERT INTO games (appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES (872410, 'TestGame', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO game_sub_catalog (appid, sub_id, edition_key, edition_label, is_gold, is_bundle, is_upgrade)
		VALUES (872410, 2002, 'gold', 'Gold Edition', 1, 1, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO game_price_history
		(appid, region_code, currency, price, discount_percent, sub_id, is_gold, version_suffix, is_bundle, price_status, cny_fen, snapshot_at, source, product_unknown)
		VALUES (872410, 'CN', 'CNY', 19900, 0, 1001, 0, NULL, 0, 'ok', 19900, '2026-05-01 10:00:00', 'steam', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO game_current_prices
		(appid, region_code, currency, price, original_price, discount_percent, sub_id, price_status, fail_count, cny_fen, attempt_outcome, steam_answer, last_success_at, updated_at)
		VALUES (872410, 'CN', 'CNY', 19900, 19900, 0, 1001, 'ok', 0, 19900, 'success', 'ok', '2026-05-01 10:00:00', '2026-05-01 10:00:00')`); err != nil {
		t.Fatal(err)
	}

	price := int64(500)
	cny := int64(500)
	subConfirmed := int64(2002)
	subUnseeded := int64(999999)
	obs := []CommunityObservation{
		{
			SnapshotAt:     time.Date(2026, 4, 1, 8, 0, 0, 0, beijingFixedZone),
			SubID:          &subConfirmed,
			PriceMinor:     &price,
			Currency:       "CNY",
			CnyFen:         &cny,
			IsGold:         false,
			ProductUnknown: false,
			Source:         "community",
		},
		{
			SnapshotAt:     time.Date(2026, 4, 2, 8, 0, 0, 0, beijingFixedZone),
			SubID:          &subUnseeded,
			PriceMinor:     &price,
			Currency:       "CNY",
			CnyFen:         &cny,
			ProductUnknown: false,
			Source:         "community",
		},
	}
	n, err := w.MergeCommunityHistory(ctx, 872410, "CN", obs)
	if err != nil || n != 2 {
		t.Fatalf("MergeCommunityHistory = (%d, %v)", n, err)
	}

	var suffix sql.NullString
	var isGold, isBundle, prodUnknown int
	if err := db.QueryRow(`SELECT version_suffix, is_gold, is_bundle, product_unknown FROM game_price_history WHERE appid=872410 AND sub_id=2002`).Scan(&suffix, &isGold, &isBundle, &prodUnknown); err != nil {
		t.Fatal(err)
	}
	if !suffix.Valid || suffix.String != "Gold Edition" || isGold != 1 || isBundle != 1 || prodUnknown != 0 {
		t.Fatalf("expected catalog-locked metadata (Gold Edition, gold=1, bundle=1, unknown=0), got suffix=%v gold=%d bundle=%d unknown=%d", suffix, isGold, isBundle, prodUnknown)
	}

	if err := db.QueryRow(`SELECT product_unknown FROM game_price_history WHERE appid=872410 AND sub_id=999999`).Scan(&prodUnknown); err != nil {
		t.Fatal(err)
	}
	if prodUnknown != 0 {
		t.Fatalf("Decision A2 violated: unseeded sub_id=999999 got product_unknown=%d, want 0", prodUnknown)
	}
}

func TestInvariant_BundleOnlyFallbackRecordedInCatalogAndExcludedFromLowest(t *testing.T) {
	db, gate, w := openFreshInvariantDB(t)
	ctx := context.Background()

	name := "BundleLeakGame"
	cn := "CN"
	us := "US"
	cny := "CNY"
	usd := "USD"
	okStatus := "ok"
	pCN := int64(19900)
	subCN := int64(111)
	pUS := int64(100) // $1.00 = 700 fen < 19900 fen
	subBundle := int64(888)
	bTrue := true
	bFalse := false

	entries := []BatchEntry{{
		Game: GameData{AppID: 777, Name: &name, NameEn: &name},
		Prices: []PriceRow{
			{
				AppID: 777, RegionCode: &cn, Currency: &cny,
				Price: &pCN, OriginalPrice: &pCN, SubID: &subCN,
				IsBundle: &bFalse, PriceStatus: &okStatus,
			},
			{
				AppID: 777, RegionCode: &us, Currency: &usd,
				Price: &pUS, OriginalPrice: &pUS, SubID: &subBundle,
				IsBundle: &bTrue, PriceStatus: &okStatus,
			},
		},
	}}
	results, err := w.UpsertTaskBatch(ctx, entries)
	if err != nil || len(results) != 1 || !results[0] {
		t.Fatalf("UpsertTaskBatch = (%v, %v)", results, err)
	}

	var catCount, isBundleCol int
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(is_bundle), 0) FROM game_sub_catalog WHERE appid=777 AND sub_id=888`).Scan(&catCount, &isBundleCol); err != nil {
		t.Fatal(err)
	}
	if catCount != 1 || isBundleCol != 1 {
		t.Fatalf("expected bundle sub_id=888 in game_sub_catalog with is_bundle=1, got count=%d is_bundle=%d", catCount, isBundleCol)
	}

	var usStatus string
	var usPrice sql.NullInt64
	if err := db.QueryRow(`SELECT price_status, price FROM game_current_prices WHERE appid=777 AND region_code='US'`).Scan(&usStatus, &usPrice); err != nil {
		t.Fatal(err)
	}
	if usStatus != "missing" || usPrice.Valid {
		t.Fatalf("expected bundle-only region in game_current_prices to stay non-polluting (missing, NULL), got status=%q price=%v", usStatus, usPrice)
	}

	var minCnyFen sql.NullInt64
	if err := db.QueryRow(`SELECT min_cny_fen FROM games WHERE appid=777`).Scan(&minCnyFen); err != nil {
		t.Fatal(err)
	}
	_ = gate
	if minCnyFen.Valid {
		t.Fatalf("expected games.min_cny_fen NULL (not polluted by bundle), got %v", minCnyFen.Int64)
	}
}
