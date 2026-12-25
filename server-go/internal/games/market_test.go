package games

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const marketRoute = "/api/v1/games/market"

func TestMarketQuotesRejectAmbiguousProductsAcrossPages(t *testing.T) {
	srv, _, _, _ := newPortHandler(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageNumber") == "1" {
			fmt.Fprint(w, `{"success":true,"result":{"number":0,"totalPages":2,"content":[
				{"appId":900003,"gamePath":"5","gameName":"Farm","oriPrice":48,"keyPrice":12,"keySales":3},
				{"appId":900005,"gameName":"City","keyPrice":3,"keySales":1},
				{"appId":900006,"gameName":"Forest","keyPrice":6,"keySales":4},
				{"appId":900004,"gamePath":"6","gameName":"Quest","keyPrice":13,"keySales":1}]}}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"result":{"number":1,"totalPages":2,"content":[
			{"appId":900003,"gamePath":"7","gameName":"Farm Deluxe","oriPrice":89,"keyPrice":24,"keySales":4},
			{"appId":900005,"gamePath":"9","gameName":"City Deluxe","keyPrice":4,"keySales":5},
			{"appId":900004,"gamePath":"8","gameName":"Quest Deluxe","keyPrice":25,"keySales":2}]}}`)
	}))
	defer upstream.Close()
	old := marketURL
	marketURL = upstream.URL
	t.Cleanup(func() { marketURL = old })
	for _, page := range []string{"1", "2"} {
		if status, m := getJSON(t, srv, marketRoute+"?page="+page); status != 200 {
			t.Fatal(status, m)
		}
	}
	status, body := postJSON(t, srv, marketRoute+"/quotes", `{"appids":[900003,900004,900005,900006],"localOnly":true}`)
	if status != 200 {
		t.Fatal(status, body)
	}
	rows := body["items"].([]any)
	known := rows[0].(map[string]any)
	if known["subId"] != float64(5) || known["original"] != float64(48) || known["price"] != float64(12) {
		t.Error(known)
	}
	for _, item := range rows[1:3] {
		unknown := item.(map[string]any)
		if unknown["subId"] != nil || unknown["price"] != nil || unknown["status"] != "unknown" {
			t.Error(unknown)
		}
	}
	if rows[3].(map[string]any)["price"] != float64(6) {
		t.Error(rows[3])
	}
	if _, detail := getJSON(t, srv, "/api/v1/games/900005/cdk"); detail["steampy"].(map[string]any)["price"] != nil {
		t.Error(detail)
	}
}

func TestMarketSharedPageSingleAndBatch(t *testing.T) {
	srv, db, _, _ := newPortHandler(t)
	if _, err := db.Exec("UPDATE games SET history_low_state='not_low' WHERE appid=900003"); err != nil {
		t.Fatal(err)
	}
	var pages, singles, cici atomic.Int32
	var broken atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list":
			pages.Add(1)
			if r.URL.Query().Get("pageNumber") == "2" {
				fmt.Fprint(w, `{"code":401,"success":false}`)
				return
			}
			if r.URL.Query().Get("pageSize") != "10" || broken.Load() {
				http.Error(w, "offline", 502)
				return
			}
			fmt.Fprint(w, `{"success":true,"code":200,"result":{"number":0,"totalPages":2,"content":[
				{"id":"key","appId":"900003","gamePath":"5","gameName":"Farm","oriPrice":48,"gamePrice":36,"hisPrice":22,"keyPrice":"12.50","keySales":3},
				{"appId":"900002","gamePath":"8","gameNameCn":"空洞骑士","keyPrice":32,"keySales":0},
				{"appId":900005,"gamePath":"11","gameName":"Untracked","keyPrice":9,"keySales":4}]}}`)
		case "/single":
			singles.Add(1)
			if broken.Load() {
				http.Error(w, "offline", 502)
				return
			}
			fmt.Fprint(w, `{"success":true,"result":{"keyPrice":19.20,"id":"key"}}`)
		case "/cici":
			cici.Add(1)
			fmt.Fprint(w, `{"code":200,"rows":[]}`)
		}
	}))
	defer upstream.Close()
	old, py, cc := marketURL, cdkSteampyURL, cdkCiciURL
	marketURL, cdkSteampyURL, cdkCiciURL = upstream.URL+"/list", upstream.URL+"/single", upstream.URL+"/cici"
	t.Cleanup(func() { marketURL, cdkSteampyURL, cdkCiciURL = old, py, cc })
	batch := func(in string) []any {
		t.Helper()
		status, body := postJSON(t, srv, marketRoute+"/quotes", in)
		if status != 200 {
			t.Fatalf("%d %v", status, body)
		}
		return body["items"].([]any)
	}
	e := batch(`{"appids":[900003],"localOnly":true,"refresh":true}`)[0].(map[string]any)
	if e["steamFen"] != float64(4900) || e["lowFen"] != float64(3600) || e["status"] != "unknown" || singles.Load() != 0 {
		t.Fatal(e)
	}
	status, m := getJSON(t, srv, marketRoute)
	if status != 200 || len(m["items"].([]any)) != 3 {
		t.Fatal(status, m)
	}
	getJSON(t, srv, marketRoute+"?page=1")
	items := batch(`{"appids":[900003,900002,900003,900004,900005]}`)
	if len(items) != 4 {
		t.Fatal(items)
	}
	one, two := items[0].(map[string]any), items[1].(map[string]any)
	if one["stock"] != float64(3) || one["price"] != 12.5 || one["original"] != float64(48) || two["stock"] != float64(0) || two["price"] != float64(32) || two["status"] != "listed" || items[2].(map[string]any)["status"] != "unknown" || items[3].(map[string]any)["price"] != float64(9) {
		t.Fatal(items)
	}
	_, detail := getJSON(t, srv, "/api/v1/games/900003/cdk")
	if detail["steampy"].(map[string]any)["price"] != "¥12.50" || singles.Load() != 0 || pages.Load() != 1 || cici.Load() != 1 {
		t.Fatal(detail, singles.Load(), pages.Load(), cici.Load())
	}
	items = batch(`{"appids":[900003,900002],"refresh":true}`)
	if items[0].(map[string]any)["price"] != 19.2 || items[1].(map[string]any)["price"] != 19.2 || singles.Load() != 2 || cici.Load() != 1 {
		t.Fatal(items)
	}
	_, m = getJSON(t, srv, marketRoute)
	if m["items"].([]any)[0].(map[string]any)["price"] != 19.2 {
		t.Fatal(m)
	}
	_, detail = getJSON(t, srv, "/api/v1/games/900003/cdk?sub_id=9")
	if detail["steampy"].(map[string]any)["stock"] != nil || singles.Load() != 3 {
		t.Fatal(detail)
	}
	_, detail = getJSON(t, srv, "/api/v1/games/900005/cdk")
	if detail["subId"] != float64(11) || detail["steampy"].(map[string]any)["stock"] != float64(4) || singles.Load() != 3 {
		t.Fatal(detail)
	}
	broken.Store(true)
	for _, body := range []string{`{"appids":[900003],"refresh":true}`, `{"appids":[900003],"localOnly":true}`} {
		row := batch(body)[0].(map[string]any)
		if row["stale"] != true || row["price"] != 19.2 {
			t.Fatal(row)
		}
	}
	status, m = getJSON(t, srv, marketRoute+"?refresh=true")
	if status != 200 || m["stale"] != true || len(m["items"].([]any)) != 3 {
		t.Fatal(m)
	}
	if row := batch(`{"appids":[900005],"localOnly":true}`)[0].(map[string]any); row["stale"] != true {
		t.Fatal(row)
	}
	if status, _ := getJSON(t, srv, marketRoute+"?page=2"); status != 422 {
		t.Fatal(status)
	}
	if status, _ := getJSON(t, srv, marketRoute+"?page=0"); status != 422 {
		t.Fatal(status)
	}
}

func TestMarketStaleFallbackAfterCacheEviction(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusBadGateway)
	}))
	defer upstream.Close()
	old := marketURL
	marketURL = upstream.URL
	t.Cleanup(func() { marketURL = old })

	h := &handler{cdk: newCDKFetcher(nil, nil)}
	h.cdk.pages[1] = marketIndex{
		pages: 1,
		rows: []marketRow{
			{AppID: 1, SubID: new(int64(10)), Title: "Kept"},
			{AppID: 2, SubID: new(int64(20)), Title: "Evicted"},
		},
	}
	price := "¥12.00"
	h.cdk.remember(cdkCacheKey{appid: 1, sub: 10}, cdkEntry{data: cdkPlatformResult{Listed: true, Price: &price}})

	rec := httptest.NewRecorder()
	h.handleMarket(rec, httptest.NewRequest(http.MethodGet, marketRoute+"?refresh=true", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stale":true`) || !strings.Contains(rec.Body.String(), `"Evicted"`) {
		t.Fatalf("expected 200 stale fallback after eviction, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestMarketValidationAndExpiredSale(t *testing.T) {
	srv, db, _, _ := newPortHandler(t)
	for _, v := range []string{"[]", "[0]", "[-1]", "[true]", "[1.5]", "[4294967296]", "[" + strings.Repeat("1,", 100) + "1]"} {
		if status, _ := postJSON(t, srv, marketRoute+"/quotes", `{"appids":`+v+`}`); status != 422 {
			t.Fatal(v, status)
		}
	}
	if _, err := db.Exec(`UPDATE game_current_prices SET discount_end_ts=unixepoch()-1;
		UPDATE game_current_prices SET discount_percent=0 WHERE appid=900001;
		UPDATE games SET history_low_state='unknown';
		INSERT INTO game_price_history(appid,region_code,currency,price,sub_id,snapshot_at)
		VALUES (900003,'CN','CNY',1,10,'2024-01-20')`); err != nil {
		t.Fatal(err)
	}
	check := func(steam, low any) {
		t.Helper()
		status, m := postJSON(t, srv, marketRoute+"/quotes", `{"appids":[900003,900001],"localOnly":true}`)
		if status != 200 {
			t.Fatal(status, m)
		}
		rows := m["items"].([]any)
		x, y := rows[0].(map[string]any), rows[1].(map[string]any)
		if x["steamFen"] != steam || x["lowFen"] != low || y["steamFen"] != float64(26800) || y["lowFen"] != nil {
			t.Fatal(rows)
		}
	}
	check(nil, nil)
	if _, err := db.Exec(`UPDATE games SET history_low_state='recorded_low';
		UPDATE game_current_prices SET discount_end_ts=unixepoch()+3600`); err != nil {
		t.Fatal(err)
	}
	check(float64(4900), float64(3600))
	if _, err := db.Exec(`DELETE FROM game_price_history WHERE sub_id != 5; UPDATE game_current_prices SET discount_end_ts=0`); err != nil {
		t.Fatal(err)
	}
	check(float64(4900), nil)
}
