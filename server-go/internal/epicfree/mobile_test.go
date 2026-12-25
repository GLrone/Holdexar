package epicfree

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type mobileTestTransport func(*http.Request) (*http.Response, error)

func (f mobileTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func mobileFixture(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

const mobileDiscoverPath = "/api/v2/public/discover/home"

func mobileClaimFixture(namespace, id, price, end string) string {
	return fmt.Sprintf(`{"data":[{"content":{"purchase":[
		{"purchaseType":"Claim","price":{"decimalPrice":%s},"purchasePayload":{"offerId":%q,"sandboxId":%q},"discount":{"discountEndDate":%q}},
		{"purchaseType":"Purchase","price":{"decimalPrice":0},"purchasePayload":{"offerId":"purchase","sandboxId":%q}},
		{"purchaseType":"Claim","price":{"decimalPrice":null},"purchasePayload":{"offerId":"unknown-price","sandboxId":%q}},
		{"purchaseType":"Claim","price":{"decimalPrice":0},"purchasePayload":{"offerId":"malformed&offers=extra","sandboxId":%q}}
	]}}]}`, price, id, namespace, end, namespace, namespace, namespace)
}

func mobileFeedFixture(title string) string {
	return fmt.Sprintf(`[{"title":%q,"type":"Game","status":"Active","description":"Free on the Epic Games Store App.",
		"published_date":"2026-10-08 11:12:47","end_date":"2026-10-15 23:59:00","worth":"$5.99","image":"https://www.gamerpower.com/offers/example.jpg"}]`,
		title+" (Mobile) Giveaway")
}

func mobileDiscoverPage(start, total int, modules ...string) string {
	return fmt.Sprintf(`{"data":[%s],"paging":{"count":10,"start":%d,"total":%d}}`, strings.Join(modules, ","), start, total)
}

func mobileDiscoverModule(kind string, offers ...string) string {
	return fmt.Sprintf(`{"type":%q,"topicId":"mobile-android-%s","offers":[%s]}`, kind, kind, strings.Join(offers, ","))
}

func mobileDiscoverOffer(id, namespace, title, slug, image string) string {
	content, _ := json.Marshal(map[string]any{
		"title": title, "mapping": map[string]string{"slug": slug}, "media": map[string]any{"card16x9": map[string]string{"imageSrc": image}},
	})
	return fmt.Sprintf(`{"offerId":%q,"sandboxId":%q,"content":%s}`, id, namespace, content)
}

const mobileFeaturedModule = `{"type":"featured","topicId":"mobile-android-carousel","offers":[
	{"offerId":"5961c618","sandboxId":"76861c87","content":{"title":"Horn","mapping":{"slug":"horn-android-5df7e3"},"media":{"card16x9":{"imageSrc":"https://cdn1.epicgames.com/horn.jpg"}}}}]}`

const mobileOfficialCover = "https://cdn1.epicgames.com/spt-assets/1d79a822/the-dark-meadow-3r302.jpg"

func TestMobileDiscoveryPrefersOfficialMobileCatalog(t *testing.T) {
	for _, tc := range []struct {
		name, title, namespace, id, price, slug, image, feedTitle, url, end, worth, cover string
		direct                                                                            bool
	}{
		{"checkout", "The Dark Meadow", "83a179f6", "ee3b1ca0", `"0"`, "the-dark-meadow-android-a2569a", mobileOfficialCover, "The Dark Meadow",
			"https://store.epicgames.com/purchase?offers=1-83a179f6-ee3b1ca0&offers=1-83a179f6-ee3b1ca0-ios", "2026-10-15", "$5.99", mobileOfficialCover, true},
		{"product page", "Doomsday Hunters", "52843b5c", "d2066740", `499`, "doomsday-hunters-android-1b2c3d", mobileOfficialCover, "Doomsday Hunters",
			"https://store.epicgames.com/p/doomsday-hunters-android-1b2c3d", "2026-10-15", "$5.99", mobileOfficialCover, true},
		{"feed names another game", "Example", "sandbox", "mobile-offer", `499`, "example-android", "", "Other Game",
			"https://store.epicgames.com/p/example-android", "", "", "", true},
		{"feed unavailable", "Example", "sandbox", "mobile-offer", `499`, "example-android", mobileOfficialCover, "",
			"https://store.epicgames.com/p/example-android", "", "", mobileOfficialCover, true},
		{"untrusted official cover", "Example", "sandbox", "mobile-offer", `499`, "example-android", "https://cdn1.epicgames.com.bad.example/cover.jpg", "Example",
			"https://store.epicgames.com/p/example-android", "2026-10-15", "$5.99", "https://www.gamerpower.com/offers/example.jpg", true},
		{"app entry", "Example", "sandbox", "mobile-offer", `499`, "../purchase", mobileOfficialCover, "Example",
			"https://store.epicgames.com/mobile", "2026-10-15", "$5.99", mobileOfficialCover, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			free := mobileDiscoverModule("freeGame",
				mobileDiscoverOffer("bad id", "decoy-ns", "Malformed Identity", "malformed", "https://cdn1.epicgames.com/malformed.jpg"),
				mobileDiscoverOffer(tc.id, tc.namespace, tc.title, tc.slug, tc.image))
			var discovers, others atomic.Int32
			client := &http.Client{Transport: mobileTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Hostname() {
				case "egs-platform-service.store.epicgames.com":
					if req.URL.Path == mobileDiscoverPath {
						discovers.Add(1)
						if q := req.URL.Query(); q.Get("platform") != "android" || q.Get("store") != "EGS" || q.Get("start") != "0" {
							return nil, fmt.Errorf("unexpected discover query %s", req.URL.RawQuery)
						}
						return mobileFixture(200, mobileDiscoverPage(0, 10, mobileFeaturedModule, free))
					}
					if req.URL.Path == "/api/v2/public/sandboxes/"+tc.namespace+"/offers" {
						if req.URL.Query().Get("platform") == "ios" {
							if tc.name != "checkout" {
								return mobileFixture(404, "")
							}
							return mobileFixture(200, mobileClaimFixture(tc.namespace, tc.id+"-ios", "0.0", "2026-10-15"))
						}
						return mobileFixture(200, mobileClaimFixture(tc.namespace, tc.id, tc.price, "2026-10-15T15:00:00Z"))
					}
				case "www.gamerpower.com":
					if tc.feedTitle == "" {
						return mobileFixture(503, "")
					}
					return mobileFixture(200, mobileFeedFixture(tc.feedTitle))
				}
				others.Add(1)
				return nil, fmt.Errorf("unexpected URL %s", req.URL)
			})}
			offer, err := DiscoverMobile(context.Background(), client)
			if err != nil || offer == nil {
				t.Fatalf("DiscoverMobile = %v, %v", offer, err)
			}
			end, worth := "", ""
			if offer.End != nil {
				end = *offer.End
			}
			if offer.Worth != nil {
				worth = *offer.Worth
			}
			if offer.Title == nil || *offer.Title != tc.title || offer.Source != "epic" || offer.URL != tc.url || offer.Direct != tc.direct ||
				offer.Image != tc.cover || end != tc.end || worth != tc.worth || discovers.Load() != 1 || others.Load() != 0 {
				t.Fatalf("offer = %+v, discovers = %d, other requests = %d", offer, discovers.Load(), others.Load())
			}
		})
	}
}

func TestMobileDiscoveryReadsEveryOfficialPage(t *testing.T) {
	var starts []string
	client := &http.Client{Transport: mobileTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case mobileDiscoverPath:
			starts = append(starts, req.URL.Query().Get("start"))
			if len(starts) == 1 {
				return mobileFixture(200, mobileDiscoverPage(0, 20, mobileFeaturedModule))
			}
			return mobileFixture(200, mobileDiscoverPage(1, 20, mobileDiscoverModule("freeGame",
				mobileDiscoverOffer("d3e04c51", "cb7041c6", "Rocket League Sideswipe", "rocketleaguesideswipe-android", ""))))
		case "/api/v2/public/sandboxes/cb7041c6/offers":
			return mobileFixture(404, "")
		}
		return nil, fmt.Errorf("unexpected URL %s", req.URL)
	})}
	offer, err := DiscoverMobile(context.Background(), client)
	if err != nil || offer == nil || offer.Title == nil || *offer.Title != "Rocket League Sideswipe" || !offer.Direct ||
		offer.URL != "https://store.epicgames.com/p/rocketleaguesideswipe-android" || strings.Join(starts, ",") != "0,1" {
		t.Fatalf("offer = %+v, pages = %v, err = %v", offer, starts, err)
	}
}

func TestMobileDiscoveryFallsBackToThirdPartyFeed(t *testing.T) {
	const featured = `{"type":"featured","offers":[{"offerId":"ad","sandboxId":"ad-ns","content":{"title":"Advertised Game"}}]}`
	for _, tc := range []struct {
		name, discover, price, slug, url string
		direct                           bool
	}{
		{"checkout", "", `"0"`, "example-android", "https://store.epicgames.com/purchase?offers=1-sandbox-mobile-offer&offers=1-sandbox-ios-offer", true},
		{"product", "", `499`, "example-android", "https://store.epicgames.com/p/example-android", true},
		{"app", `{"data":[` + featured + `],"paging":{"count":10,"start":0,"total":1}}`, `499`, "../purchase", "https://store.epicgames.com/mobile", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var searches, discovers atomic.Int32
			client := &http.Client{Transport: mobileTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Hostname() {
				case "www.gamerpower.com":
					return mobileFixture(200, mobileFeedFixture("Example"))
				case "store.epicgames.com":
					if req.URL.Path != "/graphql" {
						return nil, fmt.Errorf("unexpected Epic path %s", req.URL.Path)
					}
					switch req.URL.Query().Get("operationName") {
					case "primarySearchAutocomplete":
						searches.Add(1)
						if !strings.Contains(req.URL.Query().Get("variables"), `"keywords":"Example"`) {
							return nil, fmt.Errorf("search title missing")
						}
						return mobileFixture(200, `{"data":{"Catalog":{"searchStore":{"elements":[{"offerId":"pc","sandboxId":"sandbox","title":"Example"}]}}}}`)
					case "getCatalogOffer":
						return mobileFixture(200, fmt.Sprintf(`{"data":{"Catalog":{"catalogOffer":{
							"catalogNs":{"mappings":[{"pageType":"productHome","pageSlug":"pc-example"},{"pageType":"offer","pageSlug":%q}]},
							"keyImages":[{"type":"Thumbnail","url":"https://cdn1.epicgames.com/small.jpg"},{"type":"OfferImageWide","url":"https://cdn1.epicgames.com/cover.jpg"}]
						}}}}`, tc.slug))
					}
				case "egs-platform-service.store.epicgames.com":
					if req.URL.Path == mobileDiscoverPath {
						discovers.Add(1)
						if tc.discover == "" {
							return mobileFixture(503, "")
						}
						return mobileFixture(200, tc.discover)
					}
					if req.URL.Query().Get("platform") == "ios" {
						if tc.name != "checkout" {
							return mobileFixture(404, "")
						}
						return mobileFixture(200, mobileClaimFixture("sandbox", "ios-offer", "0.0", "2026-10-15"))
					}
					return mobileFixture(200, mobileClaimFixture("sandbox", "mobile-offer", tc.price, "2026-10-15T15:00:00Z"))
				}
				return nil, fmt.Errorf("unexpected URL %s", req.URL)
			})}
			offer, err := DiscoverMobile(context.Background(), client)
			if err != nil || offer == nil {
				t.Fatalf("DiscoverMobile = %v, %v", offer, err)
			}
			if offer.Title == nil || *offer.Title != "Example" || offer.Source != "epic" ||
				offer.URL != tc.url || offer.Direct != tc.direct || offer.Image != "https://cdn1.epicgames.com/cover.jpg" ||
				offer.End == nil || *offer.End != "2026-10-15" || offer.Worth == nil || *offer.Worth != "$5.99" ||
				searches.Load() != 1 || discovers.Load() != 1 {
				t.Fatalf("offer = %+v, searches = %d, discovers = %d", offer, searches.Load(), discovers.Load())
			}
		})
	}
}

func TestMobilePCProbeUsesCurrentNamespacesAndLatestClaim(t *testing.T) {
	var probes atomic.Int32
	client := &http.Client{Transport: mobileTestTransport(func(req *http.Request) (*http.Response, error) {
		probes.Add(1)
		switch req.URL.Path {
		case "/api/v2/public/sandboxes/old/offers":
			return mobileFixture(200, mobileClaimFixture("old", "old-offer", "0", "2026-10-08"))
		case "/api/v2/public/sandboxes/new/offers":
			return mobileFixture(200, mobileClaimFixture("new", "new-offer", "0.0", "2026-10-15"))
		default:
			return nil, fmt.Errorf("unexpected sandbox %s", req.URL.Path)
		}
	})}
	offer, err := ResolveMobileFromPC(context.Background(), client, []Offer{
		{Title: "Future", Namespace: "future", Upcoming: true},
		{Title: "Missing"},
		{Title: "Old", Namespace: "old"},
		{Title: "New", TitleCn: "本期", Namespace: "new", PriceOriginal: "$9.99"},
		{Title: "Duplicate", Namespace: "new"},
	})
	if err != nil || offer == nil {
		t.Fatalf("ResolveMobileFromPC = %v, %v", offer, err)
	}
	if offer.Title == nil || *offer.Title != "本期" || !offer.Direct || offer.URL != "https://store.epicgames.com/purchase?offers=1-new-new-offer" ||
		offer.End == nil || *offer.End != "2026-10-15" || probes.Load() != 4 {
		t.Fatalf("offer = %+v, probes = %d", offer, probes.Load())
	}
}

func TestMobileBreakerUsesTrustedImageAndAppEntry(t *testing.T) {
	client := &http.Client{Transport: mobileTestTransport(func(*http.Request) (*http.Response, error) {
		return mobileFixture(200, `{"layout":{"section":[{"breakers":{"breakerList":[
			{"title":"Free Giveaway","backgroundImage":"https://cdn1.epicgames.com.bad.example/invalid.jpg"},
			{"title":"Free Giveaway","backgroundImage":"http://cdn1.epicgames.com/invalid.jpg"},
			{"title":"Free Giveaway","backgroundImage":"https://cdn1.epicgames.com/free.jpg"}
		]}}]}}`)
	})}
	offer, err := FetchMobileBreaker(context.Background(), client)
	if err != nil || offer == nil || offer.Source != "breaker" || offer.Title != nil || offer.Direct ||
		offer.URL != "https://store.epicgames.com/mobile" || offer.Image != "https://cdn1.epicgames.com/free.jpg" {
		t.Fatalf("FetchMobileBreaker = %+v, %v", offer, err)
	}
}
