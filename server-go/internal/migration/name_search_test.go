package migration

import (
	"context"
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestNameSearchUpgradeFrom49(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "names.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,name_en,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(42,'黑神话：悟空','Black Myth: Wukong',0,0,0,0,0,0,0,0,0,0,0,0,0);
		UPDATE games_name_fts SET name_bi='旧名';
		DROP TABLE IF EXISTS game_aliases;
		PRAGMA user_version=49`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	read, write, err := PrepareDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	for _, term := range []string{"hxkeyhshwk", "hxkeyheishenhuawukong", "hxkeybmw", "神话"} {
		var id int
		if err := read.QueryRow("SELECT rowid FROM games_name_fts WHERE games_name_fts MATCH ?", term).Scan(&id); err != nil || id != 42 {
			t.Fatalf("term %q id=%d err=%v", term, id, err)
		}
	}
}

func TestGameAliasTriggersSyncFTSOnV57(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "aliases.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,name_en,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(42,'黑神话：悟空','Black Myth: Wukong',0,0,0,0,0,0,0,0,0,0,0,0,0);
		DROP TRIGGER IF EXISTS game_aliases_name_ai;
		DROP TRIGGER IF EXISTS game_aliases_name_au;
		DROP TRIGGER IF EXISTS game_aliases_name_ad;
		PRAGMA user_version=56`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	read, write, err := PrepareDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()

	check := func(term string, want int) {
		t.Helper()
		var got int
		if err := read.QueryRow("SELECT count(*) FROM games_name_fts WHERE games_name_fts MATCH ?", term).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("term %q count=%d want %d", term, got, want)
		}
	}

	if _, err := write.Exec(`INSERT INTO game_aliases(appid,aliases) VALUES(42,'["黑猴"]')`); err != nil {
		t.Fatal(err)
	}
	check("hxkeyheihou", 1)

	if _, err := write.Exec(`UPDATE game_aliases SET aliases='["金箍棒"]' WHERE appid=42`); err != nil {
		t.Fatal(err)
	}
	check("hxkeyheihou", 0)
	check("hxkeyjgb", 1)

	if _, err := write.Exec(`DELETE FROM game_aliases WHERE appid=42`); err != nil {
		t.Fatal(err)
	}
	check("hxkeyjgb", 0)
	check("hxkeybmw", 1)
}
