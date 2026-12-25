package crawler

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.Advance(d)
	return nil
}

func TestPropertyRateLimiterSlidingWindowNeverExceedsBudget(t *testing.T) {
	rng := rand.New(rand.NewPCG(9091, 1))
	for trial := 0; trial < 20; trial++ {
		maxReq := rng.IntN(12) + 3
		window := time.Duration(rng.IntN(10)+2) * time.Second
		clk := &fakeClock{now: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)}
		rl := &RateLimiter{maxRequests: maxReq, window: window, clock: clk}

		var stamps []time.Time
		for i := 0; i < maxReq*4; i++ {
			if rng.IntN(4) == 0 {
				clk.Advance(time.Duration(rng.IntN(1500)) * time.Millisecond)
			}
			if err := rl.Acquire(context.Background()); err != nil {
				t.Fatalf("Acquire failed: %v", err)
			}
			stamps = append(stamps, clk.Now())
		}

		// Sliding window invariant: for every grant at t, count of prior+current grants in (t-window, t] <= maxReq.
		for i, cur := range stamps {
			cutoff := cur.Add(-window)
			count := 0
			for j := 0; j <= i; j++ {
				if stamps[j].After(cutoff) {
					count++
				}
			}
			if count > maxReq {
				t.Fatalf("sliding window exceeded budget: count=%d > maxReq=%d at idx=%d (%v)", count, maxReq, i, cur)
			}
		}
		if rl.Waiting() != 0 {
			t.Fatalf("Waiting() leaked: %d", rl.Waiting())
		}
	}
}

func TestPropertyRateLimiterCancelAndExitIsolation(t *testing.T) {
	clk := &fakeClock{now: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)}
	rl := &RateLimiter{maxRequests: 2, window: 10 * time.Second, clock: clk}
	if err := rl.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := rl.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rl.Acquire(ctx); err == nil {
		t.Fatal("cancelled ctx must return error when bucket full")
	}
	if rl.Waiting() != 0 {
		t.Fatalf("Waiting() must return to 0 on cancellation, got %d", rl.Waiting())
	}

	// ExitRateLimits and ExitBreakers isolate keys and fall back cleanly.
	exits := []string{"1.1.1.1", "2.2.2.2", "  ", "1.1.1.1"}
	limits := NewExitRateLimits(exits, 5, time.Minute, nil)
	if limits.ExitCount() != 2 {
		t.Fatalf("expected 2 unique non-empty exits, got %d", limits.ExitCount())
	}
	if limits.ForExit("1.1.1.1") == limits.ForExit("2.2.2.2") {
		t.Fatal("distinct exits must not share limiter")
	}
	if limits.ForExit("unknown") != DefaultRateLimiter {
		t.Fatal("unknown exit must fall back to DefaultRateLimiter")
	}
}

func TestPropertyBreaker429BackoffCapAndPhantomValidation(t *testing.T) {
	clk := &fakeClock{now: time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)}
	b := &Breaker429{clock: clk}

	prev := time.Duration(0)
	for i := 1; i <= 10; i++ {
		b.Trip()
		cd := b.Cooldown()
		if cd < Base429Cooldown || cd > Max429Cooldown {
			t.Fatalf("step %d cooldown out of [%v,%v]: %v", i, Base429Cooldown, Max429Cooldown, cd)
		}
		if cd < prev {
			t.Fatalf("cooldown shrank: %v -> %v", prev, cd)
		}
		prev = cd
	}
	if !b.Tripped() {
		t.Fatal("expected breaker tripped")
	}
	if err := b.WaitTripped(context.Background()); err != nil {
		t.Fatalf("WaitTripped failed: %v", err)
	}
	b.Reset()
	if b.Tripped() {
		t.Fatal("expected Reset to clear tripped state")
	}

	// AppDetailsPhantom429 must reject bare {"success":true} or non-object data.
	rng := rand.New(rand.NewPCG(9091, 2))
	for i := 0; i < 100; i++ {
		appid := fmt.Sprintf("%d", rng.IntN(900000)+100)
		badPayloads := [][]byte{
			[]byte(fmt.Sprintf(`{"%s":{"success":true}}`, appid)),
			[]byte(fmt.Sprintf(`{"%s":{"success":true,"data":[]}}`, appid)),
			[]byte(fmt.Sprintf(`{"%s":{"success":false,"data":{}}}`, appid)),
			[]byte(`"rate limited"`),
		}
		for _, raw := range badPayloads {
			if _, ok := AppDetailsPhantom429(raw, appid); ok {
				t.Fatalf("AppDetailsPhantom429 falsely accepted %s for appid=%s", raw, appid)
			}
		}
		good := []byte(fmt.Sprintf(`{"%s":{"success":true,"data":{"name":"ok"}}}`, appid))
		if _, ok := AppDetailsPhantom429(good, appid); !ok {
			t.Fatalf("AppDetailsPhantom429 rejected valid payload for appid=%s", appid)
		}
	}
}
