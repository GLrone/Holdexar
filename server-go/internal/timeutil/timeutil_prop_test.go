package timeutil

import (
	"fmt"
	"math"
	mathrand "math/rand"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/quick"
	"time"
)

func TestPropertyBeijingOffsetsNeverDrift(t *testing.T) {
	zones := []*time.Location{Beijing, ZoneBeijing, ZoneUTC8, ZoneCST}
	ref := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for _, z := range zones {
		if z == nil {
			t.Fatal("timeutil zone singleton must never be nil")
		}
		_, off := ref.In(z).Zone()
		if off != 8*3600 {
			t.Fatalf("zone %v offset = %d, want %d", z, off, 8*3600)
		}
	}
	if Pacific() == nil {
		t.Fatal("Pacific() must never return nil")
	}
}

func TestPropertyParseStoredAndFormatISORoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(4041, 1))
	offsets := []int{-8, -5, 0, 1, 8, 9}

	for i := 0; i < 400; i++ {
		sec := rng.Int64N(1_500_000_000) + 1_000_000_000
		micro := int64(0)
		if rng.IntN(2) == 0 {
			micro = rng.Int64N(1_000_000)
		}
		base := time.Unix(sec, micro*1000).In(Beijing)

		// Naive SQLite DATETIME formats (space and T) must ALWAYS parse as Beijing (UTC+8), never UTC.
		naiveSpace := base.Format("2006-01-02 15:04:05")
		if micro > 0 {
			naiveSpace = base.Format("2006-01-02 15:04:05.000000")
		}
		naiveT := strings.Replace(naiveSpace, " ", "T", 1)

		pSpace, ok1 := ParseStored(naiveSpace)
		pT, ok2 := ParseStored(naiveT)
		if !ok1 || !ok2 {
			t.Fatalf("ParseStored failed on naive Beijing formats %q / %q", naiveSpace, naiveT)
		}
		if !pSpace.Equal(base) || !pT.Equal(base) {
			t.Fatalf("naive datetime drifted from Beijing: got %v / %v, want %v", pSpace, pT, base)
		}
		if pSpace.Location() != Beijing || pT.Location() != Beijing {
			t.Fatalf("parsed naive location not Beijing: %v / %v", pSpace.Location(), pT.Location())
		}

		// RFC3339 strings in arbitrary offsets must preserve exact instant and convert to Beijing.
		offHours := offsets[rng.IntN(len(offsets))]
		loc := time.FixedZone("TEST", offHours*3600)
		rfc := base.In(loc).Format(time.RFC3339Nano)
		pRFC, ok3 := ParseStored(rfc)
		if !ok3 {
			t.Fatalf("ParseStored failed on RFC3339 %q", rfc)
		}
		if !pRFC.Equal(base) || pRFC.Location() != Beijing {
			t.Fatalf("RFC3339 instant/location mismatch: %q -> %v (want %v)", rfc, pRFC, base)
		}

		// FormatISO is idempotent and preserves instant when re-parsed.
		iso1 := FormatISO(naiveSpace)
		iso2 := FormatISO(iso1)
		isoFromRFC := FormatISO(rfc)
		if iso1 != iso2 || iso1 != isoFromRFC {
			t.Fatalf("FormatISO idempotency/parity failed: space=%q -> %q -> %q vs rfc=%q", naiveSpace, iso1, iso2, isoFromRFC)
		}
		reparsed, ok4 := ParseStored(iso1)
		if !ok4 || !reparsed.Equal(base) {
			t.Fatalf("FormatISO round-trip lost instant: %q -> %v vs %v", iso1, reparsed, base)
		}
		if FormatISOPtr(nil) != nil {
			t.Fatal("FormatISOPtr(nil) must return nil")
		}
		ptrOut := FormatISOPtr(&naiveSpace)
		if ptrOut == nil || *ptrOut != iso1 {
			t.Fatalf("FormatISOPtr mismatch: got %v want %q", ptrOut, iso1)
		}
	}
}

func TestPropertyFormatISOPassesThroughInvalidInput(t *testing.T) {
	cfg := &quick.Config{MaxCount: 200, Rand: mathrand.New(mathrand.NewSource(4041))}
	if err := quick.Check(func(s string) bool {
		if _, ok := ParseStored(s); ok {
			return true
		}
		return FormatISO(s) == s
	}, cfg); err != nil {
		t.Fatalf("invalid input passthrough failed: %v", err)
	}
}

func TestPropertyRoundNAndPyHoursInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(4041, 3))
	// Banker's rounding (half-to-even) check on exact tenths/hundredths.
	for k := -50; k <= 50; k++ {
		x := float64(k) + 0.5
		got := RoundN(x, 0)
		if math.Mod(got, 2) != 0 {
			t.Fatalf("RoundN(%v, 0) = %v, expected even integer", x, got)
		}
	}
	// Idempotency for bounded values and precisions 0..4.
	for i := 0; i < 300; i++ {
		n := rng.IntN(5)
		x := (rng.Float64()*2 - 1) * 1e5
		r1 := RoundN(x, n)
		r2 := RoundN(r1, n)
		if math.Abs(r1-r2) > 1e-12 {
			t.Fatalf("RoundN not idempotent for x=%v n=%d: %v vs %v", x, n, r1, r2)
		}
	}

	// PyHours monotonicity for non-negative durations.
	prev := time.Duration(0)
	for i := 0; i < 200; i++ {
		cur := prev + time.Duration(rng.Int64N(10_000_000_000))
		if PyHours(cur) < PyHours(prev) || PyHours(cur) < 0 {
			t.Fatalf("PyHours monotonicity violated: %v (%v) vs %v (%v)", prev, PyHours(prev), cur, PyHours(cur))
		}
		prev = cur
	}
	_ = fmt.Sprintf("")
}

func TestPropertyFormatRFC3339AlwaysBeijingOffset(t *testing.T) {
	rng := rand.New(rand.NewPCG(4041, 4))
	for i := 0; i < 200; i++ {
		sec := int64(1_577_836_800) + rng.Int64N(315_360_000)
		in := time.Unix(sec, 0).UTC()
		got := FormatRFC3339(in)
		if !strings.HasSuffix(got, "+08:00") {
			t.Fatalf("FormatRFC3339(%v) = %q, must carry +08:00 offset", in, got)
		}
		parsed, err := time.Parse(time.RFC3339, got)
		if err != nil || !parsed.Equal(in) {
			t.Fatalf("FormatRFC3339 round-trip failed: %q -> %v err=%v", got, parsed, err)
		}
	}
}
