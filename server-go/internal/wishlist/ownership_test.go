package wishlist

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPrimaryOwnershipScope(t *testing.T) {
	pool, db := poolFixture(t)
	ctx := t.Context()
	s := NewService(ctx, pool, ServiceOptions{})
	defer s.Close(ctx)
	mux := http.NewServeMux()
	s.Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	_, err := db.Exec(`
INSERT INTO tracked_accounts(steamid,created_at) VALUES('main','2026-01-01'),('other','2026-01-02');
INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool) VALUES
 ('main',1,1,1,0,0,0,0,0),('main',2,1,0,0,1,0,0,0),('main',3,1,0,0,1,0,0,0),
 ('other',4,1,1,0,0,0,0,0),('other',5,1,0,0,1,0,0,0),('main',10,0,1,0,0,0,0,0);
INSERT INTO family_groups(steamid,family_groupid,fetch_ok,member_count,updated_at) VALUES('main','here',1,3,'2026-01-01'),('other','there',1,1,'2026-01-02');
INSERT INTO family_library_snapshots(appid,family_groupid,owners_json,time_acquired,presence,excluded,updated_at) VALUES
 (1,'here','["main","other"]',0,0,0,'2026-01-01'),(3,'here','["other"]',0,0,0,'2026-01-01'),
 (6,'here','["relative"]',0,0,0,'2026-01-01'),(7,'here','["other"]',0,0,1,'2026-01-01'),
 (8,'here','["main"]',0,0,1,'2026-01-01'),(9,'there','["other"]',0,0,0,'2026-01-01'),
 (11,'here','[]',0,0,0,'2026-01-01'),(12,'here','["relative"]',0,0,0,'2026-01-01');`)
	if err != nil {
		t.Fatal(err)
	}
	type fact struct {
		Type       string
		Owners     []string
		Wishlisted bool
	}
	bound := false
	read := func(query string, want int) map[string]fact {
		t.Helper()
		res, e := server.Client().Get(server.URL + "/api/v1/ownership?appids=1,2,3,4,5,6,7,8,9,10,11" + query)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(query, res.StatusCode)
		}
		if want != 200 {
			return nil
		}
		var dto struct {
			Ownerships   map[string]fact
			PrimaryBound *bool
		}
		if e = json.NewDecoder(res.Body).Decode(&dto); e != nil || dto.Ownerships == nil {
			t.Fatal(dto, e)
		}
		if query == "&scope=primary" && (dto.PrimaryBound == nil || *dto.PrimaryBound != bound) {
			t.Fatal("primary account scope missing", dto)
		}
		if query == "" && dto.PrimaryBound != nil {
			t.Fatal("default scope changed")
		}
		return dto.Ownerships
	}
	if got := read("&scope=primary", 200); len(got) != 0 {
		t.Fatalf("unbound ownership %v", got)
	}
	_, err = db.Exec(`INSERT INTO steam_accounts(steam_id,cookies,persona_name,avatar_url,is_active,is_online,in_game,bound_at,wallet_error,wallet_backoff_level,wallet_fail_streak,wallet_frozen) VALUES('main','','','',0,0,'','2026-01-01','',0,0,0),('other','','','',1,0,'','2026-01-02','',0,0,0)`)
	if err != nil {
		t.Fatal(err)
	}
	bound = true
	all := read("", 200)
	if len(all) != 5 || all["4"].Type != "family" || all["5"].Type != "wishlist" || all["2"].Wishlisted {
		t.Fatal(all)
	}
	got := read("&scope=primary", 200)
	if len(got) != 5 || got["1"].Type != "owned" || len(got["1"].Owners) != 1 || got["2"].Type != "wishlist" || !got["2"].Wishlisted || got["3"].Type != "family" || !got["3"].Wishlisted || got["6"].Type != "family" || got["8"].Type != "owned" {
		t.Fatalf("primary ownership %v", got)
	}
	read("&scope=invalid", 422)
}
