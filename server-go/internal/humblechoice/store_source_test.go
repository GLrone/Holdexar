package humblechoice

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const hbEditionDescription = `<p>The Orbit | Deluxe Bundle includes the base game and its original soundtrack.</p><ul><li>Orbit – Beyond &amp; Back</li><li>Orbit Soundtrack</li></ul>`

func TestHumbleEditionUsesSteamMembersAcrossTiers(t *testing.T) {
	edited := strings.Replace(storeDetailJSON, `"title":"Base","steamAppId":101`, `"title":"Orbit – Beyond & Back - Deluxe Edition","description":"`+hbEditionDescription+`"`, 1)
	b, err := parseStoreDetail([]byte(storePage(edited)), storeListing{Slug: "first"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	db, gate := humbleDB(t)
	client := &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Query().Get("term") {
		case "Orbit Beyond and Back", "Orbit Beyond Back":
			return `{"items":[{"id":11,"name":"Orbit – Beyond & Back"}]}`
		case "Orbit Soundtrack":
			return `{"items":[{"id":13,"name":"Orbit Lo-Fi Soundtrack"},{"id":12,"name":"Orbit Soundtrack"}]}`
		default:
			return `{"items":[]}`
		}
	})}
	s := New(db, gate, Options{Client: client})
	defer s.Close(t.Context())
	snap := storeSnapshot{Items: []storeBundle{b}}
	if err := s.linkStoreGames(t.Context(), snap, storeSnapshot{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.ids(), []int64{11, 12}) {
		t.Fatal(snap.ids())
	}
	for _, tier := range b.Tiers {
		group := tier.Games[0]
		if !group.Collection || group.AppID != nil || len(group.Members) != 2 || group.Members[0].Title != "Orbit – Beyond & Back" || group.Members[1].Title != "Orbit Soundtrack" {
			t.Fatal(group)
		}
	}
}

func TestHumbleEditionRejectsUnrelatedOrIncompleteLists(t *testing.T) {
	const title = "Orbit – Beyond & Back - Deluxe Edition"
	for _, change := range [][2]string{
		{"The Orbit | Deluxe Bundle includes the base game", "This game includes new features"},
		{"and its original soundtrack.", "with these features:"},
		{"Deluxe Bundle", "Gold Bundle"},
		{"Orbit |", "Other |"},
		{"<li>Orbit – Beyond &amp; Back</li>", ""},
		{"Beyond &amp; Back", "Another"},
		{"Orbit Soundtrack", "Achievements"},
		{"Orbit Soundtrack", "Orbit – Beyond &amp; Back"},
		{"Orbit Soundtrack", "Orbit Soundtrack..."},
		{"</p>", "</p><p>Game Features</p>"},
		{"</ul>", "</ul><ul><li>Other</li></ul>"},
	} {
		raw, _ := json.Marshal(map[string]any{"title": title, "deliveryMethods": []string{"steam"}, "description": strings.Replace(hbEditionDescription, change[0], change[1], 1)})
		g, err := storeMember(raw, nil)
		if err != nil || g.Collection || len(g.Members) != 0 {
			t.Fatal(change, g, err)
		}
	}
}

func TestHumbleEditionRespectsSourcePlatformAndAppID(t *testing.T) {
	for _, platform := range []string{"steam", "other_key"} {
		raw, _ := json.Marshal(map[string]any{
			"title": "Orbit – Beyond & Back - Deluxe Edition", "description": hbEditionDescription,
			"deliveryMethods": []string{platform}, "steamAppId": 25,
		})
		g, err := storeMember(raw, nil)
		if err != nil || g.Platform != platform || g.Collection || len(g.Members) != 0 || (g.AppID != nil) != (platform == "steam") {
			t.Fatal(g, err)
		}
	}
}
