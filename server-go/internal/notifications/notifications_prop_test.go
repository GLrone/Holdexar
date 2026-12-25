package notifications

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	"holdexar/server-go/internal/timeutil"
)

func TestPropertyDeliveryDueSchedulingInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(13131, 1))
	for i := 0; i < 350; i++ {
		sec := rng.Int64N(1_000_000_000) + 1_500_000_000
		at := time.Unix(sec, int64(rng.IntN(999))*1_000_000).In(timeutil.Beijing)
		hh := rng.IntN(24)
		mm := rng.IntN(60)
		digest := fmt.Sprintf("%02d:%02d", hh, mm)
		targetWeekday := rng.IntN(7) // 0=Mon..6=Sun

		prefs := map[string]any{
			"digestTime":    digest,
			"digestWeekday": json.Number(strconv.Itoa(targetWeekday)),
		}

		if got := DeliveryDue(at, "immediate", prefs); !got.Equal(at) {
			t.Fatalf("immediate DeliveryDue altered timestamp: %v -> %v", at, got)
		}

		daily := DeliveryDue(at, "daily", prefs)
		if !daily.After(at) {
			t.Fatalf("daily due %v must be strictly after %v", daily, at)
		}
		if daily.Sub(at) > 24*time.Hour+time.Minute {
			t.Fatalf("daily due %v too far from %v", daily, at)
		}
		if daily.Hour() != hh || daily.Minute() != mm || daily.Second() != 0 || daily.Nanosecond() != 0 {
			t.Fatalf("daily due time-of-day mismatch: got %02d:%02d:%02d, want %02d:%02d:00",
				daily.Hour(), daily.Minute(), daily.Second(), hh, mm)
		}

		weekly := DeliveryDue(at, "weekly", prefs)
		if !weekly.After(at) {
			t.Fatalf("weekly due %v must be strictly after %v", weekly, at)
		}
		if weekly.Sub(at) > 7*24*time.Hour+time.Minute {
			t.Fatalf("weekly due %v > 7 days from %v", weekly, at)
		}
		gotWeekday := (int(weekly.Weekday()) + 6) % 7
		if gotWeekday != targetWeekday {
			t.Fatalf("weekly due weekday=%d, want %d (at=%v due=%v)", gotWeekday, targetWeekday, at, weekly)
		}
		if weekly.Hour() != hh || weekly.Minute() != mm || weekly.Second() != 0 {
			t.Fatalf("weekly due time-of-day mismatch: %v vs %s", weekly, digest)
		}
	}
}

func TestPropertyQuietWindowWrapAroundAndBounds(t *testing.T) {
	rng := rand.New(rand.NewPCG(13131, 2))
	for i := 0; i < 300; i++ {
		sh, sm := rng.IntN(24), rng.IntN(60)
		eh, em := rng.IntN(24), rng.IntN(60)
		nh, nm := rng.IntN(24), rng.IntN(60)
		now := time.Date(2026, 12, 15, nh, nm, 0, 0, timeutil.Beijing)

		prefs := map[string]any{
			"quietEnabled": true,
			"quietStart":   fmt.Sprintf("%02d:%02d", sh, sm),
			"quietEnd":     fmt.Sprintf("%02d:%02d", eh, em),
		}
		a := sh*60 + sm
		b := eh*60 + em
		n := nh*60 + nm
		var want bool
		switch {
		case a == b:
			want = false
		case a < b:
			want = n >= a && n < b
		default:
			want = n >= a || n < b
		}
		if got := InQuietWindow(now, prefs); got != want {
			t.Fatalf("InQuietWindow(%02d:%02d, %02d:%02d-%02d:%02d) = %v, want %v", nh, nm, sh, sm, eh, em, got, want)
		}

		// Disabled quiet window must always return false.
		prefs["quietEnabled"] = false
		if InQuietWindow(now, prefs) {
			t.Fatal("disabled quiet window must return false")
		}
	}
}

func TestPropertyRetryPolicyAndTypeEnabledHierarchy(t *testing.T) {
	// Unknown / empty / 5xx SMTP rejections must NEVER be retried.
	if isRetryable("") || isRetryable("SMTPDeliveryUnknown: lost final response") || isRetryable("550 5.1.1 user unknown") {
		t.Fatal("empty/unknown/5xx errors must not be retryable")
	}
	// 4xx SMTP rejections and transient connection hints are retryable.
	for _, transient := range []string{"451 4.3.2 please try again", "dial tcp: i/o timeout", "connectionreseterror: peer", "broken pipe"} {
		if !isRetryable(transient) {
			t.Fatalf("expected transient error retryable: %q", transient)
		}
	}

	// Normal events cap retries at maxAttempts (3); security test never retried; sessionExposure retries beyond maxAttempts unless auth-retry.
	for attempts := int64(0); attempts <= maxAttempts+2; attempts++ {
		if canRetryDelivery(securityMailTestEvent, attempts, "451 temporary") {
			t.Fatalf("securityMailTestEvent must never retry (attempts=%d)", attempts)
		}
		wantNormal := attempts < maxAttempts
		if got := canRetryDelivery("PRICE_DROP", attempts, "451 temporary"); got != wantNormal {
			t.Fatalf("PRICE_DROP attempts=%d retryable=%v, want %v", attempts, got, wantNormal)
		}
		if !canRetryDelivery(sessionExposureEvent, attempts, "451 temporary") {
			t.Fatalf("sessionExposureEvent must keep retrying transient 451 at attempts=%d", attempts)
		}
		wantSecAuth := attempts < maxAttempts
		if got := canRetryDelivery(sessionExposureEvent, attempts, securityAuthRetryPrefix+" 454"); got != wantSecAuth {
			t.Fatalf("sessionExposureEvent auth retry at attempts=%d = %v, want %v", attempts, got, wantSecAuth)
		}
	}

	// TypeEnabled respects master -> category -> type -> frequency="off" hierarchy.
	prefs := map[string]any{
		"enabled": true,
		"categories": map[string]any{
			"price": false,
		},
		"types": map[string]any{
			"EPIC_FREE": map[string]any{"enabled": true, "frequency": "off"},
		},
	}
	if TypeEnabled(prefs, "PRICE_DROP") {
		t.Fatal("disabled category must disable PRICE_DROP")
	}
	if TypeEnabled(prefs, "EPIC_FREE") {
		t.Fatal("frequency=off must disable EPIC_FREE")
	}
}
