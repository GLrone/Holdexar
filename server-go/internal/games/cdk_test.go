package games

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCDKHTTPGetStatusBodyLimitAndProxyDisableKeepAlives(t *testing.T) {
	var sawClose atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Close {
			sawClose.Store(true)
		}
		switch r.URL.Path {
		case "/status502":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"success":false,"error":"bad gateway"}`))
		case "/status404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":200,"rows":[]}`))
		case "/oversize":
			_, _ = w.Write([]byte(strings.Repeat("a", 256)))
		default:
			_, _ = w.Write([]byte(`{"success":true,"result":{"keyPrice":15,"id":"g1"}}`))
		}
	}))
	defer srv.Close()

	f := newCDKFetcher(nil, nil)
	if _, err := f.httpGet(context.Background(), srv.URL+"/status502", "", ""); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("expected HTTP 502 error, got %v", err)
	}
	if _, err := f.httpGet(context.Background(), srv.URL+"/status404", "", ""); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("expected HTTP 404 error, got %v", err)
	}

	oldSteampy := cdkSteampyURL
	cdkSteampyURL = srv.URL + "/status502"
	defer func() { cdkSteampyURL = oldSteampy }()
	sub := int64(42)
	res := f.fetchSteampy(context.Background(), 10, &sub, "")
	if res.Error == "" || !strings.Contains(res.Error, "HTTP 502") {
		t.Fatalf("expected fetchSteampy Error on HTTP 502, got %+v", res)
	}

	origLimit := cdkBodyLimit
	cdkBodyLimit = 128
	t.Cleanup(func() { cdkBodyLimit = origLimit })
	if _, err := f.httpGet(context.Background(), srv.URL+"/oversize", "", ""); err == nil || !strings.Contains(err.Error(), "超出上限") {
		t.Fatalf("expected oversized body error, got %v", err)
	}

	body, err := f.httpGet(context.Background(), "http://cdk.invalid/ok", srv.URL, "https://steampy.com/")
	if err != nil || !strings.Contains(string(body), `"keyPrice":15`) {
		t.Fatalf("proxy httpGet failed: body=%q err=%v", body, err)
	}
	if !sawClose.Load() {
		t.Fatal("expected DisableKeepAlives on cloned proxy transport")
	}
}

func TestCDKHTTPGetFallsBackDirectWhenProxyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()
	f := newCDKFetcher(nil, nil)
	body, err := f.httpGet(context.Background(), srv.URL, "http://127.0.0.1:1", "")
	if err != nil || !strings.Contains(string(body), "success") {
		t.Fatalf("dead proxy should fall back to direct: body=%q err=%v", body, err)
	}
}
