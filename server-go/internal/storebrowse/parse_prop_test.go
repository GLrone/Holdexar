package storebrowse

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func TestPropertyParseOptionsDefaultGroupFallbackAndDiscountMath(t *testing.T) {
	rng := rand.New(rand.NewPCG(3031, 1))
	for i := 0; i < 250; i++ {
		orig := int64(rng.IntN(50000) + 100)
		price := int64(rng.IntN(int(orig)) + 1)
		subID := int64(rng.IntN(900000) + 1000)
		group := "non_default_pack"
		if rng.IntN(2) == 0 {
			group = ""
		}

		// Even when default group entries are absent or invalid, valid purchase_options must fall back cleanly instead of returning empty/locked.
		item := Item{
			"success": 1,
			"visible": true,
			"name":    "Sample Game",
			"purchase_options": []any{
				map[string]any{"package_group": "default", "packageid": 0, "bundleid": 0},
				map[string]any{
					"package_group":           group,
					"packageid":               subID,
					"purchase_option_name":    "Sample Game - Deluxe Edition",
					"final_price_in_cents":    price,
					"original_price_in_cents": orig,
				},
			},
		}

		opts := ParseOptions(item, "Sample Game")
		if len(opts) != 1 {
			t.Fatalf("expected 1 fallback option, got %d (%+v)", len(opts), opts)
		}
		o := opts[0]
		if o.SubID != subID {
			t.Fatalf("SubID mismatch: got %d, want %d", o.SubID, subID)
		}
		if o.Discount < 0 || o.Discount > 100 {
			t.Fatalf("discount out of bounds [0,100]: %d", o.Discount)
		}
		if orig > price {
			want := int64(math.RoundToEven(float64(orig-price) / float64(orig) * 100))
			if o.Discount != want {
				t.Fatalf("discount math mismatch: orig=%d price=%d got=%d want=%d", orig, price, o.Discount, want)
			}
		}

		status, evalOpts := Evaluate(item, "Sample Game")
		if status != "ok" || len(evalOpts) != 1 {
			t.Fatalf("expected ok status with 1 option, got status=%q len=%d", status, len(evalOpts))
		}
	}
}

func TestPropertyEvaluateAndPriceRowsStateInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(3031, 2))
	regions := []string{"cn", "us", "ua", "kz", "jp", "tr"}

	for i := 0; i < 200; i++ {
		cc := regions[rng.IntN(len(regions))]
		appid := int64(rng.IntN(900000) + 10)
		mode := rng.IntN(4)

		switch mode {
		case 0: // Country restricted or invisible or failed -> always locked.
			item := Item{
				"success":                            1,
				"visible":                            true,
				"unvailable_for_country_restriction": true,
				"purchase_options": []any{
					map[string]any{"packageid": int64(100 + i), "final_price_in_cents": int64(1999)},
				},
			}
			if rng.IntN(2) == 0 {
				item["unvailable_for_country_restriction"] = false
				item["visible"] = false
			}
			status, opts := Evaluate(item, "Restricted")
			if status != "locked" || len(opts) != 0 {
				t.Fatalf("expected locked for restricted/invisible item, got %q %v", status, opts)
			}
			rows, rowStatus := PriceRows(appid, cc, "USD", item, "Restricted")
			if rowStatus != "locked" || len(rows) != 1 || *rows[0].RegionCode != strings.ToUpper(cc) {
				t.Fatalf("expected single uppercase locked PriceRow, got status=%q rows=%+v", rowStatus, rows)
			}

		case 1: // Free promo -> Price == 0 and Discount == 100 when omitted.
			orig := int64(rng.IntN(10000) + 100)
			endTS := int64(1800000000 + rng.IntN(100000))
			item := Item{
				"success":             1,
				"visible":             true,
				"is_free_temporarily": true,
				"purchase_options": []any{
					map[string]any{
						"packageid":               int64(200 + i),
						"final_price_in_cents":    int64(0),
						"original_price_in_cents": orig,
						"free_to_keep_ends":       endTS,
					},
				},
			}
			rows, status := PriceRows(appid, cc, "USD", item, "Promo")
			if status != "free_promo" || len(rows) != 1 {
				t.Fatalf("expected 1 free_promo row, got status=%q len=%d", status, len(rows))
			}
			if rows[0].Price == nil || *rows[0].Price != 0 || *rows[0].DiscountPercent != 100 {
				t.Fatalf("free_promo row invariant violated: %+v", rows[0])
			}
			if rows[0].PromoEndTS == nil || *rows[0].PromoEndTS != endTS {
				t.Fatalf("free_promo PromoEndTS mismatch: got %v want %d", rows[0].PromoEndTS, endTS)
			}

		case 2: // Permanent free -> free status, zero price, zero discount.
			item := Item{"success": 1, "visible": true, "is_free": true}
			rows, status := PriceRows(appid, cc, "USD", item, "F2P")
			if status != "free" || len(rows) != 1 || *rows[0].Price != 0 || *rows[0].SteamAnswer != "free" {
				t.Fatalf("free row invariant violated: status=%q rows=%+v", status, rows)
			}

		case 3: // Paid package options filter out bundles when standalone packages exist.
			item := Item{
				"success": 1,
				"visible": true,
				"name":    "Paid Game",
				"purchase_options": []any{
					map[string]any{
						"bundleid":                int64(500 + i),
						"purchase_option_name":    "Paid Game Bundle",
						"final_price_in_cents":    int64(3999),
						"original_price_in_cents": int64(3999),
						"must_purchase_as_set":    rng.IntN(2) == 0,
					},
					map[string]any{
						"packageid":               int64(600 + i),
						"purchase_option_name":    "Paid Game",
						"final_price_in_cents":    int64(1999),
						"original_price_in_cents": int64(1999),
					},
				},
			}
			rows, status := PriceRows(appid, cc, "USD", item, "Paid Game")
			if status != "ok" || len(rows) != 1 || *rows[0].IsBundle {
				t.Fatalf("expected bundle excluded when package exists: status=%q rows=%+v", status, rows)
			}
			discoveries := BundleDiscoveries(item)
			if len(discoveries) != 1 || discoveries[0].BundleID != int64(500+i) {
				t.Fatalf("BundleDiscoveries should include bundleid and skip matching base package name: %+v", discoveries)
			}
		}
	}
}

func TestPropertyBuildGameReviewAndReleaseSanity(t *testing.T) {
	rng := rand.New(rand.NewPCG(3031, 3))
	now := time.Now().UTC()
	for i := 0; i < 150; i++ {
		count := int64(rng.IntN(50000) + 1)
		pct := int64(rng.IntN(100) + 1)
		item := Item{
			"type": 0,
			"name": "Test Game",
			"reviews": map[string]any{
				"summary_filtered": map[string]any{
					"review_count":     count,
					"percent_positive": pct,
				},
			},
		}
		g, ok := BuildGame(int64(1000+i), item, item, nil, now)
		if !ok || g.PositiveRate == nil || *g.PositiveRate != pct*100 {
			t.Fatalf("expected PositiveRate=%d, got %v", pct*100, g.PositiveRate)
		}
		if g.PositiveReviews == nil || *g.PositiveReviews < 0 || *g.PositiveReviews > count {
			t.Fatalf("PositiveReviews out of [0, count]: %v vs %d", g.PositiveReviews, count)
		}
	}
}
