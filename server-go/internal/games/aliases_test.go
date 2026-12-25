package games

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestLocalNameSearchAndPrivateAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "names.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO games(appid,name,name_cn,name_en,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(42,'Wukong','黑神话：悟空','Black Myth: Wukong',0,0,0,0,0,0,0,0,0,0,0,100,0),
		(43,'空洞骑士',NULL,'Hollow Knight',0,0,0,0,0,0,0,0,0,0,0,90,0),
		(44,'Game 3',NULL,NULL,0,0,0,0,0,0,0,0,0,0,0,80,0);
		INSERT INTO game_current_prices(appid,region_code,currency,price,discount_percent,price_status,cny_fen,fail_count)
		VALUES(42,'CN','CNY',1000,0,'ok',1000,0),(43,'CN','CNY',1000,0,'ok',1000,0);`); err != nil {
		t.Fatal(err)
	}
	server := func() *http.ServeMux {
		m := http.NewServeMux()
		Register(m, db, nil, Options{Writes: &WriteDeps{Gate: store.NewWriteGate(db, path)}})
		return m
	}
	mux := server()
	call := func(method, route, body string, status int) string {
		t.Helper()
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(method, "/api/v1/"+route, strings.NewReader(body)))
		if res.Code != status {
			t.Fatalf("%s %s: %d %s", method, route, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	check := func(query string, want ...int) {
		t.Helper()
		for _, route := range []string{"games?q=", "games/search?q="} {
			body := call("GET", route+url.QueryEscape(query), "", 200)
			var res struct {
				Items []struct {
					AppID int
					Name  string
				}
			}
			if err := json.Unmarshal([]byte(body), &res); err != nil || len(res.Items) != len(want) {
				t.Fatalf("query %q result %s err=%v", query, body, err)
			}
			for i, id := range want {
				if res.Items[i].AppID != id || id == 42 && res.Items[i].Name != "黑神话：悟空" {
					t.Fatalf("query %q result %s", query, body)
				}
			}
			if strings.Contains(body, "黑猴") || strings.Contains(body, "WK99") {
				t.Fatal("private alias exposed in game results")
			}
		}
	}
	for _, q := range []string{"hshwk", "HeiShenHuaWuKong", "hei shen hua wu kong", "BMW", "42", "heishen", "HSH", "ＨＳＨＷＫ"} {
		check(q, 42)
	}
	check("kdqs", 43)
	check("kongdongqishi", 43)
	check("HK", 43)
	if !strings.Contains(call("GET", "games/search?q=g3", "", 200), `"appid":44`) {
		t.Fatal("navigation missed unpriced game")
	}
	const route = "games/42/aliases"
	call("PUT", route, `{"aliases":[" 黑猴 ","WK99","wk99","BMW","42","猴"]}`, 200)
	call("PUT", "games/43/aliases", `{"aliases":["wk99"]}`, 200)
	check("黑猴", 42)
	check("猴", 42)
	check("heihou", 42)
	check("hh", 42)
	check("BmW", 42)
	check("wk99", 42, 43)
	if body := call("GET", "games/search?q=wk99&idsOnly=1", "", 200); !strings.Contains(body, `"appids":[42,43]`) || strings.Contains(body, "name") {
		t.Fatal(body)
	}
	call("PUT", route, `{"aliases":[""]}`, 422)
	call("PUT", route, `{}`, 422)
	call("PUT", route, `{"aliases":null}`, 422)
	call("PUT", "games/999/aliases", `{"aliases":["x"]}`, 404)
	if body := call("POST", "export/poster/items", `{"appids":[42]}`, 200); strings.Contains(body, "黑猴") || !strings.Contains(body, "黑神话：悟空") {
		t.Fatal(body)
	}
	db.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	mux = server()
	if body := call("GET", route, "", 200); !strings.Contains(body, `["黑猴","WK99","BMW","42","猴"]`) {
		t.Fatal(body)
	}
	check("wk99", 42, 43)
	if _, err := db.Exec("UPDATE games SET name_en='New Game' WHERE appid=42"); err != nil {
		t.Fatal(err)
	}
	check("ng", 42)
	check("黑猴", 42)
	call("PUT", route, `{"aliases":["New88"]}`, 200)
	check("黑猴")
	check("new88", 42)
	check("BMW")
	call("PUT", route, `{"aliases":[]}`, 200)
	check("new88")
	check("wk99", 43)
	check("hshwk", 42)
	call("PUT", "games/43/aliases", `{"aliases":["Wukong"]}`, 200)
	check("Wukong", 43, 42)
	for sort, id := range map[string]int{"smart": 43, "reviews": 42} {
		var result struct{ Items []struct{ AppID int } }
		raw := call("GET", "games?q=wukong&sort="+sort, "", 200)
		if json.Unmarshal([]byte(raw), &result) != nil || len(result.Items) != 2 || result.Items[0].AppID != id {
			t.Fatalf("alias ordering for %s: %v", sort, result)
		}
	}
	first, err := SearchCatalog(context.Background(), db, "wukong", 1)
	if err != nil || len(first) != 1 || first[0]["appid"] != int64(43) {
		t.Fatalf("private alias lost to a popular title: %v %v", first, err)
	}
}
