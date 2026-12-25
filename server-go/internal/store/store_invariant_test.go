package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoundedProof_WriteGateMutualExclusionAndStarvationBound(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gate_invariant.db")
	db, err := OpenWrite(dbPath)
	if err != nil {
		t.Fatalf("OpenWrite failed: %v", err)
	}
	defer db.Close()

	g := NewWriteGate(db, dbPath)
	defer g.Close()

	// Invariant 1.1: At most one goroutine holds an active Lease at any instant.
	var active atomic.Int64
	var violations atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		prio := PriorityBackground
		if i%2 == 0 {
			prio = PriorityInteractive
		}
		go func(p WritePriority) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				lease, err := g.Acquire(context.Background(), p)
				if err != nil {
					t.Errorf("Acquire failed: %v", err)
					return
				}
				cur := active.Add(1)
				if cur > 1 {
					violations.Add(1)
				}
				time.Sleep(100 * time.Microsecond)
				if cur := active.Add(-1); cur < 0 {
					violations.Add(1)
				}
				lease.Done()
			}
		}(prio)
	}
	wg.Wait()
	if v := violations.Load(); v != 0 {
		t.Fatalf("mutual exclusion violated %d times", v)
	}

	// Invariant 1.2: PauseWrites transitions gate to paused iff idle, rejecting new acquires with ErrWritesPaused.
	if err := g.PauseWrites(context.Background()); err != nil {
		t.Fatalf("PauseWrites on idle gate failed: %v", err)
	}
	if _, err := g.Acquire(context.Background(), PriorityInteractive); !errors.Is(err, ErrWritesPaused) {
		t.Fatalf("Acquire while paused = %v, want ErrWritesPaused", err)
	}
	g.ResumeWrites()

	// Verify exact starvation bound: starting from idle, initial interactive grant does not
	// increment interactiveStreak (writegate.go:300), so up to interactiveBurst+1 (=17)
	// consecutive interactive grants occur before 1 background grant, and <=16 thereafter.
	var mu sync.Mutex
	var order []string
	hold, err := g.Acquire(context.Background(), PriorityInteractive)
	if err != nil {
		t.Fatalf("initial Acquire failed: %v", err)
	}
	// Enqueue 18 interactive + 1 background while initial interactive holds the gate.
	var qwg sync.WaitGroup
	for i := 0; i < 18; i++ {
		qwg.Add(1)
		go func() {
			defer qwg.Done()
			l, e := g.Acquire(context.Background(), PriorityInteractive)
			if e != nil {
				return
			}
			mu.Lock()
			order = append(order, "I")
			mu.Unlock()
			l.Done()
		}()
	}
	// Wait until all 18 interactive waiters are queued before queuing background.
	for {
		d := g.Diagnostics(context.Background())
		if wi, _ := d["waiting_interactive"].(int); wi == 18 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	qwg.Add(1)
	go func() {
		defer qwg.Done()
		l, e := g.Acquire(context.Background(), PriorityBackground)
		if e != nil {
			return
		}
		mu.Lock()
		order = append(order, "B")
		mu.Unlock()
		l.Done()
	}()
	for {
		d := g.Diagnostics(context.Background())
		if wb, _ := d["waiting_background"].(int); wb == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	hold.Done()
	qwg.Wait()

	bgIdx := -1
	for idx, tag := range order {
		if tag == "B" {
			bgIdx = idx
			break
		}
	}
	if bgIdx < 0 || bgIdx > defaultInteractiveBurst {
		t.Fatalf("background index=%d outside bound [0..%d], order=%v", bgIdx, defaultInteractiveBurst, order)
	}
	_ = sql.ErrNoRows
}

func TestInvariant_WriteGatePauseWhileBusyReturnsErrWritesBusy(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pause_invariant.db")
	db, err := OpenWrite(dbPath)
	if err != nil {
		t.Fatalf("OpenWrite failed: %v", err)
	}
	defer db.Close()

	g := NewWriteGate(db, dbPath)
	defer g.Close()

	lease, err := g.Acquire(context.Background(), PriorityBackground)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}

	pauseErr := g.PauseWrites(context.Background())
	lease.Done()
	afterLease, afterErr := g.Acquire(context.Background(), PriorityInteractive)
	if afterErr == nil {
		afterLease.Done()
	}

	if !errors.Is(pauseErr, ErrWritesBusy) || errors.Is(pauseErr, ErrWritesPaused) || afterErr != nil {
		t.Fatalf("pause invariant violated: pauseErr=%v afterErr=%v", pauseErr, afterErr)
	}
}
