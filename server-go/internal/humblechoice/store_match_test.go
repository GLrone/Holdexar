package humblechoice

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestShopTitleIdentity(t *testing.T) {
	cases := []struct {
		title string
		names []string
		want  int64
	}{
		{"The Elder Scrolls IV: Oblivion® Game of the Year Edition Deluxe", []string{"Oblivion", "The Elder Scrolls IV: Oblivion GOTY Deluxe (2009)"}, 2},
		{"Alpha 2 & Three (PC)", []string{"Alpha II and Three™"}, 1},
		{"Alpha 2", []string{"Alpha 3", "Alpha", "Alpha II - Deluxe Edition", "Alpha II Demo"}, 0},
		{"Alpha", []string{"Alpha (2000)", "Alpha (2010)"}, 0},
		{"Alpha", []string{"Alpha", "Alpha"}, 0},
		{"Alpha", []string{"Alpha (2010)", "Alpha", "Alpha"}, 0},
		{"Alpha+", []string{"Alpha"}, 0},
		{"Alpha: Beta", []string{"Alpha Beta Deluxe", "Alpha - Béta"}, 2},
		{"Alpha - Deluxe Edition", []string{"Alpha"}, 0},
		{"Alpha", []string{"Alpha Soundtrack", "Alpha DLC", "Alpha Remastered", "Alpha 2"}, 0},
		{"GRAVEN", []string{"Graven", "GRAVEN"}, 2},
		{"Graven", []string{"GRAVEN", "Graven"}, 2},
		{"graven", []string{"GRAVEN", "Graven"}, 0},
		{"Alpha Playtest", []string{"Alpha"}, 0},
		{"Doom + Doom II", []string{"Doom", "Doom II"}, 0},
	}
	for _, tc := range cases {
		var hits []searchHit
		for i, name := range tc.names {
			raw, _ := json.Marshal(i + 1)
			hits = append(hits, searchHit{ID: raw, Name: name})
		}
		for range 2 {
			if got := pickAppID(tc.title, hits, false); got != tc.want {
				t.Errorf("%s %v = %d, want %d", tc.title, tc.names, got, tc.want)
			}
			slices.Reverse(hits)
		}
	}
	if !differentEdition("Moonlighter: Complete Edition", "Moonlighter") || differentEdition("Moonlighter: Complete Edition", "Moonlighter Complete Edition") {
		t.Fatal("edition evidence")
	}
}

func TestStoreFindsSteamAppWithoutAcceptingPackages(t *testing.T) {
	s := New(nil, nil, Options{SearchURL: "https://example.test/search", SuggestURL: "https://example.test/also", Client: &http.Client{Transport: storeTransport(func(r *http.Request) string {
		switch r.URL.Path {
		case "/search":
			return `{"items":[{"id":1,"name":"Racer II","type":"bundle"},{"id":2,"name":"Racer II","type":"sub"},{"id":7,"name":"Racer"}]}`
		case "/also":
			return `{"response":{"store_items":[{"name":"Racer II","id":3,"item_type":1},{"name":"Racer II","id":4,"success":15},{"name":"Racer II","id":5,"appid":8},{"name":"Racer™ 2","id":6,"item_type":0,"type":0,"success":1}]}}`
		}
		t.Errorf("unexpected %s", r.URL.Path)
		return ""
	})}})
	if id := s.findSteamApp(t.Context(), "Racer II", false, false); id != 6 {
		t.Fatal(id)
	}
}

func TestStarterEditionRequiresRelatedAddons(t *testing.T) {
	a, b := int64(2), int64(3)
	for _, pair := range []struct {
		other string
		want  bool
	}{{"123", true}, {"124", false}, {"0", false}} {
		m := []storeGame{{Title: "Rail®: Free Starter Edition", Platform: "steam"}, {Title: "Rail®: A", AppID: &a, Platform: "steam"}, {Title: "Rail®: B", AppID: &b, Platform: "steam"}}
		pack := storeSnapshot{Items: []storeBundle{{Tiers: []storeTier{{Games: []storeGame{{Collection: true, Members: m}}}}}}}
		s := New(nil, nil, Options{Client: &http.Client{Transport: storeTransport(func(r *http.Request) string {
			if !strings.Contains(r.URL.Path, "GetItems") {
				t.Errorf("unexpected %s", r.URL.Path)
			}
			return `{"response":{"store_items":[{"appid":2,"success":1,"related_items":{"parent_appid":123}},{"appid":3,"success":1,"related_items":{"parent_appid":` + pair.other + `}}]}}`
		})}})
		s.linkStarterEditions(t.Context(), pack)
		if m[0].FreeStarter != pair.want || (m[0].AppID != nil) != pair.want || pair.want && *m[0].AppID != 123 {
			t.Fatal(m[0])
		}
	}
}

func TestGMGFailedDiscoveryKeepsCandidatesUntilRemoved(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	s := New(db, gate, Options{})
	defer s.Close(ctx)
	shop := s.stores["gmg"]
	shop.fetch = func(context.Context, string, time.Time, storeSnapshot) (storeSnapshot, error) {
		return storeSnapshot{Items: []storeBundle{{Slug: "known", Seen: true}}}, nil
	}
	if _, _, e := shop.refreshStore(ctx, ""); e != nil {
		t.Fatal(e)
	}
	first, _ := shop.readStore(ctx, db)
	shop.fetch = func(context.Context, string, time.Time, storeSnapshot) (storeSnapshot, error) {
		return storeSnapshot{Failed: []string{"known", "new"}}, errStoreData
	}
	if _, _, e := shop.refreshStore(ctx, ""); e == nil {
		t.Fatal("failure hidden")
	}
	state, e := shop.readStore(ctx, db)
	if e != nil || len(state.Items) != 1 || state.UpdatedAt != first.UpdatedAt || !slices.Equal(state.Failed, []string{"known", "new"}) {
		t.Fatal(state, e)
	}
	shop.fetch = func(context.Context, string, time.Time, storeSnapshot) (storeSnapshot, error) {
		return storeSnapshot{Items: []storeBundle{}, Removed: []string{"known"}}, nil
	}
	if _, _, e := shop.refreshStore(ctx, "known"); e != nil {
		t.Fatal(e)
	}
	state, e = shop.readStore(ctx, db)
	if e != nil || len(state.Items) != 0 || !slices.Equal(state.Failed, []string{"new"}) {
		t.Fatal(state, e)
	}
}

func TestEditionReplacesOnlyVerifiedBaseMismatch(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	calls := 0
	s := New(db, gate, Options{Client: &http.Client{Transport: storeTransport(func(r *http.Request) string {
		calls++
		return `{"items":[{"id":101,"name":"Racer IV Game of the Year Edition (2009)"},{"id":102,"name":"Racer IV Game of the Year Edition Deluxe (2009)"}]}`
	})}})
	defer s.Close(ctx)
	id := int64(101)
	snapshot := func() storeSnapshot {
		return storeSnapshot{Items: []storeBundle{{Tiers: []storeTier{{Games: []storeGame{{Title: "Racer IV GOTY Deluxe", AppID: &id, Platform: "steam"}}}}}}}
	}
	first := snapshot()
	if err := s.linkStoreGames(ctx, first, storeSnapshot{}); err != nil || !slices.Equal(first.ids(), []int64{102}) || calls != 1 {
		t.Fatal(err, first, calls)
	}
	if err := s.persist(ctx, month{Machine: "june_2026_choice"}, "HB慈善包26年6月包", []mark{{101, "Racer IV Game of the Year Edition (2009)"}, {102, "Racer IV Game of the Year Edition Deluxe (2009)"}}, nil, "", false); err != nil {
		t.Fatal(err)
	}
	second := snapshot()
	if err := s.linkStoreGames(ctx, second, first); err != nil || !slices.Equal(second.ids(), []int64{102}) || calls != 1 {
		t.Fatal(err, second, calls)
	}
	if _, err := db.Exec("UPDATE games SET name_en=name, name_cn='赛车四年度豪华版' WHERE appid=102"); err != nil {
		t.Fatal(err)
	}
	if err := s.markCatalogued(ctx, second); err != nil {
		t.Fatal(err)
	}
	game := second.Items[0].Tiers[0].Games[0]
	if game.EditionUnknown || !strings.Contains(game.SteamTitle, "赛车四年度豪华版") || !strings.Contains(game.SteamTitle, "Racer IV Game of the Year Edition Deluxe (2009)") {
		t.Fatal(game)
	}
}
