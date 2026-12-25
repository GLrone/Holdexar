package humblechoice

import (
	"fmt"
	"testing"
)

func TestMembershipRetailAmountUsesSourceCurrency(t *testing.T) {
	for _, c := range []struct {
		raw      string
		amount   int64
		currency string
	}{
		{`"centAmount":4999,"currencyCode":"USD","fractionDigits":2`, 4999, "USD"},
		{`"centAmount":1998.9999999999998,"currencyCode":"eur"`, 1999, "EUR"},
		{`"centAmount":3000,"currencyCode":"JPY","fractionDigits":0`, 300000, "JPY"},
		{`"centAmount":3100,"currencyCode":"KWD","fractionDigits":3`, 310, "KWD"},
		{`"centAmount":3102,"currencyCode":"KWD","fractionDigits":3`, 0, ""},
		{`"centAmount":5999`, 5999, ""},
		{`"centAmount":499,"currencyCode":"?"`, 499, ""},
		{`"centAmount":499,"currencyCode":"CNY","fractionDigits":-1`, 0, ""},
	} {
		page := storePage(fmt.Sprintf(`{"headline":"Get April 2025 Humble Choice","subscriptionProducts":[{"title":"Arc","deliveryMethods":["epic"],"displayPrice":{"currentPrice":{%s}}},{"title":"Vale","deliveryMethods":["steam"],"displayPrice":{"currentPrice":{%s}}}]}`, c.raw, c.raw))
		m, err := parseMembership([]byte(page))
		if err != nil || len(m.Others) != 1 || len(m.Steam) != 1 {
			t.Fatal(m, err)
		}
		for _, g := range []platformGame{m.Others[0], m.Steam[0]} {
			if g.RetailCurrency != c.currency || (g.RetailFen == nil) != (c.amount == 0) || g.RetailFen != nil && *g.RetailFen != c.amount {
				t.Fatalf("price %s: %+v", c.raw, g)
			}
		}
	}
}

func TestMembershipPrefersCurrentCopyOverStaleMeta(t *testing.T) {
	page := storePage(`<meta name="description" content="Get November 2026 Humble Choice and more when you subscribe!">` +
		`"text":"Play DOOM: The Dark Ages & Enigma of Fear with December’s Humble Choice!"` +
		`"primaryCta":{"label":"Get December's Games"}` +
		`"id":"bootdev_december2026"` +
		`"subscriptionProducts":[{"title":"Arc","deliveryMethods":["steam"],"displayPrice":{"currentPrice":{"centAmount":1199,"currencyCode":"USD"}}}]`)
	m, err := parseMembership([]byte(page))
	if err != nil || m.Machine != "december_2026_choice" || m.Product != "December 2026" {
		t.Fatalf("stale meta must not pick November: %+v err=%v", m, err)
	}
}
