package wishlist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestImportOnlyConfirmedWishlistDifference(t *testing.T) {
	pool, db := poolFixture(t)
	_, err := db.Exec(`INSERT INTO tracked_accounts(steamid,platform,created_at,wishlist_synced_at,kinds_json) VALUES
 ('a','steam','2026-01-01','2026-01-02','{"wishlist":true}'),
 ('b','steam','2026-01-01','2026-01-02','{"wishlist":true}'),
 ('ext:123','community','2026-01-01','2026-01-02','{"wishlist":true}');
 INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
 VALUES ('a',50,1,1,0,0,0,0,0),('a',10,1,0,0,1,0,0,0),('b',20,1,0,0,1,0,0,0);`)
	if err != nil {
		t.Fatal(err)
	}
	uid := "123"
	disable := false
	runner := &fakeProviderRunner{handler: func(cmd string, payload map[string]any) (any, error) {
		if cmd != "sync" || payload["userId"] != "123" || payload["scope"] != "following" {
			t.Fatalf("wrong account")
		}
		if disable {
			if _, e := db.Exec(`UPDATE tracked_accounts SET kinds_json='{"wishlist":false}' WHERE steamid='ext:123'`); e != nil {
				t.Fatal(e)
			}
		}
		return map[string]any{"ok": true, "userId": uid, "items": []map[string]int64{{"appid": 10}, {"appid": 20}, {"appid": 30}, {"appid": 40}, {"appid": 50}, {"appid": 60}}}, nil
	}}
	var writes []string
	var added, failRead bool
	var ownedResponse atomic.Int32
	disconnected, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	var accepted atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/owned":
			switch ownedResponse.Load() {
			case 1:
				fmt.Fprint(w, `{"response":{"games":[{"appid":20}]}}`)
			case 2:
				w.Header().Set("X-EResult", "15")
				fmt.Fprint(w, `{"response":{}}`)
			default:
				fmt.Fprint(w, `{"response":{"games":[]}}`)
			}
		case "/add":
			if r.Method != "POST" || r.URL.RawQuery != "" || r.PostFormValue("access_token") != "bound-a" {
				t.Error("invalid write")
			}
			appid := r.PostFormValue("appid")
			writes = append(writes, appid)
			if appid == "20" {
				added = true
			}
			if appid == "40" {
				failRead = true
			}
			if appid == "60" {
				accepted.Store(true)
				disconnect()
			}
			fmt.Fprint(w, `{"response":{}}`)
		case "/list":
			if r.URL.Query().Get("steamid") != "a" || r.URL.Query().Get("access_token") != "bound-a" {
				t.Error("wrong read")
			}
			if failRead {
				w.WriteHeader(503)
				return
			}
			items := []map[string]int64{{"appid": 10}}
			if added {
				items = append(items, map[string]int64{"appid": 20})
			}
			if accepted.Load() {
				items = append(items, map[string]int64{"appid": 60})
			}
			json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"items": items}})
		default:
			t.Error("unexpected URL")
		}
	}))
	defer upstream.Close()
	steam := NewSteam(SteamOptions{HTTPClient: upstream.Client(), WishlistURL: upstream.URL + "/list", AddWishlistURL: upstream.URL + "/add", OwnedURL: upstream.URL + "/owned",
		BoundToken: func(_ context.Context, sid string) (string, error) {
			if sid == "a" {
				return "bound-a", nil
			}
			return "", fmt.Errorf("sensitive")
		}})
	svc := NewService(t.Context(), pool, ServiceOptions{Steam: steam, ProviderRunner: runner})
	defer svc.Close(context.Background())
	mux := http.NewServeMux()
	svc.Register(mux)
	preview := httptest.NewRecorder()
	mux.ServeHTTP(preview, httptest.NewRequest("GET", "/api/v1/accounts/ext:123/wishlist/following", nil))
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "[10,20,30,40,50,60]") || len(writes) != 0 {
		t.Fatal(preview.Body.String())
	}
	call := func(target, source, ids string, status int) importResult {
		t.Helper()
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("POST", "/api/v1/accounts/"+target+"/wishlist/import", strings.NewReader(`{"source":"`+source+`","appids":`+ids+`}`)))
		if rr.Code != status || strings.Contains(rr.Body.String(), "sensitive") {
			t.Fatalf("HTTP %d: %s", rr.Code, rr.Body)
		}
		var out importResult
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	call("b", "ext:123", "[20]", 400)
	call("a", "b", "[20]", 400)
	call("a", "ext:123", "[]", 422)
	batch := func(ids ...int64) (importResult, error) {
		return svc.importWishlist(t.Context(), "a", importRequest{Source: "ext:123", AppIDs: ids})
	}
	uid = "wrong"
	if _, err := batch(20); err == nil {
		t.Fatal("wrong source accepted")
	}
	uid = "123"
	if !svc.beginSync("a") {
		t.Fatal("unexpected lock")
	}
	if _, err := batch(20); err != errImportBusy {
		t.Fatal("busy account not protected", err)
	}
	svc.finishSync("a")
	ownedResponse.Store(1)
	if out, err := batch(20); err != nil || !slices.Equal(out.Skipped, []int64{20}) || len(writes) != 0 {
		t.Fatal("recent purchase not excluded", out, err, writes)
	}
	ownedResponse.Store(2)
	if _, err := batch(20); err == nil || len(writes) != 0 {
		t.Fatal("library read failure allowed an add", err, writes)
	}
	ownedResponse.Store(0)
	disable = true
	canceled, err := batch(20)
	if !errors.Is(err, errImportChanged) || len(writes) > 0 || len(canceled.Pending) != 1 || canceled.Saved {
		t.Fatal(writes, canceled, err)
	}
	disable = false
	if _, e := db.Exec(`UPDATE tracked_accounts SET kinds_json='{"wishlist":true}' WHERE steamid='ext:123'`); e != nil {
		t.Fatal(e)
	}
	out, err := batch(10, 20, 20, 30, 50, 99)
	if err != nil || !out.Verified || !out.Saved || !slices.Equal(out.Added, []int64{20}) || !slices.Equal(out.Pending, []int64{30}) || !slices.Equal(out.Skipped, []int64{10, 50, 99}) || !slices.Equal(writes, []string{"20", "30"}) {
		t.Fatal(out, writes)
	}
	out, err = batch(10, 20)
	if err != nil || !out.Saved || len(writes) != 2 || len(out.Skipped) != 2 {
		t.Fatal(out, writes)
	}
	out, err = batch(40)
	if err != nil || out.Saved || out.Verified || len(out.Added) != 0 || !slices.Equal(out.Pending, []int64{40}) {
		t.Fatal(out)
	}
	view, err := svc.accountWishlist(t.Context(), "a")
	if err != nil || view.Total != 2 || view.NewCount != 1 {
		t.Fatal(view, err)
	}
	failRead = false
	out, err = svc.importWishlist(disconnected, "a", importRequest{Source: "ext:123", AppIDs: []int64{60, 30}})
	if err != nil || !out.Saved || !out.Verified || !slices.Equal(out.Added, []int64{60}) || !slices.Equal(out.Pending, []int64{30}) || !slices.Equal(writes, []string{"20", "30", "40", "60"}) {
		t.Fatal("disconnected during add", out, writes, err)
	}
	view, err = svc.accountWishlist(t.Context(), "a")
	if err != nil || view.Total != 3 || view.NewCount != 2 {
		t.Fatal(view, err)
	}
}
