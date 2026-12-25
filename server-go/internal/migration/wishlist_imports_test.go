package migration

import (
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestWishlistImportsSurviveUpgradeAndAccountUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tracked_accounts(steamid,platform) VALUES
		('a','steam'),('b','steam'),('ext:1','community'),('ext:2','community');
		DROP TABLE wishlist_imports;
		PRAGMA user_version=55;`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r, w, err := PrepareDatabase(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := w.Exec(`INSERT INTO wishlist_imports(steamid,source,state_json) VALUES
		('a','ext:1','{"pending":[42]}'),('b','ext:2','{}');
		INSERT INTO tracked_accounts(steamid,persona_name) VALUES('ext:1','new')
		ON CONFLICT(steamid) DO UPDATE SET persona_name=excluded.persona_name;
		UPDATE tracked_accounts SET last_sync_at=CURRENT_TIMESTAMP WHERE steamid='a';`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO wishlist_imports(steamid,source,state_json) VALUES('a','ext:2','{}')`); err == nil {
		t.Fatal("duplicate import for the same Steam account")
	}
	r.Close()
	w.Close()
	r, w, err = PrepareDatabase(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	var state string
	if err := r.QueryRow(`SELECT state_json FROM wishlist_imports WHERE steamid='a' AND source='ext:1'`).Scan(&state); err != nil || state != `{"pending":[42]}` {
		t.Fatal(state, err)
	}
	if _, err := w.Exec(`DELETE FROM tracked_accounts WHERE steamid IN ('ext:1','b')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := r.QueryRow("SELECT count(*) FROM wishlist_imports").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
