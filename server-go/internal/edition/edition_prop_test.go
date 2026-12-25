package edition

import (
	"fmt"
	mathrand "math/rand"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/quick"
)

func TestPropertyClassifyNeverPanicsAndNonEmptyKey(t *testing.T) {
	cfg := &quick.Config{MaxCount: 400, Rand: mathrand.New(mathrand.NewSource(101))}
	if err := quick.Check(func(opt, nameEn string, isBundle bool) bool {
		info := Classify(opt, nameEn, isBundle)
		if info.EditionKey == "" {
			return false
		}
		if isBundle && cleanOptionTitle(opt) == "" && info.EditionKey != "bundle" {
			return false
		}
		return true
	}, cfg); err != nil {
		t.Fatalf("Classify property failed: %v", err)
	}

	if err := quick.Check(func(suffix string, isGoldHint, isBundle bool) bool {
		info := ClassifySuffix(suffix, isGoldHint, isBundle)
		if info.EditionKey == "" {
			return false
		}
		if isBundle && info.EditionKey != "bundle" {
			return false
		}
		return true
	}, cfg); err != nil {
		t.Fatalf("ClassifySuffix property failed: %v", err)
	}
}

func TestPropertyStandardNormalizationAndSuffixStripping(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 1))
	titles := []string{"Anno 2205", "Far Cry 4", "Cyberpunk 2077", "Hearts of Iron IV", "Persona 5 Royal", "Sekiro"}
	standardForms := []string{"", "Standard Edition", "Standard Digital Edition", "标准版", "Steam Edition"}
	regionTags := []string{"(WW)", "(EMEA)", "(RU/CIS)", "[non-JAPAN]", "(Low Violence)", "(Global)", "RU/CIS"}
	langTags := []string{"(EN/CN)", "(English/Japanese)", "[English/French]"}
	bonusTags := []string{"with Pre-purchase Bonus", "- Pre-Purchase Bonus", "(Pre-Purchase)"}
	priceTails := []string{"- ¥ 68.00", "- $19.99", "- 49,99€", "- 1299 RUB"}

	for i := 0; i < 300; i++ {
		base := titles[rng.IntN(len(titles))]
		std := standardForms[rng.IntN(len(standardForms))]
		opt := base
		if std != "" {
			opt += " - " + std
		}
		if rng.IntN(2) == 0 {
			opt += " " + bonusTags[rng.IntN(len(bonusTags))]
		}
		var expectedRegions []string
		if rng.IntN(2) == 0 {
			rt := regionTags[rng.IntN(len(regionTags))]
			opt += " " + rt
			expectedRegions = append(expectedRegions, normalizeRegionVariant(rt))
		}
		if rng.IntN(2) == 0 {
			opt += " " + langTags[rng.IntN(len(langTags))]
		}
		if rng.IntN(2) == 0 {
			opt += " " + priceTails[rng.IntN(len(priceTails))]
		}
		info := Classify(opt, base, false)
		if info.EditionKey != "standard" {
			t.Fatalf("expected standard for %q (base %q), got key=%q label=%q", opt, base, info.EditionKey, info.EditionLabel)
		}
		if info.EditionLabel != "" {
			t.Fatalf("expected empty EditionLabel for standard %q, got %q", opt, info.EditionLabel)
		}
		for _, er := range expectedRegions {
			if !strings.Contains(info.RegionVariant, er) {
				t.Fatalf("expected region variant %q preserved for %q, got %q", er, opt, info.RegionVariant)
			}
		}
	}
}

func TestPropertyHTMLStrippingAndUnescapedText(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 2))
	editions := []struct {
		suffix string
		key    string
		label  string
	}{
		{"Deluxe Edition", "deluxe", "Deluxe Edition"},
		{"Ultimate Edition", "ultimate", "Ultimate Edition"},
		{"Gold Edition", "gold", "Gold Edition"},
		{"Complete Edition", "complete", "Complete Edition"},
	}

	for i := 0; i < 200; i++ {
		ed := editions[rng.IntN(len(editions))]
		base := fmt.Sprintf("Love%sGame %d", func() string {
			if rng.IntN(2) == 0 {
				return "<3 "
			}
			return " &amp; "
		}(), i)
		wrapped := fmt.Sprintf("%s<span>promo &amp; extra</span><br/>%s&nbsp;-&nbsp;$29.99", base, ed.suffix)
		cleaned := cleanOptionTitle(wrapped)
		if strings.Contains(cleaned, "promo") || strings.Contains(cleaned, "<span>") || strings.Contains(cleaned, "<br") {
			t.Fatalf("HTML tag/span leaked in cleanOptionTitle(%q) -> %q", wrapped, cleaned)
		}
		if strings.Contains(cleaned, "$29.99") {
			t.Fatalf("price tail leaked in cleanOptionTitle(%q) -> %q", wrapped, cleaned)
		}
		if strings.Contains(base, "<3") && !strings.Contains(cleaned, "<3") {
			t.Fatalf("unescaped <3 lost in cleanOptionTitle(%q) -> %q", wrapped, cleaned)
		}

		// When nameEn matches the cleaned base, Classify yields the canonical edition.
		plainBase := stripOptionHTML(base)
		info := Classify(plainBase+" - "+ed.suffix+"<span>ignored</span> - ¥ 98.00", plainBase, false)
		if info.EditionKey != ed.key || info.EditionLabel != ed.label {
			t.Fatalf("expected (%q, %q), got (%q, %q)", ed.key, ed.label, info.EditionKey, info.EditionLabel)
		}
	}
}

func TestPropertyCommercialLicenseNeverGoldAndUpgradesFlagged(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 3))
	upgrades := []string{
		"Deluxe Upgrade", "Season Pass", "4-Pack", "Two Pack",
		"Commercial License", "Gold Edition Commercial License", "Subscription (3 Months)",
	}
	for i := 0; i < 150; i++ {
		u := upgrades[rng.IntN(len(upgrades))]
		base := fmt.Sprintf("TestTitle %d", i)
		opt := base + " - " + u
		info := Classify(opt, base, false)
		if !info.IsUpgrade {
			t.Fatalf("expected IsUpgrade=true for %q, got %+v", opt, info)
		}
		if strings.Contains(strings.ToLower(u), "commercial license") && info.IsGold {
			t.Fatalf("commercial license must never be IsGold=true: %q -> %+v", opt, info)
		}
	}
}

func TestPropertyGoldEditionCanonical(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 4))
	forms := []string{"Gold Edition", "黄金版", "Gold", "gold edition"}
	for i := 0; i < 120; i++ {
		f := forms[rng.IntN(len(forms))]
		base := fmt.Sprintf("Game %d", i)
		info := Classify(base+" - "+f, base, false)
		if info.EditionKey != "gold" || info.EditionLabel != "Gold Edition" || !info.IsGold {
			t.Fatalf("expected canonical Gold Edition for %q, got %+v", f, info)
		}
	}
}
