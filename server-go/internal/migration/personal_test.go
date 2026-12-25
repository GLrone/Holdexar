package migration

import (
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestGamePassPreservesAnnouncementsFrom52(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pass.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE game_pass_arrivals;
 DROP TABLE game_pass_departures;
 CREATE TABLE game_pass_departures(appid BIGINT NOT NULL, region TEXT NOT NULL,platform TEXT NOT NULL,leaves_on TEXT NOT NULL,source_url TEXT NOT NULL,source_mode TEXT NOT NULL,observed_at TEXT NOT NULL,PRIMARY KEY(appid,region,platform));
 INSERT INTO game_pass_departures VALUES (42,'US','PC','2027-03-15','https://news.xbox.com/en-us/example/','local','2027-03-01');
 PRAGMA user_version=52`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	read, write, err := PrepareDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	var n int
	err = read.QueryRow(`SELECT COUNT(*) FROM game_pass_departures WHERE appid=42 AND source_mode='local' AND observed_at='2027-03-01' AND expires_at='' AND source_title IS NULL
 AND NOT EXISTS(SELECT 1 FROM game_pass_arrivals)`).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("rows=%d error=%v", n, err)
	}
}

func TestPersonalUpgradePreservesImportedBills(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "personal.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TABLE game_notes;
 DROP TABLE game_pass_departures;
 ALTER TABLE bill_imports DROP COLUMN market_json;
 INSERT INTO bill_imports(nickname,avatar_base64,source_file,imported_at,warnings_json)
 VALUES('sample','','a.csv',datetime(),'[]');
 PRAGMA user_version=51`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	read, write, err := PrepareDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	var n int
	err = read.QueryRow(`SELECT COUNT(*) FROM bill_imports WHERE nickname='sample' AND market_json IS NULL
 AND NOT EXISTS(SELECT 1 FROM game_notes) AND NOT EXISTS(SELECT 1 FROM game_pass_departures)`).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("rows=%d error=%v", n, err)
	}
}
