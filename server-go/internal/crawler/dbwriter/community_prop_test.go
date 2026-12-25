package dbwriter

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/timeutil"
)

func TestPropertyComputeCnyFenBankersRoundingAndFreeZero(t *testing.T) {
	rng := rand.New(rand.NewPCG(15151, 1))
	w := &Writer{
		FxRates: map[string]float64{
			"USD": 7.125,
			"UAH": 0.175,
			"JPY": 0.048,
		},
	}

	// Price 0 is valid free price -> always 0 fen regardless of FX rate presence.
	if got := w.computeCnyFen(0, "XYZ"); got == nil || *got != 0 {
		t.Fatalf("computeCnyFen(0, XYZ) = %v, want 0", got)
	}
	if got := w.computeCnyFen(1000, "CNY"); got == nil || *got != 1000 {
		t.Fatalf("computeCnyFen(1000, CNY) = %v, want 1000", got)
	}
	if got := w.computeCnyFen(1000, "UNKNOWN"); got != nil {
		t.Fatalf("computeCnyFen with unknown currency must return nil, got %v", *got)
	}

	for i := 0; i < 250; i++ {
		cents := int64(rng.IntN(100000) + 1)
		for cur, rate := range w.FxRates {
			got := w.computeCnyFen(cents, cur)
			want := int64(math.RoundToEven(float64(cents) * rate))
			if got == nil || *got != want {
				t.Fatalf("computeCnyFen(%d, %s) = %v, want %d", cents, cur, got, want)
			}
		}
	}
}

func TestPropertyClassifyFreeKindCNAnchorAndBetaPrecedence(t *testing.T) {
	rng := rand.New(rand.NewPCG(15151, 2))
	ptrI64 := func(v int64) *int64 { return &v }
	ptrStr := func(v string) *string { return &v }

	for i := 0; i < 200; i++ {
		// When CN is paid, free US/other row must NOT make classifyFreeKind return f2p/promo; it returns empty state to clear.
		usZero := PriceRow{RegionCode: ptrStr("US"), Price: ptrI64(0), OriginalPrice: ptrI64(0), PriceStatus: ptrStr("ok")}
		cnPaid := PriceRow{RegionCode: ptrStr("CN"), Price: ptrI64(int64(rng.IntN(5000) + 100)), PriceStatus: ptrStr("ok")}
		st := classifyFreeKind([]PriceRow{usZero, cnPaid})
		if st == nil || st.kind != "" {
			t.Fatalf("expected CN paid to override non-CN free to clear state, got %+v", st)
		}

		// When only non-CN paid exists (no CN row), return nil so existing free flags aren't wiped by partial region crawl.
		stPartial := classifyFreeKind([]PriceRow{
			{RegionCode: ptrStr("US"), Price: ptrI64(1999), PriceStatus: ptrStr("ok")},
		})
		if stPartial != nil {
			t.Fatalf("expected nil on non-CN paid-only crawl, got %+v", stPartial)
		}

		// Promo picks max PromoEndTS across ok free_promo rows.
		e1 := int64(1800000000 + rng.IntN(1000))
		e2 := e1 + int64(rng.IntN(5000)+1)
		stPromo := classifyFreeKind([]PriceRow{
			{RegionCode: ptrStr("CN"), Price: ptrI64(0), OriginalPrice: ptrI64(1999), PriceStatus: ptrStr("ok"), PromoEndTS: &e1},
			{RegionCode: ptrStr("US"), Price: ptrI64(0), OriginalPrice: ptrI64(999), PriceStatus: ptrStr("ok"), PromoEndTS: &e2},
		})
		if stPromo == nil || stPromo.kind != "promo" || stPromo.promoEnd == nil || *stPromo.promoEnd != e2 {
			t.Fatalf("expected promo with maxEnd=%d, got %+v", e2, stPromo)
		}
	}
}

func TestPropertyValidateCommunityRowInvariants(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, timeutil.Beijing)
	w := &Writer{Now: func() time.Time { return now }}
	rng := rand.New(rand.NewPCG(15151, 3))
	ptrI64 := func(v int64) *int64 { return &v }

	for i := 0; i < 200; i++ {
		ts := now.Add(-time.Duration(rng.IntN(365*24)) * time.Hour)
		price := int64(rng.IntN(10000) + 1)
		subID := int64(rng.IntN(50000) + 1)

		// ProductUnknown with SubID or IsGold must ALWAYS be rejected.
		if _, err := w.validateCommunityRow(CommunityObservation{
			SnapshotAt: ts, SubID: &subID, PriceMinor: &price, Currency: "CNY", ProductUnknown: true,
		}); err == nil {
			t.Fatal("ProductUnknown with SubID must fail validation")
		}
		if _, err := w.validateCommunityRow(CommunityObservation{
			SnapshotAt: ts, PriceMinor: &price, Currency: "CNY", ProductUnknown: true, IsGold: true,
		}); err == nil {
			t.Fatal("ProductUnknown with IsGold must fail validation")
		}

		// Future timestamp > now+24h must fail.
		if _, err := w.validateCommunityRow(CommunityObservation{
			SnapshotAt: now.Add(25 * time.Hour), PriceMinor: &price, Currency: "CNY",
		}); err == nil {
			t.Fatal("future timestamp > now+24h must fail validation")
		}

		// Priced observation missing currency or non-positive price must fail.
		if _, err := w.validateCommunityRow(CommunityObservation{
			SnapshotAt: ts, PriceMinor: &price, Currency: "  ",
		}); err == nil {
			t.Fatal("priced observation without currency must fail validation")
		}
		if _, err := w.validateCommunityRow(CommunityObservation{
			SnapshotAt: ts, PriceMinor: ptrI64(0), Currency: "CNY",
		}); err == nil {
			t.Fatal("non-positive price must fail validation")
		}

		// Valid observation normalizes currency to uppercase and timestamp to Beijing.
		row, err := w.validateCommunityRow(CommunityObservation{
			SnapshotAt: ts.In(time.UTC), SubID: &subID, PriceMinor: &price, Currency: " cny ", Source: "plugin:test",
		})
		if err != nil {
			t.Fatalf("valid observation rejected: %v", err)
		}
		if row.currency != "CNY" || row.snapshotAt != ts.In(beijingFixedZone).Format("2006-01-02 15:04:05") {
			t.Fatalf("normalized mismatch: %+v", row)
		}
	}

	if _, err := w.validateCommunityRow(CommunityObservation{
		SnapshotAt: now, Source: strings.Repeat("a", 129),
	}); err == nil {
		t.Fatal("source > 128 bytes must fail validation")
	}
}
