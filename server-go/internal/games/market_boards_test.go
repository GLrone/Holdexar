package games

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMarketBoardsEndpoints(t *testing.T) {
	srv, _, _, _ := newPortHandler(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/top":
			fmt.Fprint(w, `{"success":true,"result":[{"gameName":"Elden Ring","appId":"1245620","oriPrice":298,"cnKeyPrice":170.4},{"gameName":"No Key","appId":"1","oriPrice":10,"cnKeyPrice":null}]}`)
		case "/queryRecommendTypeList":
			fmt.Fprint(w, `{"code":200,"data":[{"gameNameChinese":"PEAK","parentId":3527290,"price":33,"lastLowSellPrice":15.75,"zkRate":0.52}]}`)
		case "/list":
			if r.URL.Query().Get("minPrice") != "" {
				fmt.Fprint(w, `{"total":1,"rows":[{"gameNameChinese":"贴现","parentId":1426210,"price":198,"lastLowSellPrice":0.1,"zkRate":0.9995}]}`)
				return
			}
			fmt.Fprint(w, `{"total":2,"rows":[{"gameNameChinese":"双人成行","parentId":1426210,"price":198,"lastLowSellPrice":0.1,"zkRate":0.9995},{"gameNameChinese":"小DLC","parentId":1426211,"price":5,"lastLowSellPrice":0.4,"zkRate":0.9333}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	oldCICI, oldTop := marketBoardCICIURL, marketBoardPYTopURL
	marketBoardCICIURL, marketBoardPYTopURL = upstream.URL, upstream.URL+"/top"
	t.Cleanup(func() { marketBoardCICIURL, marketBoardPYTopURL = oldCICI, oldTop })

	status, body := getJSON(t, srv, "/api/v1/games/market/boards?board=py_top")
	if status != 200 {
		t.Fatal(status, body)
	}
	items := body["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["price"] != float64(170.4) || items[1].(map[string]any)["price"] != nil {
		t.Fatal("py_top", body)
	}

	status, body = getJSON(t, srv, "/api/v1/games/market/boards?board=cici_hot")
	if status != 200 {
		t.Fatal(status, body)
	}
	items = body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["price"] != float64(0.4) {
		t.Fatal("cici_hot outlier filter", body)
	}

	status, body = getJSON(t, srv, "/api/v1/games/market/boards?board=cici_recommend")
	if status != 200 {
		t.Fatal(status, body)
	}
	items = body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["price"] != float64(15.75) {
		t.Fatal("cici_recommend", body)
	}

	status, body = getJSON(t, srv, "/api/v1/games/market/boards?board=cici_range&min=10&max=50")
	if status != 200 {
		t.Fatal(status, body)
	}
	items = body["items"].([]any)
	if len(items) != 0 {
		t.Fatal("cici_range filters outlier", body)
	}

	if status, _ := getJSON(t, srv, "/api/v1/games/market/boards?board=cici_range"); status != 422 {
		t.Fatal("cici_range without price bounds should reject", status)
	}
	if status, _ := getJSON(t, srv, "/api/v1/games/market/boards?board=nope"); status != 422 {
		t.Fatal("unknown board should reject", status)
	}
}

func TestMarketBoardsFillSteamFromLocal(t *testing.T) {
	srv, db, _, _ := newPortHandler(t)
	if _, err := db.Exec(`UPDATE games SET history_low_state='recorded_low', header_image='https://shared.example/900003/header.jpg' WHERE appid=900003`); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total":1,"rows":[{"gameNameChinese":"星露谷物语","parentId":900003,"price":68,"lastLowSellPrice":12.5,"zkRate":0.4,"photoHorizontal":"https://img.example/cici.jpg","photoVertical":"upload/x.png"}]}`)
	}))
	defer upstream.Close()
	old := marketBoardCICIURL
	marketBoardCICIURL = upstream.URL
	t.Cleanup(func() { marketBoardCICIURL = old })

	status, body := getJSON(t, srv, "/api/v1/games/market/boards?board=cici_hot")
	if status != 200 {
		t.Fatal(status, body)
	}
	items := body["items"].([]any)
	if len(items) != 1 {
		t.Fatal("items", body)
	}
	item := items[0].(map[string]any)
	if item["price"] != 12.5 || item["original"] != float64(48) || item["current"] != float64(49) || item["lowest"] != float64(36) {
		t.Fatal("local steam fill", item)
	}
	if item["steamFen"] != float64(4900) || item["lowFen"] != float64(3600) {
		t.Fatal("steam fen", item)
	}
	if item["cover"] != "https://img.example/cici.jpg" {
		t.Fatal("cover", item)
	}
}

func TestCoverProxy(t *testing.T) {
	srv, db, _, _ := newPortHandler(t)
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3, 4})
	}))
	defer img.Close()
	if _, err := db.Exec(`UPDATE games SET header_image=? WHERE appid=900001`, img.URL); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/games/cover?appid=900001", "/api/v1/games/cover?appid=900001&src=https://evil.example/x.jpg"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 8)
		n, _ := resp.Body.Read(body)
		resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" || n != 8 || body[0] != 0xFF {
			t.Fatal(path, resp.StatusCode, resp.Header.Get("Content-Type"), n)
		}
	}
	resp2, err := http.Get(srv.URL + "/api/v1/games/cover?appid=299999999")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 404 {
		t.Fatal("missing cover should 404", resp2.StatusCode)
	}
	if allowedCoverSource("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/1/header.jpg") == "" ||
		allowedCoverSource("https://media.st.dl.eccdnx.com/steam/apps/645402/header.jpg") == "" ||
		allowedCoverSource("http://shared.akamai.steamstatic.com/x.jpg") != "" ||
		allowedCoverSource("https://evil.example/x.jpg") != "" {
		t.Fatal("source allowlist")
	}
}

func TestMarketCoverFromSteampy(t *testing.T) {
	srv, db, _, _ := newPortHandler(t)
	if _, err := db.Exec(`UPDATE games SET header_image='https://db.example/900003.jpg' WHERE appid=900003`); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"result":{"number":0,"totalPages":1,"content":[
			{"appId":900003,"gamePath":"5","gameName":"星露谷物语","oriPrice":68,"keyPrice":12,"keySales":3,
			 "gameAva":"https://ava.example/header.jpg","gameAvaLib":"https://ava.example/lib.jpg"}]}}`)
	}))
	defer upstream.Close()
	old := marketURL
	marketURL = upstream.URL
	t.Cleanup(func() { marketURL = old })

	status, body := getJSON(t, srv, marketRoute+"?page=1")
	if status != 200 {
		t.Fatal(status, body)
	}
	items := body["items"].([]any)
	first := items[0].(map[string]any)
	if first["cover"] != "https://ava.example/header.jpg" {
		t.Fatal("market cover", first)
	}
}

func TestBoardPageSlicing(t *testing.T) {
	items := make([]marketQuote, 150)
	for i := range items {
		items[i] = marketQuote{marketRow: marketRow{AppID: int64(i + 1)}}
	}
	if boardPages(len(items)) != 2 {
		t.Fatal("expected 2 pages")
	}
	first := boardPage(items, 1)
	second := boardPage(items, 2)
	if len(first) != 100 || len(second) != 50 || second[0].AppID != 101 {
		t.Fatal(len(first), len(second))
	}
	if got := boardPage(items, 3); len(got) != 0 {
		t.Fatal("expected empty page")
	}
	if _, _, err := parseBoardRows(marketBoardSpec{pyTop: true}, []byte(`{"success":true,"result":[]}`), time.Now()); err == nil {
		t.Fatal("empty py_top should fail")
	}
}
