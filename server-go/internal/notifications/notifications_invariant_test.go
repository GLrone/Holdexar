package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

func setupNotificationsInvariantDB(t *testing.T, now time.Time) (*sql.DB, *store.WriteGate) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "notif_invariant.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	wdb, err := store.OpenWrite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wdb.Close() })
	gate := store.NewWriteGate(wdb, dbPath)
	t.Cleanup(func() { gate.Close() })

	prefs, _ := json.Marshal(map[string]any{
		"enabled": true,
		"categories": map[string]any{
			"price": true,
		},
		"types": map[string]any{
			"PRICE_DROP": map[string]any{"enabled": true, "frequency": "immediate"},
		},
	})
	stamp := deliveryStamp(now)
	if _, err := db.Exec(`INSERT INTO app_settings("key",value_json,updated_at) VALUES('notifications.prefs',?,?) ON CONFLICT("key") DO UPDATE SET value_json=excluded.value_json`, string(prefs), stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO app_settings("key",value_json,updated_at) VALUES('smtp.to_addr','"a@example.com"',?) ON CONFLICT("key") DO UPDATE SET value_json=excluded.value_json`, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games (appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES (100, 'NotifGame', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO price_cycles(id,kind,status,scope,started_at) VALUES(1,'scheduled','completed','pool',?)`, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO price_events(id,cycle_id,appid,region_code,event_type,previous_json,current_json,occurred_at,created_at)
		VALUES(10,1,100,'CN','PRICE_DROP','{"price":10000}','{"price":5000,"currency":"CNY"}',?,?)`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO notification_candidates(id,source_kind,event_id,cycle_id,appid,region_code,event_type,category,recipient,status,attempts,created_at,updated_at,due_at)
		VALUES(1,'price_event',10,1,100,'CN','PRICE_DROP','price','a@example.com','pending',0,?,?,?)`, stamp, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	return db, gate
}

func TestBoundedProof_DeliveryClaimCASAndAmbiguitySafety(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, timeutil.Beijing)
	db, gate := setupNotificationsInvariantDB(t, now)

	// Part A: Single-flight claim CAS under N=8 concurrent Dispatch calls.
	var sendCalls atomic.Int32
	enteredSend := make(chan struct{})
	releaseSend := make(chan struct{})
	svc := NewDelivery(db, gate, DeliveryOptions{
		Now:     func() time.Time { return now },
		Watched: func(context.Context) ([]int64, error) { return []int64{100}, nil },
		Render: func(context.Context, []DeliveryCandidate, *int64, map[string]any) (string, string, error) {
			return "sub", "body", nil
		},
		Send: func(context.Context, SMTPConfig, string, string) (bool, string) {
			if sendCalls.Add(1) == 1 {
				close(enteredSend)
				<-releaseSend
			}
			return true, ""
		},
	})

	// Test retargetTx concurrent with in-flight 'sending' candidate.
	// Insert a second mutable sibling candidate for the same (source_kind, event_id) to trigger retargetTx merge into 'sending' row.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = svc.Dispatch(context.Background(), nil)
	}()
	<-enteredSend

	// While candidate 1 is 'sending', launch 7 more concurrent Dispatches + recipient change.
	if _, err := db.Exec(`INSERT INTO notification_candidates(id,source_kind,event_id,cycle_id,appid,region_code,event_type,category,recipient,status,attempts,created_at,updated_at,due_at)
		VALUES(2,'price_event',10,1,100,'CN','PRICE_DROP','price','b@example.com','pending',0,?,?,?)`, deliveryStamp(now), deliveryStamp(now), deliveryStamp(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET value_json='"c@example.com"' WHERE key='smtp.to_addr'`); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 7; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.Dispatch(context.Background(), nil)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(releaseSend)
	wg.Wait()

	if calls := sendCalls.Load(); calls != 1 {
		t.Fatalf("at-most-once claim CAS violated: Send called %d times, want 1", calls)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM notification_candidates WHERE id=1`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "delivered" {
		t.Fatalf("candidate 1 status = %q after retargetTx + settle, want 'delivered'", status)
	}

	// Part B: Ambiguous SMTP outcome (protocolStarted=true + SMTPDataError) transitions 'sending' -> 'unknown'
	// and is NEVER re-claimed in subsequent Dispatches.
	db2, gate2 := setupNotificationsInvariantDB(t, now)
	var sendCalls2 atomic.Int32
	svc2 := NewDelivery(db2, gate2, DeliveryOptions{
		Now:     func() time.Time { return now },
		Watched: func(context.Context) ([]int64, error) { return []int64{100}, nil },
		Render: func(context.Context, []DeliveryCandidate, *int64, map[string]any) (string, string, error) {
			return "sub", "body", nil
		},
		Send: func(context.Context, SMTPConfig, string, string) (bool, string) {
			sendCalls2.Add(1)
			return false, "SMTPDeliveryUnknown: connection reset after DATA"
		},
	})
	res, err := svc2.Dispatch(context.Background(), nil)
	if err != nil || res.Unknown != 1 {
		t.Fatalf("first Dispatch = (%+v, %v), want Unknown=1", res, err)
	}
	res2, err2 := svc2.Dispatch(context.Background(), nil)
	if err2 != nil || res2.Sent != 0 || res2.Unknown != 0 || sendCalls2.Load() != 1 {
		t.Fatalf("second Dispatch re-claimed unknown candidate: res=(%+v,%v) sendCalls=%d", res2, err2, sendCalls2.Load())
	}
}
