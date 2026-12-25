package wishlist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestWishlistImportJob(t *testing.T) {
	const count = 103
	type progress struct {
		Status, Source, JobID   string
		Total, BatchSize        int
		Added, Skipped, Pending []int64
		Verified, Saved         bool
	}
	for _, tc := range []struct {
		name                  string
		blockAt               int
		cancel, failFirstRead bool
	}{
		{name: "one confirmation across batches"},
		{name: "restart after unacknowledged write", blockAt: 56},
		{name: "cancel survives restart", blockAt: 2, cancel: true},
		{name: "resume during retry wait", failFirstRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, db := poolFixture(t)
			_, err := db.Exec(`INSERT INTO tracked_accounts(steamid,platform,created_at,wishlist_synced_at,kinds_json) VALUES
 ('a','steam','2026-01-01','2026-01-02','{"wishlist":true}'),
 ('b','steam','2026-01-01','2026-01-02','{"wishlist":true}'),
 ('ext:123','community','2026-01-01','2026-01-02','{"wishlist":true}');
 INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
 VALUES ('b',9002,1,0,0,1,0,0,0);`)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]int64, count)
			follows := []map[string]int64{{"appid": 9999}}
			for i := range ids {
				ids[i] = int64(1001 + i)
				follows = append(follows, map[string]int64{"appid": ids[i]})
			}
			runner := &fakeProviderRunner{handler: func(cmd string, payload map[string]any) (any, error) {
				if cmd != "sync" || payload["userId"] != "123" || payload["scope"] != "following" {
					t.Errorf("unexpected source request %q", cmd)
				}
				return map[string]any{"ok": true, "userId": "123", "items": follows}, nil
			}}

			var mu sync.Mutex
			var writes []int64
			var reads []int
			blocked, interrupted := make(chan struct{}), make(chan struct{})
			failed := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/owned":
					if r.URL.Query().Get("steamid") != "a" || r.URL.Query().Get("access_token") != "bound-a" {
						t.Error("wrong library account")
					}
					fmt.Fprint(w, `{"response":{"games":[]}}`)
				case "/list":
					if r.Method != "GET" || r.URL.Query().Get("steamid") != "a" || r.URL.Query().Get("access_token") != "bound-a" {
						t.Error("wrong wishlist read")
					}
					mu.Lock()
					reads = append(reads, len(writes))
					first := len(reads) == 1
					items := make([]map[string]int64, len(writes))
					for i, id := range writes {
						items[i] = map[string]int64{"appid": id}
					}
					mu.Unlock()
					if first && tc.failFirstRead {
						w.WriteHeader(http.StatusServiceUnavailable)
						close(failed)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"items": items}})
				case "/add":
					id, err := strconv.ParseInt(r.PostFormValue("appid"), 10, 64)
					if err != nil || r.Method != "POST" || r.PostFormValue("access_token") != "bound-a" {
						t.Error("wrong wishlist write")
					}
					mu.Lock()
					writes = append(writes, id)
					n := len(writes)
					mu.Unlock()
					if n == tc.blockAt {
						// 模拟 Steam 已保存，但响应尚未送达。
						close(blocked)
						select {
						case <-r.Context().Done():
							close(interrupted)
						case <-t.Context().Done():
						}
						return
					}
					fmt.Fprint(w, `{"response":{}}`)
				default:
					t.Error("unexpected upstream request")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)

			var svc *Service
			var api *httptest.Server
			start := func() {
				steam := NewSteam(SteamOptions{
					HTTPClient: upstream.Client(), WishlistURL: upstream.URL + "/list", AddWishlistURL: upstream.URL + "/add", OwnedURL: upstream.URL + "/owned",
					BoundToken: func(_ context.Context, sid string) (string, error) { return "bound-" + sid, nil },
				})
				svc = NewService(t.Context(), pool, ServiceOptions{Steam: steam, ProviderRunner: runner})
				mux := http.NewServeMux()
				svc.Register(mux)
				api = httptest.NewServer(mux)
				api.Client().Timeout = 5 * time.Second
			}
			stop := func() {
				t.Helper()
				if api == nil {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				err := svc.Close(ctx)
				api.Close()
				api = nil
				if err != nil {
					t.Fatal(err)
				}
			}
			start()
			t.Cleanup(stop)
			call := func(method, sid, suffix string, body []byte) *progress {
				t.Helper()
				req, err := http.NewRequest(method, api.URL+"/api/v1/accounts/"+sid+"/wishlist/import"+suffix, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				resp, err := api.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var p *progress
				if err := json.NewDecoder(resp.Body).Decode(&p); err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("%s %s: HTTP %d, decode: %v", method, req.URL.Path, resp.StatusCode, err)
				}
				return p
			}
			waitForStatus := func(status string) *progress {
				t.Helper()
				deadline := time.Now().Add(15 * time.Second)
				for {
					p := call("GET", "a", "", nil)
					if p != nil && p.Status == status {
						return p
					}
					if time.Now().After(deadline) {
						t.Fatalf("waiting for %s, last progress: %+v", status, p)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			await := func(signal <-chan struct{}, what string) {
				t.Helper()
				select {
				case <-signal:
				case <-time.After(10 * time.Second):
					t.Fatalf("timed out waiting for %s", what)
				}
			}
			if p := call("GET", "a", "", nil); p != nil {
				t.Fatalf("unexpected existing job: %+v", p)
			}
			body, err := json.Marshal(map[string]any{"source": "ext:123", "appids": ids})
			if err != nil {
				t.Fatal(err)
			}
			p := call("POST", "a", "", body)
			if p == nil || p.JobID == "" || p.Source != "ext:123" || p.Total != count || p.BatchSize != 50 || (p.Status != "running" && p.Status != "waiting") {
				t.Fatalf("unexpected start: %+v", p)
			}
			if tc.failFirstRead {
				await(failed, "transient read failure")
				waitForStatus("waiting")
				call("POST", "a", "/resume?jobId="+p.JobID, nil)
			}
			var readsBeforeRestart int
			if tc.blockAt > 0 {
				await(blocked, "in-flight add")
				for range 2 {
					p = call("GET", "a", "", nil)
					if p == nil || p.Status != "running" || len(p.Added) != (tc.blockAt-1)/50*50 {
						t.Fatalf("progress during batch: %+v", p)
					}
				}
				if other := call("GET", "b", "", nil); other != nil {
					t.Fatalf("other account sees job: %+v", other)
				}
				if tc.cancel {
					if _, err := svc.changeImport(t.Context(), "a", "cancel", importRequest{jobID: "stale"}); err == nil {
						t.Fatal("stale page cancelled a different import")
					}
					call("POST", "a", "/cancel?jobId="+p.JobID, nil)
					waitForStatus("cancelled")
					await(interrupted, "explicit cancellation")
				}
				stop()
				await(interrupted, "request cancellation")
				mu.Lock()
				readsBeforeRestart = len(reads)
				mu.Unlock()
				start()
			}
			if tc.cancel {
				waitForStatus("cancelled")
			} else {
				p = waitForStatus("completed")
				slices.Sort(p.Added)
				if !p.Verified || !p.Saved || !slices.Equal(p.Added, ids) || len(p.Skipped) != 0 || len(p.Pending) != 0 {
					t.Fatalf("unexpected receipt: %+v", p)
				}
				view, err := svc.accountWishlist(t.Context(), "a")
				if err != nil || view.Total != count {
					t.Fatalf("saved %d of %d: %v", view.Total, count, err)
				}
			}
			other, err := svc.accountWishlist(t.Context(), "b")
			if err != nil || other.Total != 1 || other.Items[0].AppID != 9002 || call("GET", "b", "", nil) != nil {
				t.Fatalf("other account changed: %+v, %v", other, err)
			}
			stop()
			mu.Lock()
			defer mu.Unlock()
			if tc.cancel {
				if len(writes) != tc.blockAt {
					t.Fatalf("continued after cancellation: %v", writes)
				}
				return
			}
			slices.Sort(writes)
			if !slices.Equal(writes, ids) {
				t.Fatalf("missing or duplicate writes: %v", writes)
			}
			if tc.blockAt > 0 {
				if len(reads) <= readsBeforeRestart || reads[readsBeforeRestart] != tc.blockAt {
					t.Fatalf("restart did not re-read before adding: %v", reads)
				}
				return
			}
			for _, n := range []int{0, 50, 100, count} {
				if !slices.Contains(reads, n) {
					t.Fatalf("missing readback after %d writes: %v", n, reads)
				}
			}
		})
	}
}
