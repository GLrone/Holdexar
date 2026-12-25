package humblechoice

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const gmgTestPage = `<meta property="og:title" content="Launch | Green Man Gaming">
<meta property="og:url" content="https://bundles.greenmangaming.com/bundles/launch/">
<meta property="og:image" content="https://media.greenmangamingbundles.com/images/cover">
<span class="type">game bundle</span><span id="bundle-end-timestamp">1799776800000</span>
<figure class="bundle-item" hx-vals='{"tier_name":"Final"}'><strong class="game-title">First + Second + OST</strong><span>Steam</span></figure>
<figure class="bundle-item" hx-vals='{"tier_name":"Start"}'><img src="https://media.greenmangamingbundles.com.invalid/mismatch"><strong class="game-title">New Game+</strong><span>Steam</span></figure>
<figure class="bundle-item" hx-vals='{"tier_name":"Middle"}'><strong class="game-title">New &amp; Old Collection</strong><span>Steam</span></figure>
<input name="currency_code" value="USD">
<label data-bundle-radio-card><input name="amount" value="start:1.25"><span class="bundle-type">Start</span><small>1 Item</small></label>
<label data-bundle-radio-card><input name="amount" value="middle:4"><span class="bundle-type">Middle</span><small>2 Items</small></label>
<label data-bundle-radio-card><input name="amount" value="final:10"><span class="bundle-type">Final</span><small>3 Items</small></label>
<label><input name="amount" value="custom"></label>`

func TestGMGTiersAndCollections(t *testing.T) {
	b, err := parseGMGDetail([]byte(gmgTestPage), "launch")
	if err != nil || b.Image == "" || b.Title != "Launch" || b.EndsAt != "2027-01-12T18:00:00Z" || len(b.Tiers) != 3 {
		t.Fatal(b, err)
	}
	for i, level := range b.Tiers {
		if level.Currency != "USD" || level.Price != []float64{1.25, 4, 10}[i] || len(level.Games) != i+1 || level.Games[0].Title != "New Game+" {
			t.Fatal(level)
		}
	}
	games := b.Tiers[2].Games
	if games[0].Collection || games[0].Image != "" || !games[1].Collection || games[1].Title != "New & Old Collection" || len(games[1].Members) > 0 || !games[2].Collection {
		t.Fatal(games)
	}
	if m := games[2].Members; len(m) != 3 || m[1].Title != "Second" || m[1].Platform != "steam" || m[2].Platform != "extra" {
		t.Fatal(m)
	}
	for _, p := range [][2]string{{"bundles/launch", "bundles/other"}, {"1799776800000", "missing"}, {"USD", "xxx"}, {"2 Items", "3 Items"}, {"middle:4", "middle:1"}, {"final:10", "final:+Inf"}, {"tier_name", "tierName"}, {"1 Item", "0 Items"}} {
		if _, err := parseGMGDetail([]byte(strings.ReplaceAll(gmgTestPage, p[0], p[1])), "launch"); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
}

func TestGMGListingsAndRefresh(t *testing.T) {
	raw := `<p>Recommended <a href="https://bundles.greenmangaming.com/bundles/launch/?ref=abc">Launch</a></p>
 <p>Ended yesterday<a href="https://www.greenmangamingbundles.com/bundles/old/">Old</a></p>
 <a href="https://bundles.greenmangaming.com.example/bundles/wrong/">Wrong host</a>
 <a href="https://bundles.greenmangaming.com/bundles/../move/">Wrong path</a>`
	if slugs := gmgListings([]byte(raw), false); !slices.Equal(slugs, []string{"launch"}) {
		t.Fatal(slugs)
	}
	db, gate := humbleDB(t)
	var calls, details atomic.Int32
	var broken atomic.Bool
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Host + r.URL.Path {
		case "www.greenmangaming.com/bundles/":
			calls.Add(1)
			return "<title>Client Challenge</title>"
		case "gamebundleguardian.com/":
			return `<a href="/bundle/launch">Green Man Gaming</a><a href="/bundle/other">Other</a>`
		case "www.dekudeals.com/bundles":
			return `<div data-page="incomplete"></div>`
		case "gamebundleguardian.com/rss.xml":
			return `<rss><channel><item><link>https://gamebundleguardian.com/bundle/launch</link><description>Green Man Gaming</description></item><item><link>https://gamebundleguardian.com/bundle/ebook</link><description>Green Man Gaming</description></item></channel></rss>`
		case "bundles.greenmangaming.com/bundles/launch/":
			details.Add(1)
			if broken.Load() {
				return "<title>Not found</title>"
			}
			return gmgTestPage
		case "bundles.greenmangaming.com/bundles/ebook/":
			return strings.NewReplacer("game bundle", "book bundle", "bundles/launch", "bundles/ebook").Replace(gmgTestPage)
		case "store.steampowered.com/api/storesearch":
			return `{"items":[{"id":1,"name":"First"},{"id":2,"name":"Second"},{"id":3,"name":"New Game+"}]}`
		}
		t.Errorf("unexpected %v", r.URL)
		return ""
	})}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ctx := t.Context()
	s := New(db, gate, Options{Client: client, Now: func() time.Time { return now }})
	defer s.Close(ctx)
	shop := s.stores["gmg"]
	if n, failed, err := shop.refreshStore(ctx, ""); err != nil || n != 1 || len(failed) != 0 || details.Load() != 1 {
		t.Fatal(n, failed, err, details.Load())
	}
	broken.Store(true)
	if _, _, err := shop.refreshStore(ctx, "launch"); err == nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	before, err := shop.readStore(ctx, db)
	if err != nil || len(before.Items) != 1 || len(before.ids()) != 3 {
		t.Fatal(before, err)
	}
	broken.Store(false)
	now = now.AddDate(1, 0, 0)
	if n, _, err := shop.refreshStore(ctx, ""); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	after, err := shop.readStore(ctx, db)
	if err != nil || after.Items == nil || len(after.Items) != 0 {
		t.Fatal(after, err)
	}
}

func TestGMGDiscoversAcrossSourcesAndOfficialRecommendations(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	listing := map[string]string{
		"www.greenmangaming.com/bundles/": `<a href="https://bundles.greenmangaming.com/bundles/launch/">Launch</a>`,
		"gamebundleguardian.com/":         `<a href="/bundle/launch">Green Man Gaming</a><a href="/bundle/index">Green Man Gaming</a>`,
		"gamebundleguardian.com/rss.xml":  `<rss><channel><item><link>https://gamebundleguardian.com/bundle/feed/?ref=site</link><description>Green Man Gaming</description></item></channel></rss>`,
		"www.dekudeals.com/bundles":       `<div data-page='{"props":{"bundles":[{"store":"green_man_gaming_bundles","slug":"latest"},{"store":"green_man_gaming_bundles","slug":"launch"},{"store":"green_man_gaming_bundles","slug":"../bad"},{"store":"other","slug":"other"}]}}'></div>`,
	}
	links := map[string]string{
		"launch": `<a href="https://bundles.greenmangaming.com/bundles/book/?utm_term=recommendation_launch">next</a>`,
		"book":   `<a href="https://bundles.greenmangaming.com/bundles/hidden/">next</a><a href="/bundles/hidden/">again</a>`,
		"hidden": `<a href="/bundles/book/">cycle</a><a href="/bundles/retry/">more</a>`,
	}
	var mu sync.Mutex
	counts := map[string]int{}
	failed := "retry"
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Host {
		case "www.greenmangaming.com", "gamebundleguardian.com", "www.dekudeals.com":
			return listing[r.URL.Host+r.URL.Path]
		case "store.steampowered.com":
			return `{"items":[{"id":1,"name":"First"},{"id":2,"name":"Second"},{"id":3,"name":"New Game+"}]}`
		case "bundles.greenmangaming.com":
			key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/bundles/"), "/")
			mu.Lock()
			counts[key]++
			mu.Unlock()
			if key == failed {
				return `<title>Client Challenge</title><a href="/bundles/untrusted/">next</a>`
			}
			page := strings.ReplaceAll(gmgTestPage, "bundles/launch", "bundles/"+key)
			if key == "book" {
				page = strings.Replace(page, "game bundle", "book bundle", 1)
			}
			return page + links[key]
		}
		t.Errorf("unexpected %v", r.URL)
		return ""
	})}
	s := New(db, gate, Options{Client: client, Now: func() time.Time { return now }})
	defer s.Close(ctx)
	shop := s.stores["gmg"]
	if n, failures, err := shop.refreshStore(ctx, ""); err != nil || n != 5 || !slices.Equal(failures, []string{"retry"}) {
		t.Fatal(n, failures, err, counts)
	}
	for _, key := range []string{"launch", "index", "feed", "latest", "book", "hidden", "retry"} {
		if counts[key] != 1 || len(counts) != 7 {
			t.Fatal(counts)
		}
	}
	clear(listing)
	clear(links)
	failed = "launch"
	now = now.Add(time.Hour)
	if n, failures, err := shop.refreshStore(ctx, ""); err != nil || n != 5 || !slices.Equal(failures, []string{"launch"}) {
		t.Fatal(n, failures, err, counts)
	}
	saved, err := shop.readStore(ctx, db)
	if err != nil || len(saved.Items) != 6 || saved.Items[4].Slug != "launch" || saved.Items[4].UpdatedAt == saved.UpdatedAt || saved.Items[5].Slug != "retry" {
		t.Fatal(saved, err)
	}
}

func TestGMGOnlyVerifiedExpiryRemovesSingleBundle(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	page := gmgTestPage
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Host {
		case "www.greenmangaming.com":
			return `<a href="https://bundles.greenmangaming.com/bundles/launch/">Launch</a>`
		case "bundles.greenmangaming.com":
			return page
		}
		return ""
	})}
	s := New(db, gate, Options{Client: client, Now: func() time.Time { return now }})
	defer s.Close(ctx)
	shop := s.stores["gmg"]
	if n, _, err := shop.refreshStore(ctx, ""); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	expired := strings.Replace(gmgTestPage, `<span id="bundle-end-timestamp">`, `<span class="expired-banner">`, 1)
	page = strings.Replace(expired, "bundles/launch", "bundles/other", 1)
	if _, _, err := shop.refreshStore(ctx, "launch"); err == nil {
		t.Fatal("accepted another bundle's expiry")
	}
	page = expired
	if n, _, err := shop.refreshStore(ctx, "launch"); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if saved, err := shop.readStore(ctx, db); err != nil || len(saved.Items) != 0 {
		t.Fatal(saved, err)
	}
}

func TestGMGRecoversUnlistedCandidatesAndPreservesOnlyFailedBundles(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	listing := `<a href="/bundles/launch/">Launch</a><a href="/bundles/second/">Second</a>`
	pages := map[string]string{}
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		if r.URL.Host == "www.greenmangaming.com" {
			return listing
		}
		return pages[r.URL.Path]
	})}
	s := New(db, gate, Options{Client: client, Now: func() time.Time { return now }})
	defer s.Close(ctx)
	shop := s.stores["gmg"]
	if n, failed, err := shop.refreshStore(ctx, ""); err == nil || n != 0 || len(failed) != 2 {
		t.Fatal(n, failed, err)
	}
	listing = ""
	pages["/bundles/launch/"] = gmgTestPage
	pages["/bundles/second/"] = strings.Replace(gmgTestPage, "bundles/launch", "bundles/second", 1)
	if n, failed, err := shop.refreshStore(ctx, ""); err != nil || n != 2 || len(failed) != 0 {
		t.Fatal(n, failed, err)
	}
	pages["/bundles/launch/"] = strings.Replace(gmgTestPage, "1799776800000", "1797000000000", 1)
	pages["/bundles/second/"] = ""
	if n, failed, err := shop.refreshStore(ctx, ""); err != nil || n != 0 || !slices.Equal(failed, []string{"second"}) {
		t.Fatal(n, failed, err)
	}
	if saved, err := shop.readStore(ctx, db); err != nil || len(saved.Items) != 1 || saved.Items[0].Slug != "second" {
		t.Fatal(saved, err)
	}
}
