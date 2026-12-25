package games

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestWishlistRankingUsesStoreOrderAndKeepsMissingGames(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ranking.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tracked_accounts(steamid,platform) VALUES ('a','steam'),('ext:7','community'),('empty','steam');
		INSERT INTO wishlist_items(steamid,appid,wishlisted,active,owned,manual,manual_pool,excluded,board_pool) VALUES
		('a',1,1,1,0,0,0,0,0),('a',2,1,0,0,0,0,1,0),('a',3,1,1,0,0,0,0,0),('a',4,1,1,0,0,0,0,0),
		('a',5,0,1,1,1,0,0,0),('ext:7',5,1,1,0,0,0,0,0),('ext:7',1,1,1,0,0,0,0,0),('gone',6,1,1,0,0,0,0,0);
		INSERT INTO games(appid,name,name_cn,name_en,type,release_date,positive_rate,review_count,smart_score,diff_fen,min_cny_fen,
			family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,is_adult,is_visual_novel,removed_strikes,positive_reviews,view_count) VALUES
		(1,'A','甲','Alpha','GAME','2026-05-01',8765,500,90,1000,3000,0,0,0,0,0,0,0,0,0,0,0),
		(2,'B',NULL,NULL,'GAME','2022-02-01',9700,100,80,2000,8000,0,0,0,0,0,0,0,0,0,0,0),
		(3,'C',NULL,NULL,'COMING_SOON','2030-01-01',NULL,0,NULL,0,NULL,0,0,0,0,0,0,0,0,0,0,0);
		INSERT INTO game_current_prices(appid,region_code,currency,price,discount_percent,price_status,fail_count) VALUES
		(1,'CN','CNY',4000,50,'ok',0),(2,'CN','CNY',10000,70,'ok',0),(3,'CN','CNY',800,25,'missing',0);`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	var offline atomic.Bool
	Register(mux, db, nil, Options{BoardGet: func(_ context.Context, key string) ([]int64, error) {
		if key != "topsellers" {
			t.Errorf("unexpected board %s", key)
		}
		if offline.Load() {
			return nil, nil
		}
		ids := make([]int64, 101)
		ids[0], ids[1], ids[2], ids[100] = 4, 1, 4, 3
		return ids, nil
	}})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	const path = "/api/v1/games/wishlist-ranking?steamid="
	check := func(query string, want ...int) []any {
		t.Helper()
		status, data := getJSON(t, srv, query)
		items, ok := data["items"].([]any)
		if status != 200 || !ok {
			t.Fatalf("%s: %d %v", query, status, data)
		}
		var ids []int
		for _, item := range items {
			ids = append(ids, int(item.(map[string]any)["appid"].(float64)))
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%s: got %v, want %v", query, ids, want)
		}
		return items
	}
	for _, key := range []string{"default", "diff", "discount", "rating"} {
		check("/api/v1/games?sort="+key, 2, 1)
		check(path+"a&sort="+key, 2, 1, 3, 4)
	}
	for _, key := range []string{"smart", "rate", "reviews", "price_asc", "diff_rate"} {
		check("/api/v1/games?sort="+key, 1, 2)
		check(path+"a&sort="+key, 1, 2, 3, 4)
	}
	check(path+"a&sort=release", 3, 1, 2, 4)
	check("/api/v1/games?sort=new2026", 1)
	check(path+"a&sort=new2026", 1, 3, 2, 4)
	top := check(path+"a&sort=top100", 4, 1, 2, 3)
	if top[0].(map[string]any)["boardRank"] != float64(1) || top[3].(map[string]any)["boardRank"] != nil {
		t.Fatal(top)
	}
	if _, err := db.Exec("INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',1,'favorite',1,1)"); err != nil {
		t.Fatal(err)
	}
	check("/api/v1/games?sort=default", 1, 2)
	check(path+"a&sort=default&followStore=true", 1, 2, 3, 4)
	check(path+"a&sort=top100&followStore=true", 4, 1, 2, 3)
	items := check(path+"a", 2, 1, 3, 4)
	game := items[1].(map[string]any)
	if game["name"] != "甲" || game["nameEn"] != "Alpha" || game["price"] != float64(4000) || game["discount"] != float64(50) ||
		game["rating"] != 87.65 || game["reviews"] != float64(500) || game["diffFen"] != float64(1000) || game["releaseDate"] != "2026-05-01" {
		t.Fatal(game)
	}
	soon := items[2].(map[string]any)
	if soon["unreleased"] != true || soon["price"] != nil || soon["discount"] != nil {
		t.Fatal(soon)
	}
	missing := items[3].(map[string]any)
	if missing["name"] != "" || missing["nameEn"] != "" || missing["rating"] != nil || missing["reviews"] != nil || missing["releaseDate"] != nil {
		t.Fatal(missing)
	}
	check(path+"ext%3A7", 1, 5)
	check(path + "empty")
	offline.Store(true)
	for account, want := range map[string]int{"": 422, "gone": 404, "a&sort=top100": 502} {
		if status, _ := getJSON(t, srv, path+account); status != want {
			t.Fatalf("%s: %d", account, status)
		}
	}
}
