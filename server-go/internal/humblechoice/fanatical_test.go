package humblechoice

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fanListing = `[
 {"display_type":"book-bundle","slug":"books"},
 {"display_type":"bundle","slug":"mystery","mystery":true},
 {"display_type":"bundle","slug":"ended","available_valid_until":10},
 {"display_type":"bundle","slug":"upcoming","available_valid_from":300},
 {"display_type":"bundle","slug":"pick","type":"pick-and-mix","name":"Select","cover":"pic.jpeg",
  "available_valid_from":50,"available_valid_until":200,
  "bundle_covers":[{"slug":"game"},{"slug":"two"}],
  "bundle_tiers":[
   {"displayTotal":1,"price":{"USD":5.4,"JPY":700,"BAD":-1,"wrong":9},"products":[
    {"name":"Game","type":"game","slug":"game","drm":["steam"],"steamIdType":"app","steamId":"11"},
    {"name":"Two Games","type":"bundle","slug":"two","drm":["steam"],"steamIdType":"app","steamId":200},
    {"name":"Sold out","type":"game","slug":"sold","drm":["steam"],"steamId":22}]},
   {"displayTotal":2,"price":{"USD":8.5},"products":null}]},
 {"display_type":"bundle","slug":"fixed","type":"bundle","name":"Close Out","available_valid_until":300,
  "bundle_tiers":[
   {"displayTotal":1,"price":{"USD":3},"products":[
    {"name":"Package","type":"game","slug":"package","drm":["steam"],"steamIdType":"sub","steamId":52}]},
   {"displayTotal":2,"price":{"USD":9},"products":[
    {"name":"Duo Double Pack","type":"game","slug":"duo","drm":["steam"],"steamId":null}]}]}
]`

func TestFanaticalPublicCatalog(t *testing.T) {
	var listing, groups, packages atomic.Int32
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Path {
		case "/api/algolia/bundles":
			listing.Add(1)
			return fanListing
		case "/en/bundle/two":
			groups.Add(1)
			return `<meta name="description" content="Two Games combines Left and Right into a single bundle.">`
		case "/store":
			packages.Add(1)
			if !strings.Contains(r.URL.Query().Get("input_json"), `"packageid":52`) {
				t.Errorf("wrong package request")
			}
			return `{"response":{"store_items":[{"item_type":1,"id":52,"success":1,"included_appids":[63,64],"included_items":{"included_apps":[{"appid":63,"name":"Third"},{"appid":64,"name":"Fourth"}]}}]}}`
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			return ""
		}
	})}
	s := &Service{opts: Options{Client: client, BrowseURL: "https://example.org/store"}}
	now := time.Unix(100, 0)
	c, err := s.fanatical(t.Context(), "", now, storeSnapshot{})
	if err != nil || len(c.Items) != 2 || len(c.Failed) > 0 || len(c.ids()) != 3 {
		t.Fatal(c, err)
	}
	b := c.Items[0]
	if b.URL != fanBase+"/en/pick-and-mix/pick" || b.Image == "" || b.StartsAt != "1970-01-01T00:00:50Z" || b.EndsAt != "1970-01-01T00:03:20Z" || !b.active(now) {
		t.Fatal(b)
	}
	t1, t2 := b.Tiers[0], b.Tiers[1]
	if len(t1.Games) != 2 || t1.Pick != 1 || t2.Pick != 2 || t1.Currency != "USD" || t1.Price != 5.4 || len(t1.Prices) != 2 || t1.Prices["JPY"] != 700 || len(t2.Games) != 2 {
		t.Fatal(b)
	}
	if *t1.Games[0].AppID != 11 || t1.Games[1].AppID != nil || !t1.Games[1].Collection || t1.Games[1].ProductURL != fanBase+"/en/bundle/two" || len(t2.Games[1].Members) != 2 || t2.Games[1].Members[1].Title != "Right" {
		t.Fatal(b)
	}
	b = c.Items[1]
	first := b.Tiers[0].Games[0]
	if b.Tiers[0].Pick != 0 || len(b.Tiers[0].Games) != 1 || len(b.Tiers[1].Games) != 2 || !first.Collection || first.AppID != nil || len(first.Members) != 2 || *first.Members[0].AppID != 63 || !b.Tiers[1].Games[1].Collection || b.Tiers[1].Games[1].ProductURL != fanBase+"/en/game/duo" {
		t.Fatal(b)
	}
	c, err = s.fanatical(t.Context(), "fixed", now, storeSnapshot{})
	if err != nil || len(c.Items) != 1 || groups.Load() != 1 || packages.Load() != 2 || listing.Load() != 2 {
		t.Fatal(c, err)
	}
}

func TestFanaticalRejectsUnknownMembersAndBrokenOffers(t *testing.T) {
	var raw string
	s := &Service{opts: Options{Client: &http.Client{Transport: storeTransport(func(*http.Request) string { return raw })}}}
	if fanImage("../pic.jpeg") != "" || fanImage("https://invalid.local/cover.jpg") != "" {
		t.Fatal("untrusted asset URL")
	}
	for _, value := range []string{"[]", "null", "<html></html>", strings.Replace(fanListing, `"USD":5.4`, `"USD":0`, 1), strings.Replace(fanListing, `"displayTotal":2`, `"displayTotal":3`, 1)} {
		raw = value
		if _, err := s.fanatical(t.Context(), "pick", time.Unix(100, 0), storeSnapshot{}); err == nil {
			t.Fatal("invalid catalog accepted")
		}
	}
	for _, desc := range []string{"Combo bundles Left and Right...", "Other combines Left and Right into a single bundle.", "Combo Double Pack combines One, Two and Three into a single bundle."} {
		raw = `<meta name="description" content="` + desc + `">`
		if members := s.fanListedMembers(t.Context(), "pair", "Combo Double Pack"); len(members) != 0 {
			t.Fatal(members)
		}
	}
	raw = `<meta name="description" content="Pair 1 &amp; 2 Double Pack combines Pair and Pair 2: Test and Learn into a single bundle.">`
	if m := s.fanListedMembers(t.Context(), "pair", "Pair 1 & 2 Double Pack"); len(m) != 2 || m[1].Title != "Pair 2: Test and Learn" {
		t.Fatal(m)
	}
}

func TestFanaticalExactPackContents(t *testing.T) {
	var raw string
	s := &Service{opts: Options{Client: &http.Client{Transport: storeTransport(func(*http.Request) string { return raw })}}}
	for _, tc := range []struct {
		title, summary, first string
		count                 int
	}{
		{"Alpha One & Beta Double Pack", "Enjoy Alpha: One and Beta.", "Alpha: One", 2},
		{"Alpha One & Beta Double Pack", "Enjoy Alpha: One and Beta Special.", "", 0},
		{"Alpha One & Beta Double Pack", "Enjoy Alpha: One and Beta…", "", 0},
		{"One + Two Double Pack", "Two games", "One", 2},
		{"One + Two + Three Double Pack", "Two games", "", 0},
		{"Triple Triple Pack", "Triple Triple Pack combines A, B and C into a single bundle.", "A", 3},
		{"Party 4-Pack", "Party 4-Pack bundles A, B, C and D into one epic collection.", "A", 4},
		{"Party 9-Pack", "Party 9-Pack bundles A, B and C into one epic collection.", "", 0},
	} {
		raw = `<meta name="description" content="` + tc.summary + `">`
		got := s.fanListedMembers(t.Context(), "pair", tc.title)
		if len(got) != tc.count || (len(got) > 0 && got[0].Title != tc.first) {
			t.Errorf("%s %s: %+v", tc.title, tc.summary, got)
		}
	}
}

const fanSet = `[{"product_id":"parent","type":"bundle","name":"Set","display_type":"bundle","slug":"set","available_valid_until":400,
 "bundle_tiers":[{"price":{"USD":6},"displayTotal":2,"products":[
 {"product_id":"a","type":"bundle","name":"Mixed","slug":"mix","drm":[]},
 {"product_id":"b","type":"game","name":"Rail Double Pack","slug":"rail","drm":["steam"]}]}]}]`

const fanMixed = `{"_id":"a","type":"bundle","name":"Mixed","slug":"mix","bundles":[{"displayTotal":3,"games":[
 {"type":"game","drm":{"steam":true},"name":"Red","steam":{"type":"app","id":12}},
 {"type":"game","drm":{"steam":true},"name":"Red","steam":{"type":"app","id":12}},
 {"type":"dlc","drm":{"steam":true},"name":"Red - Extra","steam":{"type":"app","id":13}}]}]}`

const fanRail = `{"_id":"parent","name":"Set","slug":"set","type":"bundle","bundles":[{"displayTotal":2,"games":[
 {"_id":"a","name":"Mixed","type":"bundle"},
 {"_id":"b","name":"Rail Double Pack","slug":"rail","type":"game","drm":{"steam":true},
 "desc":"<p>1 Key activates the following:</p><ul><li>Rail&reg;: Free Starter Edition&nbsp;</li></ul><p>About the game</p><p>Plus two route add-ons, both compatible in Rail</p><ul><li>Rail: A &amp; B</li><li>Rail: C</li></ul>"}]}]}`

func TestFanaticalStructuredMembers(t *testing.T) {
	catalog, mixed, rail := fanSet, fanMixed, fanRail
	s := &Service{opts: Options{Client: &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Path {
		case "/api/algolia/bundles":
			return catalog
		case "/api/products-group/mix/en":
			return mixed
		case "/api/products-group/set/en":
			return rail
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			return ""
		}
	})}}}
	read := func(previous storeSnapshot) storeSnapshot {
		t.Helper()
		result, err := s.fanatical(t.Context(), "", time.Unix(100, 0), previous)
		if err != nil || len(result.Items) != 1 || len(result.Items[0].Tiers[0].Games) != 2 {
			t.Fatal(result, err)
		}
		return result
	}
	first := read(storeSnapshot{})
	picks := first.Items[0].Tiers[0].Games
	g := picks[0]
	if g.ProductID != "a" || g.Platform != "steam" || g.AppID != nil || len(first.ids()) != 2 || len(g.Members) != 3 || *g.Members[2].AppID != 13 {
		t.Fatal(g)
	}
	g = picks[1]
	if g.ProductURL != first.Items[0].URL || len(g.Members) != 3 || g.Members[0].Title != "Rail®: Free Starter Edition" || g.Members[1].Title != "Rail: A & B" || g.Members[2].Title != "Rail: C" {
		t.Fatal(g)
	}
	for _, value := range []string{
		strings.Replace(fanMixed, `"_id":"a"`, `"_id":"other"`, 1),
		strings.Replace(fanMixed, `"slug":"mix"`, `"slug":"other"`, 1),
		strings.Replace(fanMixed, `"displayTotal":3`, `"displayTotal":4`, 1),
		strings.Replace(fanMixed, `"steam":true`, `"steam":false`, 1),
		strings.Replace(fanMixed, `"type":"app"`, `"type":"sub"`, 1),
	} {
		mixed = value
		rail = strings.Replace(fanRail, "<li>Rail: C</li>", "", 1)
		for _, g := range read(storeSnapshot{}).Items[0].Tiers[0].Games {
			if len(g.Members) > 0 {
				t.Fatalf("incomplete or foreign group accepted: %+v", g)
			}
		}
	}
	for _, value := range []string{"", "null", "{}"} {
		mixed, rail = value, value
		if got := read(first); len(got.ids()) != 2 {
			t.Fatal("confirmed members lost", got)
		}
	}
	catalog = strings.Replace(fanSet, `"product_id":"a"`, `"product_id":"other"`, 1)
	if got := read(first); len(got.ids()) != 0 {
		t.Fatal("different product reused", got)
	}
}

func TestFanEditionLookup(t *testing.T) {
	entries := fanEditions()
	if len(entries) == 0 {
		t.Fatal("empty product index")
	}
	for id, entry := range entries {
		if id == "" || entry.Image == "" || entry.ProductURL == "" || entry.Title == "" || len(entry.Members) < 2 {
			t.Fatal(entry.Title)
		}
		for _, m := range entry.Members {
			if m.Title == "" || m.Platform != "steam" || (m.AppID != nil && *m.AppID <= 0) {
				t.Fatal(m)
			}
		}
		original := storeGame{ProductID: id, Title: entry.Title, Image: entry.Image, ProductURL: entry.ProductURL}
		got := original
		restoreFanMembers(&got, nil)
		if !got.SavedMembers || len(got.Members) != len(entry.Members) {
			t.Fatal(id)
		}
		got.Members[0].Title = "changed"
		if entry.Members[0].Title == "changed" {
			t.Fatal("shared members")
		}
		for _, alter := range []func(*storeGame){func(g *storeGame) { g.Image += "2" }, func(g *storeGame) { g.ProductID += "2" }, func(g *storeGame) { g.Title += "2" }, func(g *storeGame) { g.ProductURL += "2" }} {
			other := original
			alter(&other)
			restoreFanMembers(&other, nil)
			if other.SavedMembers || len(other.Members) > 0 {
				t.Fatal("unrelated product")
			}
		}
	}
}
