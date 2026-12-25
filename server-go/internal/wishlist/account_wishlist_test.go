package wishlist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccountWishlistTracksMembershipAndReadCutoff(t *testing.T) {
	pool, db := poolFixture(t)
	ctx := t.Context()
	_, err := db.Exec(`INSERT INTO tracked_accounts(steamid,kinds_json,created_at) VALUES
('a','{"wishlist":true}','2026-01-01'),('b','{"wishlist":true}','2026-01-02');
INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
VALUES('a',220,1,1,1,0,0,0,0),('a',620,0,0,0,0,0,1,0),('a',60,0,1,0,0,0,1,0);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Follow(ctx, 220, true); err != nil {
		t.Fatal(err)
	}
	var payload atomic.Value
	var denied atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if denied.Load() {
			w.Header().Set("X-EResult", "15")
		}
		fmt.Fprint(w, payload.Load())
	}))
	defer upstream.Close()
	now := time.Date(2026, 1, 3, 9, 0, 0, 0, wishlistZone)
	s := NewService(ctx, pool, ServiceOptions{Steam: NewSteam(SteamOptions{HTTPClient: upstream.Client(), WishlistURL: upstream.URL}), Now: func() time.Time { return now }})
	defer s.Close(context.Background())
	mux := http.NewServeMux()
	s.Register(mux)
	api := httptest.NewServer(mux)
	defer api.Close()
	call := func(method, path, body string, code int, dest any) {
		t.Helper()
		r, err := http.NewRequest(method, api.URL+"/api/v1/accounts/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response, err := api.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != code {
			t.Fatalf("%s %s: status=%d, want %d", method, path, response.StatusCode, code)
		}
		if dest != nil {
			if err := json.NewDecoder(response.Body).Decode(dest); err != nil {
				t.Fatal(err)
			}
		}
	}
	syncWish := func(sid, items string, added ...int64) {
		t.Helper()
		now = now.Add(time.Minute)
		payload.Store(`{"response":{"items":` + items + `}}`)
		result, err := s.SyncAccount(ctx, sid, false)
		if ids, ok := result["newWishlistAppids"].([]int64); err != nil || !ok || !slices.Equal(ids, added) {
			t.Fatalf("sync %s %v want additions=%v, err=%v", sid, result, added, err)
		}
	}
	type view struct {
		SteamID, SyncedAt string
		Total, NewCount   int
		OwnedAppIDs       []int64 `json:"ownedAppids"`
		Items             []struct {
			AppID          int64
			Priority       *int64
			AddedAt, NewAt *string
			Active, Owned  bool
		}
	}
	get := func(sid string, total, added int) view {
		t.Helper()
		var v view
		call("GET", sid+"/wishlist", "", 200, &v)
		if v.SteamID != sid || v.Total != total || len(v.Items) != total || v.NewCount != added {
			t.Fatalf("view=%+v want %d items %d new", v, total, added)
		}
		return v
	}
	call("GET", "missing/wishlist", "", 404, nil)
	owned := get("a", 0, 0).OwnedAppIDs
	slices.Sort(owned)
	if !slices.Equal(owned, []int64{60, 220}) {
		t.Fatalf("owned games including excluded entries: %v", owned)
	}
	if other := get("b", 0, 0).OwnedAppIDs; other == nil || len(other) != 0 {
		t.Fatalf("expected empty owned list for second account: %#v", other)
	}
	syncWish("a", `[{"appid":620,"priority":2,"date_added":1700000000}]`)
	syncWish("b", `[]`)
	baseline := get("a", 1, 0)
	first := baseline.Items[0]
	if first.Active || first.Priority == nil || *first.Priority != 2 || first.AddedAt == nil || *first.AddedAt != "2023-11-15T06:13:20.000000" || first.NewAt != nil {
		t.Fatalf("excluded membership=%+v", first)
	}
	const both = `[{"appid":620,"priority":0},{"appid":220,"priority":1},{"appid":220}]`
	syncWish("a", both, 220)
	syncWish("b", `[{"appid":220}]`, 220)
	a := get("a", 2, 1)
	accounts, err := s.Accounts(ctx)
	if err != nil || len(accounts) != 2 || accounts[1]["steamid"] != "a" || accounts[1]["wishlistCount"] != 2 || accounts[1]["newWishlistCount"] != 1 || accounts[1]["wishlistSyncedAt"] != a.SyncedAt || accounts[1]["itemCount"] != 1 || accounts[1]["ownedCount"] != 1 {
		t.Fatalf("account summary=%v, error=%v", accounts, err)
	}
	if a.Items[0].AppID != 220 || !a.Items[0].Owned || a.Items[0].NewAt == nil || *a.Items[0].NewAt != a.SyncedAt || a.Items[1].Priority == nil || *a.Items[1].Priority != 0 {
		t.Fatalf("order and additions=%+v", a)
	}
	syncWish("a", both)
	unchanged := get("a", 2, 1)
	denied.Store(true)
	payload.Store(`{"response":{"items":[]}}`)
	now = now.Add(time.Minute)
	if _, err := s.SyncAccount(ctx, "a", false); err == nil {
		t.Fatal("access denied was treated as an empty wishlist")
	}
	denied.Store(false)
	if v := get("a", 2, 1); v.SyncedAt != unchanged.SyncedAt || v.Items[0].AppID != 220 || v.Items[0].NewAt == nil {
		t.Fatal("access denial changed existing wishlist")
	}
	for _, bad := range []string{`{"response":{}}`, `{"response":{"items":null}}`, `{"response":{"items":[{"appid":0}]}}`, `{"response":{"items":[{"appid":220},{}]}}`} {
		payload.Store(bad)
		if _, err := s.SyncAccount(ctx, "a", false); err == nil {
			t.Fatalf("accepted invalid response %s", bad)
		}
		if v := get("a", 2, 1); v.SyncedAt != unchanged.SyncedAt {
			t.Fatal("failed sync moved cutoff")
		}
	}
	syncWish("a", `[{"appid":220},{"appid":730}]`, 730)
	var marked struct{ Marked int }
	call("POST", "a/wishlist/read", `{}`, 400, nil)
	call("POST", "a/wishlist/read", `{"through":"`+a.SyncedAt+`"}`, 200, &marked)
	after := get("a", 2, 1)
	if marked.Marked != 1 || after.Items[0].AppID != 730 || after.Items[0].NewAt == nil {
		t.Fatalf("mark through stale view changed newer additions: %+v", marked)
	}
	get("b", 1, 1)
	syncWish("a", `[]`)
	get("a", 0, 0)
	syncWish("a", `[{"appid":220}]`, 220)
	back := get("a", 1, 1)
	call("POST", "a/wishlist/read", `{"through":"`+back.SyncedAt+`"}`, 200, &marked)
	syncWish("a", `[{"appid":220}]`)
	get("a", 1, 0)
	accounts, err = s.Accounts(ctx)
	if err != nil || len(accounts) != 2 || accounts[0]["newWishlistCount"] != 1 || accounts[1]["newWishlistCount"] != 0 {
		t.Fatalf("read summary=%v, error=%v", accounts, err)
	}
}

func TestSyncVerifiedWishlistUsesExistingAccountAndPreservesOwned(t *testing.T) {
	pool, db := poolFixture(t)
	ctx := t.Context()
	_, err := db.Exec(`INSERT INTO tracked_accounts(steamid,platform,created_at,kinds_json) VALUES
('a','steam','2026-01-01','{"wishlist":true,"owned":true}'),
('ext:123','community','2026-01-01','{"wishlist":true}');
INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
VALUES('a',220,1,1,0,0,0,0,0),('ext:123',620,1,0,0,1,0,0,0);`)
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(ctx, pool, ServiceOptions{})
	defer s.Close(context.Background())
	view, err := s.accountWishlist(ctx, "ext:123")
	if err != nil || view.Total != 1 || view.Items[0].AppID != 620 {
		t.Fatal(view, err)
	}
	if !s.beginSync("a") || s.beginSync("a") {
		t.Fatal("account reservation not exclusive")
	}
	defer s.finishSync("a")
	before, err := s.tracked(ctx, db, "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncVerifiedWishlist(ctx, before, []Wish{}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncVerifiedWishlist(ctx, before, []Wish{{AppID: 220}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncVerifiedWishlist(ctx, before, nil); err == nil {
		t.Fatal("missing readback treated as empty list")
	}
	snapshot, err := s.tracked(ctx, db, "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE tracked_accounts SET kinds_json='{"wishlist":false,"owned":true}' WHERE steamid='a'`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncVerifiedWishlist(ctx, before, []Wish{{AppID: 730}}); err == nil {
		t.Fatal("readback reported saved after wishlist tracking was disabled")
	}
	after, err := s.tracked(ctx, db, "a")
	if err != nil || after.Synced != snapshot.Synced || after.WishlistSynced != snapshot.WishlistSynced {
		t.Fatal("disabled readback advanced account timestamps", err)
	}
	if _, err = db.Exec(`UPDATE tracked_accounts SET created_at='2026-02-01',kinds_json='{"wishlist":true}' WHERE steamid='a'`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncVerifiedWishlist(ctx, before, []Wish{}); err == nil {
		t.Fatal("readback crossed account re-registration")
	}
	view, err = s.accountWishlist(ctx, "a")
	if err != nil || view.NewCount != 1 || view.Total != 1 || view.Items[0].AppID != 220 || !view.Items[0].Owned || !view.Items[0].Active {
		t.Fatal(view, err)
	}
}
