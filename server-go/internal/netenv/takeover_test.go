package netenv

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetworkTakeoverKeepsLastRouteOnLookupError(t *testing.T) {
	now := time.Now()
	calls := 0
	probe := &takeoverProbe{
		now: func() time.Time { return now },
		lookup: func(_ context.Context, network, host string) ([]netip.Addr, error) {
			calls++
			if network != "ip" || host != "www.baidu.com" {
				t.Fatalf("unexpected lookup %s %s", network, host)
			}
			if calls == 2 {
				return nil, errors.New("DNS lookup failed")
			}
			if calls == 3 {
				return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("::ffff:198.18.0.120")}, nil
		},
	}
	if !probe.takenOver(context.Background()) || !probe.takenOver(context.Background()) || calls != 1 {
		t.Fatalf("fake IP not recognized or reused: calls=%d", calls)
	}
	now = now.Add(6 * time.Second)
	if !probe.takenOver(context.Background()) || calls != 2 {
		t.Fatalf("DNS failure changed route: calls=%d", calls)
	}
	now = now.Add(5 * time.Second)
	if probe.takenOver(context.Background()) || calls != 3 {
		t.Fatalf("missed takeover release: calls=%d", calls)
	}
	now = now.Add(5 * time.Second)
	if !probe.takenOver(context.Background()) || calls != 4 {
		t.Fatalf("missed takeover: calls=%d", calls)
	}
}

func TestNetworkTakeoverConcurrentAndNonBlockingLookup(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	var calls atomic.Int32
	probe := &takeoverProbe{
		now: time.Now,
		lookup: func(_ context.Context, _ string, _ string) ([]netip.Addr, error) {
			calls.Add(1)
			enterOnce.Do(func() { close(entered) })
			<-release
			return []netip.Addr{netip.MustParseAddr("198.18.0.5")}, nil
		},
	}

	leaderDone := make(chan bool, 1)
	go func() {
		leaderDone <- probe.takenOver(context.Background())
	}()
	<-entered

	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if probe.takenOver(shortCtx) {
		t.Fatal("timed-out caller should return false")
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("caller blocked on lookup mutex for %v", elapsed)
	}

	const waiters = 12
	var wg sync.WaitGroup
	results := make([]bool, waiters)
	for i := range waiters {
		wg.Go(func() {
			results[i] = probe.takenOver(context.Background())
		})
	}
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if !<-leaderDone {
		t.Fatal("leader expected takeover=true")
	}
	for i, got := range results {
		if !got {
			t.Fatalf("waiter[%d] expected takeover=true", i)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected shared single DNS lookup, got %d", calls.Load())
	}
}
