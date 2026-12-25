package migration

import (
	"context"
	"testing"
)

func TestGameRatingColumnsMigration(t *testing.T) {
	_, conn := middleTestConn(t,
		`CREATE TABLE games (appid BIGINT NOT NULL PRIMARY KEY, name VARCHAR(512) NOT NULL, positive_rate INTEGER)`,
		`INSERT INTO games(appid,name,positive_rate) VALUES(641990,'The Escapists 2',8800)`)
	names := []string{
		"metacritic_score", "metacritic_url",
		"metacritic_user_score", "metacritic_user_verdict", "metacritic_user_url",
		"opencritic_score", "opencritic_verdict", "opencritic_url",
		"ratings_updated_at",
	}
	for range 2 {
		if err := lateTestStep(t, conn, 45); err != nil {
			t.Fatalf("migration must be idempotent: %v", err)
		}
	}
	columns, err := migrationColumns(context.Background(), conn, "games")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if !columns[name] {
			t.Fatalf("missing column %s: %v", name, columns)
		}
	}
	var name string
	var rate int
	if err := conn.QueryRowContext(context.Background(), `SELECT name,positive_rate FROM games WHERE appid=641990`).Scan(&name, &rate); err != nil || name != "The Escapists 2" || rate != 8800 {
		t.Fatalf("row lost: %q %d %v", name, rate, err)
	}
}
