package redeem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPostRegisterKeyKeepAliveAndDynamicProxy(t *testing.T) {
	var proxyMu sync.Mutex
	var activeProxy string
	var p1Hits, p2Hits atomic.Int32
	var sawClose atomic.Bool

	mkProxy := func(hits *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if r.Close {
				sawClose.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": 1,
				"purchase_receipt_info": map[string]any{
					"line_items": []any{map[string]any{"packageid": 1001, "line_item_description": "Test Package"}},
				},
			})
		}))
	}
	proxyA := mkProxy(&p1Hits)
	defer proxyA.Close()
	proxyB := mkProxy(&p2Hits)
	defer proxyB.Close()

	oldURL := registerKeyURL
	registerKeyURL = "http://steam.invalid/account/ajaxregisterkey/"
	defer func() { registerKeyURL = oldURL }()

	svc := NewService(nil, nil, ServiceOptions{
		Proxy: func(context.Context) (string, error) {
			proxyMu.Lock()
			defer proxyMu.Unlock()
			return activeProxy, nil
		},
	})
	defer svc.Close()

	proxyMu.Lock()
	activeProxy = proxyA.URL
	proxyMu.Unlock()
	code, body, err := svc.postRegisterKey(context.Background(), "steamLoginSecure=1||tok", "sess1", "AAAAA-BBBBB-CCCCC")
	if err != nil || code != http.StatusOK || body == "" {
		t.Fatalf("first call code=%d body=%q err=%v", code, body, err)
	}

	proxyMu.Lock()
	activeProxy = proxyB.URL
	proxyMu.Unlock()
	code, _, err = svc.postRegisterKey(context.Background(), "steamLoginSecure=1||tok", "sess1", "DDDDD-EEEEE-FFFFF")
	if err != nil || code != http.StatusOK {
		t.Fatalf("second call code=%d err=%v", code, err)
	}

	if p1Hits.Load() != 1 || p2Hits.Load() != 1 {
		t.Fatalf("expected per-call proxy resolution p1=%d p2=%d", p1Hits.Load(), p2Hits.Load())
	}
	if sawClose.Load() {
		t.Fatal("expected HTTP keep-alive reuse without Connection: close")
	}
}
