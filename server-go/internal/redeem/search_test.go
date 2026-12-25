package redeem

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func TestSearchActivationsFiltersLikeEscapingAndOver2000Rows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "redeem.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(db, dbPath)
	svc := NewService(db, gate, ServiceOptions{})

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO redeem_activations(created_at,kind,status,product_key,subid,sub_name,detail,raw,steamid) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	insertRow := func(offsetSec int, status, key, subName, detail, steamID string) {
		ts := base.Add(time.Duration(offsetSec) * time.Second).Format("2006-01-02 15:04:05.000000")
		if _, err := stmt.ExecContext(ctx, ts, "cdk", status, key, "100", subName, detail, "{}", steamID); err != nil {
			t.Fatal(err)
		}
	}

	insertRow(0, "ok", "OLD2000-KEY", "Ancient Game", "激活成功", "76561198000000099")
	for i := 1; i <= 2046; i++ {
		insertRow(i, "fail", fmt.Sprintf("FAIL-%05d", i), fmt.Sprintf("Filler %d", i), "无效激活码", "76561198000000001")
	}
	insertRow(2050, "ok", "META-PCT", "100% Pure", "a_b test", "76561198000000002")
	insertRow(2051, "ok", "META-DEC", "1000 Pure", "axb test", "76561198000000002")
	insertRow(2052, "own", "META-BS", `path\slash`, "已拥有", "76561198000000003")
	insertRow(2053, "own", "META-BS-DEC", "pathXslash", "已拥有", "76561198000000003")

	if err := stmt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	beyond, err := svc.SearchActivations(ctx, "", "ancient game", "", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if beyond.Total != 1 || len(beyond.Rows) != 1 || beyond.Rows[0].Key != "OLD2000-KEY" {
		t.Fatalf("expected row beyond 2000 to be searchable, got %+v", beyond)
	}

	exactKey, err := svc.SearchActivations(ctx, "ok", "", "OLD2000-KEY", 50, 0)
	if err != nil || exactKey.Total != 1 || exactKey.Rows[0].Key != "OLD2000-KEY" {
		t.Fatalf("exact key lookup failed: %+v err=%v", exactKey, err)
	}
	partialKey, err := svc.SearchActivations(ctx, "ok", "", "OLD2000", 50, 0)
	if err != nil || partialKey.Total != 0 {
		t.Fatalf("key parameter must match exact product_key, got %+v err=%v", partialKey, err)
	}

	pctMatch, err := svc.SearchActivations(ctx, "", "100%", "", 50, 0)
	if err != nil || pctMatch.Total != 1 || pctMatch.Rows[0].Key != "META-PCT" {
		t.Fatalf("escaped %% search mismatch: %+v err=%v", pctMatch, err)
	}
	underMatch, err := svc.SearchActivations(ctx, "", "a_b", "", 50, 0)
	if err != nil || underMatch.Total != 1 || underMatch.Rows[0].Key != "META-PCT" {
		t.Fatalf("escaped _ search mismatch: %+v err=%v", underMatch, err)
	}
	bsMatch, err := svc.SearchActivations(ctx, "own", `PATH\SLASH`, "", 50, 0)
	if err != nil || bsMatch.Total != 1 || bsMatch.Rows[0].Key != "META-BS" {
		t.Fatalf("escaped \\ search mismatch: %+v err=%v", bsMatch, err)
	}

	steamMatch, err := svc.SearchActivations(ctx, "ok", "0000099", "", 50, 0)
	if err != nil || steamMatch.Total != 1 || steamMatch.Rows[0].Key != "OLD2000-KEY" {
		t.Fatalf("steamid substring search failed: %+v err=%v", steamMatch, err)
	}

	failPage, err := svc.SearchActivations(ctx, "fail", "", "", 50, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if failPage.Total != 2046 || len(failPage.Rows) != 46 || failPage.Rows[0].Key != "FAIL-00046" {
		t.Fatalf("paged >2000 fail results mismatch: total=%d len=%d first=%+v", failPage.Total, len(failPage.Rows), failPage.Rows[:min(1, len(failPage.Rows))])
	}

	emptyPage, err := svc.SearchActivations(ctx, "fail", "", "", 50, 3000)
	if err != nil {
		t.Fatal(err)
	}
	if emptyPage.Total != 2046 || emptyPage.Rows == nil || len(emptyPage.Rows) != 0 {
		t.Fatalf("out-of-range offset should return total=2046 with empty non-nil slice, got %+v", emptyPage)
	}

	if _, err := svc.SearchActivations(ctx, "invalid", "", "", 50, 0); err == nil {
		t.Fatal("expected error for invalid status")
	} else {
		var ie *InputError
		if !errors.As(err, &ie) {
			t.Fatalf("expected *InputError, got %T", err)
		}
	}
}
