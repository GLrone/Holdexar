package crawler

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type scriptedClock struct {
	mu    sync.Mutex
	calls int
	times []time.Time
}

func (c *scriptedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := c.calls
	if idx >= len(c.times) {
		idx = len(c.times) - 1
	}
	c.calls++
	return c.times[idx]
}

func (c *scriptedClock) Sleep(ctx context.Context, _ time.Duration) error {
	return context.Canceled
}

type steppedClock struct {
	mu     sync.Mutex
	times  []time.Time
	idx    int
	sleeps int
}

func (c *steppedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.times) == 0 {
		return time.Time{}
	}
	i := c.idx
	if i >= len(c.times) {
		i = len(c.times) - 1
	}
	c.idx++
	return c.times[i]
}

func (c *steppedClock) Sleep(context.Context, time.Duration) error {
	c.mu.Lock()
	c.sleeps++
	c.mu.Unlock()
	return context.Canceled
}

func TestInvariant_RateLimiterZeroMaxErrorsAndSortedStampsNeverMisblock(t *testing.T) {
	// (a) maxRequests <= 0 returns an error cleanly instead of panicking.
	rlZero := NewRateLimiter(0, time.Second)
	if err := rlZero.Acquire(context.Background()); err == nil {
		t.Fatalf("expected error for maxRequests=0, got nil")
	}

	// (b) clock.Now() is serialized inside r.mu.Lock(), keeping r.stamps ordered so expired stamps always trim.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clk := &steppedClock{
		times: []time.Time{
			base.Add(100 * time.Second),
			base.Add(200 * time.Second),
			base.Add(405 * time.Second),
		},
	}
	rl := &RateLimiter{maxRequests: 2, window: 300 * time.Second, clock: clk}
	if err := rl.Acquire(context.Background()); err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}
	if err := rl.Acquire(context.Background()); err != nil {
		t.Fatalf("second Acquire failed: %v", err)
	}
	if err := rl.Acquire(context.Background()); err != nil {
		t.Fatalf("expected Acquire at t=405s to trim expired t=100s and succeed, got err=%v sleeps=%d", err, clk.sleeps)
	}
	if clk.sleeps != 0 {
		t.Fatalf("expected zero sleeps when only 1 active stamp remains in window, got %d", clk.sleeps)
	}
}

func TestInvariant_Breaker429SingleFlightProbeGateAfterCooldown(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clk := &scriptedClock{times: []time.Time{base, base.Add(10 * time.Second)}}
	b := &Breaker429{clock: clk}
	b.Trip() // tripAt=base, cooldown=5s

	const n = 4
	var passed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.WaitTripped(context.Background()); err == nil {
				passed.Add(1)
			}
		}()
	}
	wg.Wait()
	if passed.Load() != 1 {
		t.Fatalf("expected single-flight probe gate to admit exactly 1 waiter, got %d", passed.Load())
	}
}

func TestInvariant_SchedulerDuplicateTaskIDMaintainsCountsInvariant(t *testing.T) {
	r := NewRouter()
	if err := r.Register("fail", func(ctx *Context) error { return errors.New("boom") }); err != nil {
		t.Fatal(err)
	}
	s := NewScheduler(r, WithWorkers(2))
	s.Run([]Task{
		{ID: "", Type: "fail"},
		{ID: "", Type: "fail"},
		{ID: "dup", Type: "fail"},
		{ID: "dup", Type: "fail"},
	})
	done, ok, fail := s.Counts()
	if done != 2 || ok != 0 || fail != 2 || done != ok+fail || done != s.totalDone {
		t.Fatalf("counts invariant violated: done=%d ok=%d fail=%d totalDone=%d", done, ok, fail, s.totalDone)
	}
}

func TestBoundedProof_SchedulerStopLiveness(t *testing.T) {
	r := NewRouter()
	if err := r.Register("slow", func(ctx *Context) error {
		<-ctx.StopChan()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := NewScheduler(r, WithWorkers(4), WithLaneCount(2), WithLaneFactory(func(i int) *Lane {
		l := &Lane{}
		l.MarkUnhealthy() // all lanes start quarantined to exercise acquireLane wait loop
		return l
	}))
	s.laneWait = 5 * time.Millisecond

	finished := make(chan struct{})
	go func() {
		s.Run([]Task{{ID: "t1", Type: "slow"}, {ID: "t2", Type: "slow"}})
		close(finished)
	}()
	time.Sleep(20 * time.Millisecond)
	s.Stop()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Scheduler.Run deadlocked after Stop()")
	}
}
