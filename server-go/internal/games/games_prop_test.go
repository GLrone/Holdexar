package games

import (
	"encoding/json"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func TestPropertyPyFloatDivisionAndSerialization(t *testing.T) {
	rng := rand.New(rand.NewPCG(14141, 1))
	for i := 0; i < 300; i++ {
		rateVal := int64(rng.IntN(10001)) // basis points 0..10000
		got := rateRatio(&rateVal)
		if got == nil {
			t.Fatal("rateRatio returned nil for non-nil input")
		}
		// Must use float division (e.g. 9250 -> 92.5, not integer 92).
		want := float64(rateVal) / 100.0
		if float64(*got) != want {
			t.Fatalf("rateRatio(%d) = %v, want %v", rateVal, *got, want)
		}
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if rateVal%100 == 0 && !strings.HasSuffix(s, ".0") {
			t.Fatalf("whole pyFloat %d serialized as %q without .0 suffix", rateVal, s)
		}
	}
	if rateRatio(nil) != nil {
		t.Fatal("rateRatio(nil) must return nil")
	}
}

func TestPropertyPyIntAndDiffRateSortOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(14141, 2))
	for i := 0; i < 200; i++ {
		n := rng.IntN(200000) - 100000
		for _, s := range []string{
			strconv.Itoa(n),
			"  " + strconv.Itoa(n) + ".0  ",
			strconv.Itoa(n) + ".000",
		} {
			got, ok := pyInt(s)
			if !ok || got != n {
				t.Fatalf("pyInt(%q) = (%d, %v), want (%d, true)", s, got, ok, n)
			}
		}
	}
	for _, bad := range []string{"", "abc", "12.5", "1e5", "1_2_", "--1"} {
		if _, ok := pyInt(bad); ok {
			t.Fatalf("pyInt(%q) must reject invalid integer", bad)
		}
	}

	// diff_rate ORDER BY must use floating point CAST(... AS REAL) in both global and region modes.
	globalOrder := buildOrderBy("diff_rate", false)
	regionOrder := buildOrderBy("diff_rate", true)
	if !strings.Contains(globalOrder, "CAST(") || !strings.Contains(globalOrder, "AS REAL)") {
		t.Fatalf("global diff_rate sort must use REAL division: %q", globalOrder)
	}
	if !strings.Contains(regionOrder, "CAST(") || !strings.Contains(regionOrder, "AS REAL)") {
		t.Fatalf("region diff_rate sort must use REAL division: %q", regionOrder)
	}
}

func TestPropertyBetterEditionWinnerStrictWeakOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(14141, 3))
	snaps := []string{"2026-11-26 10:00:00", "2026-11-26 11:00:00", "2026-11-27 08:00:00"}
	makeRow := func() versionHistoryRow {
		var orig *int64
		if rng.IntN(4) != 0 {
			v := int64(rng.IntN(5000) + 100)
			orig = &v
		}
		return versionHistoryRow{
			subID:         int64(rng.IntN(5) + 100),
			snapshotAt:    snaps[rng.IntN(len(snaps))],
			originalPrice: orig,
		}
	}

	for i := 0; i < 400; i++ {
		currentSub := int64(102)
		a, b, c := makeRow(), makeRow(), makeRow()
		// Irreflexivity
		if betterEditionWinner(a, a, currentSub) {
			t.Fatalf("irreflexivity violated for %+v", a)
		}
		// Asymmetry
		if betterEditionWinner(a, b, currentSub) && betterEditionWinner(b, a, currentSub) {
			t.Fatalf("asymmetry violated for %+v vs %+v", a, b)
		}
		// Transitivity
		if betterEditionWinner(a, b, currentSub) && betterEditionWinner(b, c, currentSub) && !betterEditionWinner(a, c, currentSub) {
			t.Fatalf("transitivity violated for %+v > %+v > %+v", a, b, c)
		}
	}
}

func TestPropertyBuildListItemCoverageAndLowestInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(14141, 4))
	regions := []string{"CN", "US", "UA", "KZ"}
	for i := 0; i < 150; i++ {
		cnPrice := int64(rng.IntN(10000) + 500)
		uaFen := int64(rng.IntN(10000) + 200)
		minFen := min(cnPrice, uaFen)
		g := gameRow{
			appid:     int64(1000 + i),
			name:      "Game",
			minCnyFen: &minFen,
		}
		cn := &cnRow{price: &cnPrice, cnyFen: &cnPrice, discountPercent: int64(rng.IntN(80))}
		okOutcome := "success"
		failOutcome := "failed"
		prices := []priceRow{
			{appid: g.appid, regionCode: "CN", price: &cnPrice, cnyFen: &cnPrice, priceStatus: "ok", attemptOutcome: &okOutcome},
			{appid: g.appid, regionCode: "UA", price: &uaFen, cnyFen: &uaFen, priceStatus: "ok", attemptOutcome: &okOutcome},
			{appid: g.appid, regionCode: "KZ", priceStatus: "missing", attemptOutcome: &failOutcome},
		}
		item := buildListItem(g, cn, prices, regions, map[string]bool{})
		if item.LowestPriceFen == nil || *item.LowestPriceFen > cnPrice || *item.LowestPriceFen > minFen {
			t.Fatalf("LowestPriceFen invariant violated: got %v, cn=%d min=%d", item.LowestPriceFen, cnPrice, minFen)
		}
		cov := item.PriceData["coverage"].(map[string]any)
		if cov["expectedUnits"] != len(regions) || cov["success"] != 2 || cov["failed"] != 1 || cov["notAttempted"] != 1 {
			t.Fatalf("coverage math mismatch: %+v", cov)
		}
	}
}
