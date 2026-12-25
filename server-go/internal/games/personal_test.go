package games

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/metadata"
	"holdexar/server-go/internal/store"
)

func TestNotesScopedAndGroupsLive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
 VALUES(42,'Example',0,0,0,0,0,0,0,0,0,0,0,0,0);
 INSERT INTO tracked_accounts(steamid) VALUES ('alice'),('bob');
 INSERT INTO game_pass_arrivals(product_id,appid,region,platform,source_title,kind,starts_at,observed_at)
 VALUES('A',42,'US','PC','Example','upcoming','2099-01-01T15:00:00Z',datetime()),
 ('B',43,'US','PC','New','recent','',datetime());
 INSERT INTO follow_groups(kind,name,created_at,updated_at) VALUES('custom','A',date(),date()),('shared','B',date(),date());
 INSERT INTO follow_group_items(group_id,appid,added_at) VALUES(1,42,date()),(2,42,date());
 INSERT INTO monitor_targets(target_type,target_id) VALUES('game',42);
 INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',42,'share:2',1,1);`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, nil, Options{Writes: &WriteDeps{Gate: store.NewWriteGate(db, path)}})
	call := func(method, route, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/games/"+route, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	check := func(query, note string, count int) {
		t.Helper()
		var out map[int]personalGame
		got := call("POST", "personal?"+query, `{"appids":[42,43]}`, 200)
		if err := json.Unmarshal([]byte(got), &out); err != nil || len(out) != 2 || out[42].Note != note || len(out[42].Groups) != count {
			t.Fatal(got, err)
		}
		if strings.Contains(query, "groupsOnly=1") {
			if out[42].Arrival != nil || out[43].Arrival != nil {
				t.Fatal(got)
			}
		} else if out[42].Arrival == nil || out[42].Arrival.Kind != "upcoming" || out[42].Arrival.StartsAt != "2099-01-01T15:00:00Z" ||
			out[42].Arrival.URL != metadata.CatalogURL || out[43].Arrival == nil || out[43].Arrival.Kind != "recent" || out[43].Arrival.StartsAt != "" {
			t.Fatal(got)
		}
	}
	call("PUT", "42/note", `{"account":"alice","note":" 私人内容 "}`, 200)
	call("PUT", "42/note", `{"account":"unknown","note":"abc"}`, 404)
	call("PUT", "42/note", `{"account":"alice","note":"`+strings.Repeat("字", 1001)+`"}`, 422)
	check("account=alice", "私人内容", 2)
	check("account=bob", "", 2)
	check("account=alice&groupsOnly=1", "", 2)
	if _, err = db.Exec("UPDATE monitor_sources SET active=0"); err != nil {
		t.Fatal(err)
	}
	check("account=alice", "私人内容", 1)
	call("PUT", "42/note", `{"account":"alice","note":" "}`, 200)
	check("account=alice", "", 1)
}
