package games

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestBoardListRanksFiltersAndPaging(t *testing.T) {
	_, db := newTestHandler(t)
	if _, err := db.Exec("DELETE FROM game_current_prices WHERE appid=900002"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, nil, Options{BoardGet: func(_ context.Context, key string) ([]int64, error) {
		switch key {
		case "comingsoon":
			return []int64{900004, 900002, 900002, 900003, 900001}, nil
		case "specials", "topsellers", "popularnew":
			return []int64{900003, 900001}, nil
		default:
			t.Errorf("unknown board %q", key)
			return nil, nil
		}
	}})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	check := func(query string, appid, rank, total int) map[string]any {
		t.Helper()
		status, body := getJSON(t, srv, "/api/v1/games?board="+query)
		if status != 200 || body["total"] != float64(total) || len(body["items"].([]any)) != 1 {
			t.Fatalf("%s: status %d total %v", query, status, body["total"])
		}
		item := body["items"].([]any)[0].(map[string]any)
		if item["appid"] != float64(appid) || item["boardRank"] != float64(rank) {
			t.Fatalf("%s: got %v rank %v", query, item["appid"], item["boardRank"])
		}
		return body
	}
	first := check("comingsoon&limit=1", 900002, 2, 3)
	check("comingsoon&limit=1&after="+url.QueryEscape(first["nextCursor"].(string)), 900003, 4, 3)
	check("comingsoon&region=cn&limit=1", 900003, 4, 2)
	check("comingsoon&region=us&limit=1", 900001, 5, 1)
	for _, key := range []string{"specials", "topsellers", "popularnew"} {
		check(key+"&limit=1", 900003, 1, 2)
	}
	if status, _ := getJSON(t, srv, "/api/v1/games?board=bogus"); status != 422 {
		t.Fatalf("unknown board status %d", status)
	}
}

func TestPriceFeedSortAndNewLow(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`
		UPDATE games SET hl_flag=1, history_low_state=CASE appid WHEN 900002 THEN 'recorded_low' ELSE 'unknown' END WHERE appid IN (900002,900003);
		UPDATE game_current_prices SET discount_percent=CASE appid WHEN 900002 THEN 90 ELSE 20 END WHERE region_code='CN';
	`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query        string
		total, first int
	}{
		{"deals&sort=updated", 3, 900003},
		{"deals&sort=discount", 3, 900002},
		{"deals_new&sort=updated", 1, 900002},
		{"new&sort=updated", 2, 900003},
	} {
		status, body := getJSON(t, srv, "/api/v1/games?flag="+tc.query)
		if status != 200 || body["total"] != float64(tc.total) || body["items"].([]any)[0].(map[string]any)["appid"] != float64(tc.first) {
			t.Fatalf("%s status %d total %v", tc.query, status, body["total"])
		}
	}
	if _, err := db.Exec("UPDATE game_current_prices SET discount_percent=0"); err != nil {
		t.Fatal(err)
	}
	_, body := getJSON(t, srv, "/api/v1/games?flag=deals&sort=updated")
	if body["total"] != float64(1) || body["items"].([]any)[0].(map[string]any)["appid"] != float64(900002) {
		t.Fatalf("unknown low without discount in feed: %v", body["total"])
	}
}

func TestBoardHydrationContinuesPastFilteredRanks(t *testing.T) {
	_, db := newTestHandler(t)
	if _, err := db.Exec("UPDATE games SET name='' WHERE appid=900003"); err != nil {
		t.Fatal(err)
	}
	ids := []int64{900004, 900001}
	for len(ids) < 100 {
		ids = append(ids, 900004)
	}
	ids = append(ids, 900003, 900002)
	mux := http.NewServeMux()
	Register(mux, db, nil, Options{
		BoardGet: func(context.Context, string) ([]int64, error) { return ids, nil },
		HydrateBoard: func(ctx context.Context, batch []int64) error {
			for _, id := range batch {
				if id == 900003 {
					_, err := db.ExecContext(ctx, "UPDATE games SET name='Third' WHERE appid=900003")
					return err
				}
			}
			return nil
		},
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	path := "/api/v1/games?board=topsellers&limit=1&region=cn"
	status, body := getJSON(t, srv, path)
	if status != 200 || body["total"] != float64(3) || body["hasMore"] != true {
		t.Fatalf("insufficient hydrated rows %d %v", status, body["total"])
	}
	_, next := getJSON(t, srv, path+"&after="+url.QueryEscape(body["nextCursor"].(string)))
	if next["items"].([]any)[0].(map[string]any)["boardRank"] != float64(101) {
		t.Fatal("missing rank after removed entries")
	}
}
