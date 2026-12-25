package store

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPropertyWriteGateWRRFairnessAndMutualExclusion(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "wrr.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	gate := NewWriteGate(db, dbPath)
	gate.interactiveBurst = 4
	defer gate.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Hold an initial lease so both interactive and background queues build backlog deterministically.
	seedLease, err := gate.Acquire(ctx, PriorityInteractive)
	if err != nil {
		t.Fatalf("seed Acquire failed: %v", err)
	}

	const interactiveN = 25
	const backgroundN = 6
	var mu sync.Mutex
	var grantOrder []WritePriority
	var active atomic.Int32
	var maxActive atomic.Int32

	var wg sync.WaitGroup
	for i := 0; i < interactiveN; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := gate.Acquire(ctx, PriorityInteractive)
			if err != nil {
				return
			}
			cur := active.Add(1)
			for {
				old := maxActive.Load()
				if cur <= old || maxActive.CompareAndSwap(old, cur) {
					break
				}
			}
			mu.Lock()
			grantOrder = append(grantOrder, PriorityInteractive)
			mu.Unlock()
			time.Sleep(1 * time.Millisecond)
			active.Add(-1)
			l.Done()
		}()
	}
	for i := 0; i < backgroundN; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := gate.Acquire(ctx, PriorityBackground)
			if err != nil {
				return
			}
			cur := active.Add(1)
			for {
				old := maxActive.Load()
				if cur <= old || maxActive.CompareAndSwap(old, cur) {
					break
				}
			}
			mu.Lock()
			grantOrder = append(grantOrder, PriorityBackground)
			mu.Unlock()
			time.Sleep(1 * time.Millisecond)
			active.Add(-1)
			l.Done()
		}()
	}

	// Wait until both queues are visibly non-empty before releasing the seed lease.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		diag := gate.Diagnostics(ctx)
		wi, _ := diag["waiting_interactive"].(int)
		wb, _ := diag["waiting_background"].(int)
		if wi == interactiveN && wb == backgroundN {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	seedLease.Done()
	wg.Wait()

	if maxActive.Load() != 1 {
		t.Fatalf("mutual exclusion violated: maxActive=%d", maxActive.Load())
	}
	if len(grantOrder) != interactiveN+backgroundN {
		t.Fatalf("missing grants: got %d want %d", len(grantOrder), interactiveN+backgroundN)
	}

	// While background is still waiting, consecutive interactive grants must NEVER exceed interactiveBurst (4).
	seenBg := 0
	streak := 0
	for _, p := range grantOrder {
		if p == PriorityBackground {
			seenBg++
			streak = 0
			continue
		}
		streak++
		if seenBg < backgroundN && streak > gate.interactiveBurst {
			t.Fatalf("interactive streak %d exceeded burst %d while background still waiting (order=%v)",
				streak, gate.interactiveBurst, grantOrder)
		}
	}
}

func TestPropertyPauseWritesGuardAndCommitNonCancellation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pause.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, val INTEGER)`); err != nil {
		t.Fatal(err)
	}

	gate := NewWriteGate(db, dbPath)
	defer gate.Close()
	ctx := context.Background()

	// Double PauseWrites must fail with ErrWritesPaused (prevents overriding active maintenance pause).
	if err := gate.PauseWrites(ctx); err != nil {
		t.Fatalf("first PauseWrites failed: %v", err)
	}
	if err := gate.PauseWrites(ctx); !errors.Is(err, ErrWritesPaused) {
		t.Fatalf("second PauseWrites must fail with ErrWritesPaused, got %v", err)
	}
	if _, err := gate.Acquire(ctx, PriorityInteractive); !errors.Is(err, ErrWritesPaused) {
		t.Fatalf("Acquire while paused must fail with ErrWritesPaused, got %v", err)
	}
	gate.ResumeWrites()

	// Commit non-cancellation: cancelling ctx immediately after fn returns nil must still commit cleanly.
	rng := rand.New(rand.NewPCG(8081, 1))
	for i := 1; i <= 25; i++ {
		wctx, wcancel := context.WithCancel(context.Background())
		val := rng.IntN(10000) + 1
		err := gate.WithWrite(wctx, PriorityInteractive, func(conn *sql.Conn) error {
			if _, e := conn.ExecContext(wctx, `INSERT INTO items(id, val) VALUES(?, ?)`, i, val); e != nil {
				return e
			}
			wcancel()
			return nil
		})
		if err != nil {
			t.Fatalf("WithWrite iter %d failed when ctx cancelled post-fn: %v", i, err)
		}
		var got int
		if err := db.QueryRow(`SELECT val FROM items WHERE id=?`, i).Scan(&got); err != nil || got != val {
			t.Fatalf("committed row missing/corrupted after post-fn cancel: got=%d want=%d err=%v", got, val, err)
		}
	}
}
