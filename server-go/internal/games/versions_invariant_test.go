package games

import (
	"context"
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestInvariant_EditionOverrideClearsIsGold(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "versions_invariant.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatalf("InitializeFreshDatabase failed: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO games (appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES (100, 'OverrideTest', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	// Catalog misclassified sub_id=555 as gold.
	if _, err := db.Exec(`INSERT INTO game_sub_catalog (appid, sub_id, edition_key, edition_label, is_gold, is_bundle, is_upgrade)
		VALUES (100, 555, 'gold', 'Gold Edition', 1, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	// Operator overrides sub_id=555 to standard edition.
	if _, err := db.Exec(`INSERT INTO edition_overrides (appid, sub_id, edition_key)
		VALUES (100, 555, 'standard')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO game_price_history
		(appid, region_code, currency, price, original_price, discount_percent, sub_id, is_gold, version_suffix, is_bundle, price_status, cny_fen, snapshot_at, source, product_unknown)
		VALUES (100, 'CN', 'CNY', 10000, 10000, 0, 555, 0, NULL, 0, 'ok', 10000, '2026-06-01 10:00:00', 'steam', 0)`); err != nil {
		t.Fatal(err)
	}

	h := &handler{db: db}
	resp, err := h.gameVersions(ctx, 100)
	if err != nil {
		t.Fatalf("gameVersions failed: %v", err)
	}
	versions, _ := resp["versions"].([]gameVersionPrices)
	if len(versions) != 1 {
		t.Fatalf("expected 1 version, got %d", len(versions))
	}
	v := versions[0]
	if v.EditionKey != "standard" || v.IsGold {
		t.Fatalf("edition_overrides failed to clear isGold: editionKey=%q isGold=%v", v.EditionKey, v.IsGold)
	}
}
