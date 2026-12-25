package migration

import (
	"context"
	"testing"
)

func TestFollowGroupPriceColumnsMigration(t *testing.T) {
	_, conn := middleTestConn(t,
		`CREATE TABLE follow_group_items (group_id INTEGER NOT NULL, appid BIGINT NOT NULL, name_cn VARCHAR(200) NOT NULL DEFAULT '', added_at DATETIME NOT NULL, PRIMARY KEY (group_id, appid))`,
		`INSERT INTO follow_group_items(group_id,appid,name_cn,added_at) VALUES(1,220,'传送门 2','2026-12-18 10:00:00')`)
	if err := lateTestStep(t, conn, 44); err != nil {
		t.Fatal(err)
	}
	columns, err := migrationColumns(context.Background(), conn, "follow_group_items")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"price_fen", "discount", "history_low_fen", "history_low_discount", "history_low_at", "hl_flag", "history_low_state"} {
		if !columns[name] {
			t.Fatalf("missing column %s: %v", name, columns)
		}
	}
	var name string
	if err := conn.QueryRowContext(context.Background(), `SELECT name_cn FROM follow_group_items WHERE group_id=1 AND appid=220`).Scan(&name); err != nil || name != "传送门 2" {
		t.Fatalf("row lost: %q %v", name, err)
	}
	if err := lateTestStep(t, conn, 44); err != nil {
		t.Fatalf("migration must be idempotent: %v", err)
	}
}
