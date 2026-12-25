package alerts

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func TestPropertyValidateRuleRejectsMalformedAndClampsRepeatHours(t *testing.T) {
	rng := rand.New(rand.NewPCG(12121, 1))
	regions := []string{"cn", "US", "ua", "kz", "jp"}
	kinds := []string{"price", "pct", "historic_low", "new_low"}
	modes := []string{"once", "cooldown", "always"}

	for i := 0; i < 250; i++ {
		reg := regions[rng.IntN(len(regions))]
		kind := kinds[rng.IntN(len(kinds))]
		mode := modes[rng.IntN(len(modes))]
		val := rng.IntN(50000) + 1
		if kind == "pct" {
			val = rng.IntN(100) + 1
		}
		rawHours := rng.IntN(200)
		rule, err := ValidateRule(map[string]any{
			"appid":       int64(rng.IntN(900000) + 10),
			"region":      reg,
			"targetType":  kind,
			"targetValue": val,
			"repeatMode":  mode,
			"repeatHours": rawHours,
		})
		if err != nil {
			t.Fatalf("valid rule rejected: %v", err)
		}
		if rule["region"] == reg && reg != "US" {
			t.Fatalf("region not uppercased: %v", rule["region"])
		}
		if rh, _ := rule["repeatHours"].(float64); rh < 1 {
			t.Fatalf("repeatHours must clamp >= 1, got %v", rh)
		}
	}

	// Huge repeatHours (overflowing time.Duration in ns) must be accepted cleanly without overflow errors.
	huge, err := ValidateRule(map[string]any{
		"appid":       int64(620),
		"region":      "US",
		"targetType":  "pct",
		"targetValue": 50,
		"repeatMode":  "cooldown",
		"repeatHours": 1000000000,
	})
	if err != nil {
		t.Fatalf("huge repeatHours should validate cleanly: %v", err)
	}
	if rh, _ := huge["repeatHours"].(float64); rh != 1000000000 {
		t.Fatalf("unexpected repeatHours: %v", huge["repeatHours"])
	}

	// Invalid inputs must always be rejected.
	badCases := []map[string]any{
		{"appid": 0, "region": "CN", "targetType": "price", "targetValue": 100},
		{"appid": 620, "region": "ZZ", "targetType": "price", "targetValue": 100},
		{"appid": 620, "region": "CN", "targetType": "unknown", "targetValue": 100},
		{"appid": 620, "region": "CN", "targetType": "pct", "targetValue": 101},
		{"appid": 620, "region": "CN", "targetType": "price", "targetValue": -5},
		{"appid": 620, "region": "CN", "targetType": "price", "targetValue": 12.5},
		{"appid": 620, "region": "CN", "targetType": "price", "targetValue": 100, "repeatMode": "bad"},
		{"appid": 620, "region": "CN", "targetType": "price", "targetValue": 100, "config": "not_an_object"},
		{"appid": 620, "region": "CN", "targetType": "price", "targetValue": 100, "config": map[string]any{"windowDays": 120}},
		{"appid": 620, "region": "CN", "targetType": "price", "targetValue": 100, "config": map[string]any{"currency": "XXX"}},
	}
	for idx, bc := range badCases {
		if _, err := ValidateRule(bc); err == nil {
			t.Fatalf("bad case #%d should have failed: %+v", idx, bc)
		}
	}
}

func TestPropertyEvaluateRuleLowVsNewLowAndGateConditions(t *testing.T) {
	rng := rand.New(rand.NewPCG(12121, 2))
	for i := 0; i < 300; i++ {
		baseLow := int64(rng.IntN(10000) + 500)
		price := int64(rng.IntN(15000) + 100)
		discount := int64(rng.IntN(95))
		subID := int64(rng.IntN(50000) + 1)

		cur := map[string]any{
			"status":       "ok",
			"price":        price,
			"cnyFen":       price,
			"currency":     "CNY",
			"discount":     discount,
			"subId":        subID,
			"currentKnown": true,
			"observedAt":   "2026-12-15 10:00:00",
		}
		hist := map[string]any{"baselineLow": baseLow}

		// historic_low: price <= baseLow; new_low: price < baseLow.
		resHist := EvaluateRule(map[string]any{"targetType": "historic_low"}, cur, hist)
		resNew := EvaluateRule(map[string]any{"targetType": "new_low"}, cur, hist)
		if resHist["matched"] != (price <= baseLow) {
			t.Fatalf("historic_low mismatch: price=%d base=%d got=%v", price, baseLow, resHist["matched"])
		}
		if resNew["matched"] != (price < baseLow) {
			t.Fatalf("new_low mismatch: price=%d base=%d got=%v", price, baseLow, resNew["matched"])
		}
		if price == baseLow && (resHist["matched"] != true || resNew["matched"] != false) {
			t.Fatalf("equality tie invariant violated at price==baseLow=%d", price)
		}

		// Native currency mismatch must always fail price rule.
		resMismatch := EvaluateRule(map[string]any{
			"targetType":  "price",
			"targetValue": price + 1000,
			"config":      map[string]any{"currency": "USD"},
		}, cur, hist)
		if resMismatch["matched"] != false {
			t.Fatalf("currency mismatch must not match: %+v", resMismatch)
		}

		// Missing subId / currentKnown=false / non-ok status must always block match.
		for _, mut := range []func(map[string]any){
			func(m map[string]any) { m["status"] = "missing" },
			func(m map[string]any) { m["subId"] = 0 },
			func(m map[string]any) { m["currentKnown"] = false },
			func(m map[string]any) { m["observedAt"] = "" },
		} {
			broken := copyMap(cur)
			mut(broken)
			r := EvaluateRule(map[string]any{"targetType": "pct", "targetValue": 0}, broken, hist)
			if r["matched"] != false {
				t.Fatalf("broken observation %+v should never match: %+v", broken, r)
			}
		}
	}
	_ = fmt.Sprintf("")
}
