package bills

import (
	"context"
	"database/sql"

	_ "modernc.org/sqlite"
	"path/filepath"
	"testing"
)

func TestListImportsShape(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, ddl := range []string{
		`CREATE TABLE bill_imports (id INTEGER PRIMARY KEY, steam_id TEXT, nickname TEXT,
		 source_file TEXT, imported_at TIMESTAMP)`,
		`CREATE TABLE bill_game_txs (id INTEGER PRIMARY KEY, import_id INTEGER,
		 is_refund BOOLEAN, cny_fen INTEGER)`,
		`INSERT INTO bill_imports VALUES (5, '765', 'nA', 'a.json', '2026-10-01 10:00:00')`,
		`INSERT INTO bill_game_txs VALUES (1, 5, 0, 10000)`,
		`INSERT INTO bill_game_txs VALUES (2, 5, 0, 2500)`,
		`INSERT INTO bill_game_txs VALUES (3, 5, 1, 3000)`,
		`INSERT INTO bill_game_txs VALUES (4, 5, 0, NULL)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := ListImports(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("行数 %d", len(recs))
	}
	r := recs[0]
	if r.GameSpendFen != 12500 || r.GameRefundFen != 3000 || r.GameNetFen != 9500 {
		t.Fatalf("金额口径: %+v", r)
	}
	if r.Orders != 3 || r.FxMissing != 1 {
		t.Fatalf("笔数口径: orders=%d fxMissing=%d", r.Orders, r.FxMissing)
	}
	if r.ImportedAt.String != "2026-10-01T10:00:00" {
		t.Fatalf("isoformat: %q", r.ImportedAt.String)
	}
}

