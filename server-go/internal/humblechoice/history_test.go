package humblechoice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

func TestSyncHistoryImportsPreCuratorAndCuratorWithCheckpointAndHydration(t *testing.T) {
	ctx := t.Context()
	db, gate := humbleDB(t)
	var preCalls atomic.Int32
	var c12hCalls atomic.Int32
	var list2019Calls atomic.Int32
	var list2026Calls atomic.Int32
	var failSecondList atomic.Bool
	failSecondList.Store(true)
	var hydratedIDs []int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/games.json":
			preCalls.Add(1)
			_, _ = w.Write([]byte(`{
				"NOVEMBER 2015 MONTHLY": [
					{"name":"Saints Row IV","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/206420/header.jpg"},
					{"name":"About the Charity","image":""},
					{"name":"Humble Trove","image":""}
				],
				"OCTOBER 2016 MONTHLY": [
					{"name":"Slime Rancher (Early Access)","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/1638090/header.jpg"}
				],
				"MARCH 2017 MONTHLY": [
					{"name":"Total War™: WARHAMMER®","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/1142710/header.jpg"},
					{"name":"RIVE: Wreck, Hack, Die, Retry","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/278100/header.jpg"}
				],
				"JANUARY 2019 MONTHLY": [
					{"name":"Darkside Detective","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/368390/header.jpg"}
				],
				"MARCH 2018 MONTHLY": [
					{"name":"Lost Castle","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/2445690/header.jpg"}
				],
				"FEBRUARY 2019 MONTHLY": [
					{"name":"Tom Clancy's The Division(tm)","image":""}
				],
				"JUNE 2019 MONTHLY": [
					{"name":"Skip Me Because Curator Handles It","image":"https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/999999/header.jpg"}
				],
				"MARCH 2025 GAMES": [
					{"name":"Wild Hearts","image":"https://hb.imgix.net/wildhearts.jpg"}
				]
			}`))
		case "/c12h.html":
			c12hCalls.Add(1)
			_, _ = w.Write([]byte(`
				<details><summary>October 2019</summary>
				<table>
					<tr class=hr><td><a href="/app/691830">Avernum 3: Ruined World</a></td></tr>
					<tr class=hr><td>Origin Game Only</td></tr>
				</table>
				</details>
				<details><summary>2024</summary>
					<details><summary>January 2024</summary>
					<table><tr class=hr><td><a href=/app/691830>Avernum Bonus</a></td></tr></table>
					</details>
				</details>
			`))
		case "/browse":
			_, _ = w.Write([]byte(`{"response":{"store_items":[
				{"appid":206420,"success":1,"visible":true,"type":0,"name":"Saints Row IV: Re-Elected"},
				{"appid":278100,"success":1,"visible":true,"type":0,"name":"RIVE"},
				{"appid":368390,"success":1,"visible":true,"type":0,"name":"The Darkside Detective"},
				{"appid":691830,"success":1,"visible":true,"type":0,"name":"Avernum 3: Ruined World"},
				{"appid":1638090,"success":1,"visible":true,"type":6,"name":"Tobii Horizon"},
				{"appid":1142710,"success":1,"visible":true,"type":0,"name":"Total War: WARHAMMER III"},
				{"appid":2445690,"success":1,"visible":true,"type":0,"name":"Lost Castle 2"}
			]}}`))
		case "/ajaxgetlists/":
			_, _ = w.Write([]byte(`{"total_count":2,"list_details":[
				{"listid":"86176","title":"Humble Monthly MAY 2019"},
				{"listid":"174004","title":"Humble Choice NOVEMBER 2026"}
			]}`))
		case "/list/86176/":
			list2019Calls.Add(1)
			_, _ = w.Write([]byte(`<div data-curatorlistdata="[{&quot;multi_detail_lists&quot;:[{&quot;apps&quot;:[{&quot;recommended_app&quot;:{&quot;appid&quot;:530320}}]}]}]"></div>`))
		case "/list/174004/":
			list2026Calls.Add(1)
			if failSecondList.Load() {
				http.Error(w, "upstream timeout", http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`<div data-curatorlistdata="[{&quot;multi_detail_lists&quot;:[{&quot;apps&quot;:[{&quot;recommended_app&quot;:{&quot;appid&quot;:1941540}},{&quot;recommended_app&quot;:{&quot;appid&quot;:530320}}]}]}]"></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	s := New(db, gate, Options{
		Client:          server.Client(),
		CuratorListsURL: server.URL + "/ajaxgetlists/",
		CuratorListURL:  server.URL + "/list/%s/",
		HistoryJSONURL:  server.URL + "/games.json",
		C12hURL:         server.URL + "/c12h.html",
		BrowseURL:       server.URL + "/browse",
		Hydrate: func(_ context.Context, ids []int64) error {
			hydratedIDs = slices.Clone(ids)
			slices.Sort(hydratedIDs)
			return nil
		},
	})
	defer s.Close(ctx)

	res, err := s.SyncHistory(ctx, false)
	if err == nil || res["complete"] != false {
		t.Fatalf("first run should checkpoint partial progress and fail on list 174004: %+v %v", res, err)
	}
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=206420 AND is_hb=1 AND hb_data='HB慈善包15年11月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=278100 AND is_hb=1 AND hb_data='HB慈善包17年3月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=368390 AND is_hb=1 AND hb_data='HB慈善包19年1月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=530320 AND is_hb=1 AND hb_data='HB慈善包19年5月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=691830 AND is_hb=1 AND hb_data='HB慈善包19年10月包, HB慈善包24年1月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid IN (1638090,999999,1142710,2445690)`, 0)
	hbCount(t, db, `SELECT count(*) FROM fact_notices`, 0)

	failSecondList.Store(false)
	preBefore := preCalls.Load()
	c12hBefore := c12hCalls.Load()
	calls2019Before := list2019Calls.Load()
	res2, err := s.SyncHistory(ctx, false)
	if err != nil || res2["complete"] != true || list2019Calls.Load() != calls2019Before || preCalls.Load() != preBefore || c12hCalls.Load() != c12hBefore {
		t.Fatalf("resume run = %+v, %v (pre=%d->%d c12h=%d->%d list2019=%d->%d)",
			res2, err, preBefore, preCalls.Load(), c12hBefore, c12hCalls.Load(), calls2019Before, list2019Calls.Load())
	}
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=1941540 AND is_hb=1 AND hb_data='HB慈善包26年11月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=530320 AND hb_data='HB慈善包19年5月包, HB慈善包26年11月包'`, 1)
	if !slices.Equal(hydratedIDs, []int64{206420, 278100, 368390, 530320, 691830, 1941540}) {
		t.Fatalf("hydratedIDs = %v", hydratedIDs)
	}

	calls2026Before := list2026Calls.Load()
	res3, err := s.SyncHistory(ctx, false)
	var skipped map[string]any
	raw, _ := json.Marshal(res3)
	_ = json.Unmarshal(raw, &skipped)
	if err != nil || res3["skipped"] != true || list2026Calls.Load() != calls2026Before {
		t.Fatalf("completed run should skip: %+v %v", res3, err)
	}
}
