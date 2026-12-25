package migration

import (
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestV54WishlistUpgradeKeepsBaselineAndNeverMarksOldItemsNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`ALTER TABLE wishlist_items DROP COLUMN steam_priority;
ALTER TABLE wishlist_items DROP COLUMN wishlist_new_at;
ALTER TABLE tracked_accounts DROP COLUMN wishlist_synced_at;
INSERT INTO tracked_accounts(steamid,last_sync_at) VALUES ('a','2025-01-01 10:00:00'), ('b','2025-01-01 11:00:00');
INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
VALUES('a',1,0,0,0,1,0,1,0), ('b',1,1,1,0,0,0,0,0);
PRAGMA user_version=54;`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, wdb, err := PrepareDatabase(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer wdb.Close()
	var n int
	err = db.QueryRow(`SELECT count(*) FROM tracked_accounts JOIN wishlist_items USING(steamid)
WHERE steam_priority IS NULL AND wishlist_new_at IS NULL AND
((steamid='a' AND wishlisted=1 AND excluded=1 AND wishlist_synced_at=last_sync_at)
OR (steamid='b' AND owned=1 AND wishlist_synced_at IS NULL))`).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
}
