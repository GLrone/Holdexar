package account

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRefreshSessionPrefersStoreCookieAndRetainsRefresh(t *testing.T) {
	const sid = "76561198000000001"
	var base string
	seen := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "Mozilla/5.0 (Windows NT 10.0; Win64; x64)" || r.Header.Get("Accept-Language") != "zh-CN,zh;q=0.9,en;q=0.8" {
			t.Error("missing browser request headers")
		}
		if r.Method != "POST" || r.ParseMultipartForm(1<<20) != nil {
			t.Error("wrong request")
			w.WriteHeader(400)
			return
		}
		if r.URL.Path == "/finalize" {
			if r.FormValue("nonce") != "refresh-token" || r.FormValue("sessionid") == "" {
				t.Error("missing finalize fields")
			}
			json.NewEncoder(w).Encode(map[string]any{"transfer_info": []any{map[string]any{"url": base + "/store", "params": map[string]any{"nonce": "store"}}, map[string]any{"url": base + "/community", "params": map[string]any{"nonce": "community"}}}})
			return
		}
		if r.FormValue("steamID") != sid {
			t.Error("wrong owner")
		}
		seen++
		http.SetCookie(w, &http.Cookie{Name: "steamLoginSecure", Value: sid + "%7C%7C" + strings.TrimPrefix(r.URL.Path, "/")})
	}))
	defer srv.Close()
	base = srv.URL
	c := NewSteamClient(SteamOptions{HTTPClient: srv.Client(), FinalizeURL: base + "/finalize"})
	raw := "sessionid=old; steamCountry=US; steamLoginSecure=" + sid + "||old; steamRefresh_steam=" + sid + "||refresh-token; steamRememberLogin=true"
	renewed, e := c.RefreshSession(context.Background(), raw)
	if e != nil || CookieSteamID(renewed) != sid || RefreshToken(renewed) != "refresh-token" || seen != 2 {
		t.Fatalf("session refresh failed: %v", e)
	}
	jar := ParseCookies(renewed)
	if jar["steamCountry"] != "US" || jar["steamRememberLogin"] != "true" || jar["sessionid"] == "old" {
		t.Fatal("inherited cookie lost")
	}
	if !strings.HasSuffix(jar["steamLoginSecure"], "store") {
		t.Fatal("store cookie was overwritten")
	}
}

func TestRefreshRejectsUnknownTransferHostAndWrongAccount(t *testing.T) {
	const sid = "76561198000000001"
	mode := "host"
	var base string
	transfers := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/finalize" {
			endpoint := "http://127.0.0.1:1/leak"
			if mode == "owner" {
				endpoint = base + "/transfer"
			}
			fmt.Fprintf(w, `{"transfer_info":[{"url":%q,"params":{"auth":"fixture-only"}}]}`, endpoint)
			return
		}
		transfers++
		http.SetCookie(w, &http.Cookie{Name: "steamLoginSecure", Value: "76561198000000002||wrong"})
	}))
	defer srv.Close()
	base = srv.URL
	c := NewSteamClient(SteamOptions{HTTPClient: srv.Client(), FinalizeURL: base + "/finalize", Sleep: func(context.Context, time.Duration) error { return nil }})
	for _, value := range []string{"host", "owner"} {
		mode = value
		if _, e := c.RefreshSession(context.Background(), "steamLoginSecure="+sid+"||old; steamRefresh_steam="+sid+"||refresh"); e == nil {
			t.Fatal("unsafe renewal accepted")
		}
	}
	if transfers != 1 {
		t.Fatal("unexpected transfer calls", transfers)
	}
}

func TestSessionTransferLogsSiteAndReason(t *testing.T) {
	const sid = "76561198000000001"
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	client := &http.Client{Transport: loginRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: http.StatusOK, Request: r, Body: http.NoBody, Header: make(http.Header)}
		switch r.URL.Hostname() {
		case "login.steampowered.com":
			response.Body = io.NopCloser(strings.NewReader(`{"transfer_info":[{"url":"https://store.steampowered.com/login/settoken?nonce=private-fixture"},{"url":"https://help.steampowered.com/login/settoken"},{"url":"https://steamcommunity.com/login/settoken"}]}`))
		case "store.steampowered.com":
			return nil, fmt.Errorf("private-fixture: %w", context.DeadlineExceeded)
		case "help.steampowered.com":
			response.StatusCode = http.StatusServiceUnavailable
		case "steamcommunity.com":
			response.Header.Set("Set-Cookie", "steamLoginSecure="+sid+"||fallback")
		default:
			t.Fatalf("unexpected destination %s", r.URL.Hostname())
		}
		return response, nil
	})}
	steam := NewSteamClient(SteamOptions{HTTPClient: client, Sleep: func(context.Context, time.Duration) error { return nil }})
	cookie, err := steam.WebCookies(context.Background(), "private-fixture", sid, nil)
	if err != nil || CookieSteamID(cookie) != sid {
		t.Fatalf("fallback login failed: %v", err)
	}
	for _, expected := range []string{"站点=store.steampowered.com", "原因=请求超时", "站点=help.steampowered.com", `原因="HTTP 503"`} {
		if !strings.Contains(logs.String(), expected) {
			t.Errorf("missing %q in logs: %s", expected, logs.String())
		}
	}
	if strings.Contains(logs.String(), "private-fixture") || strings.Contains(logs.String(), sid) {
		t.Fatal("session failure log contains sensitive fields")
	}
}
