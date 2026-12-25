package wishlist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"holdexar/server-go/internal/secretbox"
)

type fakeProviderRunner struct {
	mu      sync.Mutex
	calls   []string
	lastReq map[string]any
	handler func(subcmd string, payload map[string]any) (any, error)
}

func (f *fakeProviderRunner) Available(context.Context) bool { return true }

func (f *fakeProviderRunner) Run(_ context.Context, subcmd string, payload any) ([]byte, error) {
	raw, _ := json.Marshal(payload)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	f.mu.Lock()
	f.calls = append(f.calls, subcmd)
	f.lastReq = m
	f.mu.Unlock()
	if f.handler == nil {
		return nil, errors.New("unconfigured")
	}
	res, err := f.handler(subcmd, m)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func syncUntilDone(t *testing.T, s *Service, sid string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		res, err := s.SyncAccount(context.Background(), sid, false)
		if err != nil {
			t.Fatal(err)
		}
		if res["inflight"] != true {
			return res
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for inflight sync")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCommunityAccountAnonymousSyncAndCleanup(t *testing.T) {
	pool, db := poolFixture(t)
	ctx := context.Background()
	dataDir := t.TempDir()

	resume := make(chan struct{})
	var syncItemsMu sync.Mutex
	syncItems := []map[string]any{{"appid": 730, "addedAt": 0}, {"appid": 570, "addedAt": 1700000000}}
	runner := &fakeProviderRunner{
		handler: func(subcmd string, payload map[string]any) (any, error) {
			switch subcmd {
			case "resolve":
				return map[string]any{
					"ok":       true,
					"userId":   "100002",
					"nickname": "CommunityUser",
					"avatar":   "data:image/png;base64,iVBORw0KGgo=",
				}, nil
			case "sync":
				if payload["authMode"] != "anonymous" || payload["userId"] != "100002" {
					t.Fatalf("unexpected sync payload: %#v", payload)
				}
				<-resume
				syncItemsMu.Lock()
				cur := append([]map[string]any(nil), syncItems...)
				syncItemsMu.Unlock()
				return map[string]any{
					"ok":       true,
					"userId":   "100002",
					"nickname": "CommunityUserUpdated",
					"avatar":   "data:image/png;base64,iVBORw0KGgo=",
					"items":    cur,
				}, nil
			default:
				return map[string]any{"ok": false, "error": "unexpected"}, nil
			}
		},
	}

	s := NewService(ctx, pool, ServiceOptions{DataDir: dataDir, ProviderRunner: runner})
	t.Cleanup(func() { s.Close(context.Background()) })
	mux := http.NewServeMux()
	s.Register(mux)

	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	body := `{"platform":"community","steamid":"100002","label":"MyTag"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("add status=%d body=%s", rec.Code, rec.Body.String())
	}
	var added map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	sid, _ := added["steamid"].(string)
	if sid != "ext:100002" || added["platform"] != platformCommunity {
		t.Fatalf("unexpected add response: %#v", added)
	}

	if pending, err := s.Accounts(ctx); err != nil || len(pending) != 1 || pending[0]["syncing"] != true {
		t.Fatalf("missing initial sync state: %v %v", pending, err)
	}
	release()

	// Duplicate account should fail cleanly.
	reqDup := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(body))
	recDup := httptest.NewRecorder()
	mux.ServeHTTP(recDup, reqDup)
	if recDup.Code != 400 {
		t.Fatalf("duplicate status=%d body=%s", recDup.Code, recDup.Body.String())
	}

	// Wait for the background RequestSync triggered by bind (or run explicit sync once idle).
	res := syncUntilDone(t, s, sid)
	if res["wishlistCount"] != 2 || res["active"] != 2 {
		t.Fatalf("sync result=%#v", res)
	}
	for _, id := range []int64{730, 570} {
		snap, err := pool.Monitor.Snapshot(ctx, "game", id)
		if err != nil || snap["state"] != "active" {
			t.Fatalf("monitor state id=%d snap=%#v err=%v", id, snap, err)
		}
	}

	// Non-Steam account cannot enable owned tracking and is excluded from OwnedLibrary.
	if _, err := s.UpdateKinds(ctx, sid, map[string]bool{"owned": true}); err == nil {
		t.Fatal("expected error enabling owned on community account")
	}
	lib, err := s.OwnedLibrary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(lib["accounts"].([]map[string]any)) != 0 {
		t.Fatalf("community account should not appear in OwnedLibrary: %#v", lib["accounts"])
	}

	// Emptying remote wishlist releases previously wishlisted items.
	syncItemsMu.Lock()
	syncItems = nil
	syncItemsMu.Unlock()
	res = syncUntilDone(t, s, sid)
	if res["active"] != 0 {
		t.Fatalf("empty sync result=%#v", res)
	}
	snap, err := pool.Monitor.Snapshot(ctx, "game", 730)
	if err != nil || snap["state"] != "released" {
		t.Fatalf("expected released after wishlist cleared: snap=%#v err=%v", snap, err)
	}

	// List Accounts includes platform metadata.
	accounts, err := s.Accounts(ctx)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("accounts=%#v err=%v", accounts, err)
	}
	if accounts[0]["syncing"] != false || accounts[0]["platform"] != platformCommunity || accounts[0]["externalId"] != "100002" || accounts[0]["hasAuth"] != false || accounts[0]["friendCode"] != nil {
		t.Fatalf("unexpected account metadata: %#v", accounts[0])
	}

	// Unbind cleans up row and items.
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/v1/accounts/"+sid, nil)
	recDel := httptest.NewRecorder()
	mux.ServeHTTP(recDel, reqDel)
	if recDel.Code != 200 {
		t.Fatalf("delete status=%d body=%s", recDel.Code, recDel.Body.String())
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tracked_accounts`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("tracked_accounts not empty: count=%d err=%v", count, err)
	}
}

func TestCommunityQRLoginEncryptsCredentialsAndRemovesOnUnbind(t *testing.T) {
	pool, db := poolFixture(t)
	ctx := context.Background()
	dataDir := t.TempDir()
	pollStep := 0
	runner := &fakeProviderRunner{
		handler: func(subcmd string, payload map[string]any) (any, error) {
			switch subcmd {
			case "qr-start":
				return map[string]any{
					"ok":      true,
					"qrUrl":   "https://example.invalid/qr?token=12345678-1234-1234-1234-1234567890ab",
					"qrToken": "12345678-1234-1234-1234-1234567890ab",
					"expire":  120,
					"cookies": map[string]string{"sid": "init-cookie"},
				}, nil
			case "qr-poll":
				pollStep++
				if payload["cookies"].(map[string]any)["sid"] != "init-cookie" {
					t.Fatalf("missing initial qr cookies in poll payload: %#v", payload)
				}
				if pollStep == 1 {
					return map[string]any{"ok": true, "state": "wait", "cookies": map[string]string{"sid": "init-cookie"}}, nil
				}
				return map[string]any{
					"ok":       true,
					"state":    "ok",
					"userId":   "100001",
					"nickname": "QRUser",
					"avatar":   "",
					"cookies":  map[string]string{"session_token": "secret-session-token", "uid": "100001"},
				}, nil
			case "sync":
				c, _ := payload["cookies"].(map[string]any)
				if payload["authMode"] != "authenticated" || c["session_token"] != "secret-session-token" {
					t.Fatalf("authenticated sync missing decrypted cookies: %#v", payload)
				}
				return map[string]any{
					"ok":     true,
					"userId": "100001",
					"items":  []map[string]any{{"appid": 1091500, "addedAt": 0}},
				}, nil
			default:
				return nil, errors.New("unexpected subcmd")
			}
		},
	}

	s := NewService(ctx, pool, ServiceOptions{DataDir: dataDir, ProviderRunner: runner})
	t.Cleanup(func() { s.Close(context.Background()) })
	mux := http.NewServeMux()
	s.Register(mux)

	reqStart := httptest.NewRequest(http.MethodPost, "/api/v1/accounts/provider/qr/start", bytes.NewBufferString(`{"platform":"community"}`))
	recStart := httptest.NewRecorder()
	mux.ServeHTTP(recStart, reqStart)
	if recStart.Code != 200 {
		t.Fatalf("qr start code=%d body=%s", recStart.Code, recStart.Body.String())
	}
	var started map[string]any
	_ = json.Unmarshal(recStart.Body.Bytes(), &started)
	tok, _ := started["token"].(string)
	svgDataURL, _ := started["qrDataUrl"].(string)
	if tok == "" || !strings.HasPrefix(svgDataURL, "data:image/svg+xml;base64,") {
		t.Fatalf("unexpected start response: %#v", started)
	}

	// First poll stays waiting.
	reqP1 := httptest.NewRequest(http.MethodGet, "/api/v1/accounts/provider/qr/state?token="+tok, nil)
	recP1 := httptest.NewRecorder()
	mux.ServeHTTP(recP1, reqP1)
	if recP1.Code != 200 || !strings.Contains(recP1.Body.String(), `"wait"`) {
		t.Fatalf("poll1 code=%d body=%s", recP1.Code, recP1.Body.String())
	}

	// Second poll binds account, encrypts secretbox credential, and does not echo plaintext cookies.
	reqP2 := httptest.NewRequest(http.MethodGet, "/api/v1/accounts/provider/qr/state?token="+tok, nil)
	recP2 := httptest.NewRecorder()
	mux.ServeHTTP(recP2, reqP2)
	if recP2.Code != 200 || !strings.Contains(recP2.Body.String(), `"ok"`) || strings.Contains(recP2.Body.String(), "secret-session-token") {
		t.Fatalf("poll2 code=%d body=%s", recP2.Code, recP2.Body.String())
	}

	var storedJSON string
	if err := db.QueryRow(`SELECT value_json FROM app_settings WHERE "key"='wishlist.auth.ext:100001'`).Scan(&storedJSON); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedJSON, "secret-session-token") {
		t.Fatal("cookies stored in plaintext in app_settings")
	}
	var cipher string
	_ = json.Unmarshal([]byte(storedJSON), &cipher)
	plain, err := secretbox.DecryptSecretIn(dataDir, cipher, extCredentialPurpose)
	if err != nil || !strings.Contains(plain, "secret-session-token") {
		t.Fatalf("secretbox roundtrip failed: err=%v", err)
	}

	// Sync uses decrypted cookies.
	res := syncUntilDone(t, s, "ext:100001")
	if res["wishlistCount"] != 1 {
		t.Fatalf("auth sync=%#v", res)
	}

	// Remove account deletes secretbox credential from app_settings.
	if _, err := s.RemoveAccount(ctx, "ext:100001"); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE "key"='wishlist.auth.ext:100001'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("auth setting lingered after delete: cnt=%d err=%v", cnt, err)
	}
}

func TestEncodeQRSVGCoversShortAndMediumURLs(t *testing.T) {
	for _, sample := range []string{
		"https://example.com/q?a=1",
		"https://api.example.invalid/auth/qr?token=e6b0d928-e722-11f1-bf4c-5a6f12a16be2&app=web",
	} {
		svg, err := encodeQRSVG(sample)
		if err != nil {
			t.Fatalf("encodeQRSVG(%q) failed: %v", sample, err)
		}
		dataURL, err := qrDataURL(sample)
		if err != nil || !strings.HasPrefix(dataURL, "data:image/svg+xml;base64,") {
			t.Fatalf("qrDataURL(%q) failed: %v", sample, err)
		}
		if t.Name() != "" && len(svg) == 0 {
			t.Fatal("empty svg")
		}
	}
}

func TestLocalProviderRunnerPythonResolutionAndExitGuard(t *testing.T) {
	root := t.TempDir()
	scriptDir := filepath.Join(root, "plugins", "ext-wishlist")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pyName := "python3"
	venvRel := filepath.Join(".venv", "bin", "python3")
	if runtime.GOOS == "windows" {
		pyName = "python.exe"
		venvRel = filepath.Join(".venv", "Scripts", "python.exe")
	}
	venvPy := filepath.Join(root, venvRel)
	if err := os.MkdirAll(filepath.Dir(venvPy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(venvPy, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newLocalProviderRunner(nil, root, root, nil).(*localProviderRunner)
	if got := runner.resolvePython(scriptDir); got != venvPy {
		t.Fatalf("resolvePython venv = %q, want %q", got, venvPy)
	}
	scriptPy := filepath.Join(scriptDir, pyName)
	if err := os.WriteFile(scriptPy, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := runner.resolvePython(scriptDir); got != scriptPy {
		t.Fatalf("resolvePython sidecar = %q, want %q", got, scriptPy)
	}

	if runtime.GOOS == "windows" {
		malformed := filepath.Join(scriptDir, "malformed.cmd")
		if err := os.WriteFile(malformed, []byte("@echo {broken\r\n@exit /b 1\r\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOLDEXAR_WISHLIST_PROVIDER", malformed)
		if _, err := runner.Run(context.Background(), "sync", map[string]any{}); err == nil {
			t.Fatal("non-zero exit with malformed '{' output must fail")
		}
		structured := filepath.Join(scriptDir, "structured.cmd")
		if err := os.WriteFile(structured, []byte("@echo {\"ok\":false,\"code\":\"invalid_input\",\"error\":\"bad\"}\r\n@exit /b 1\r\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOLDEXAR_WISHLIST_PROVIDER", structured)
		out, err := runner.Run(context.Background(), "resolve", map[string]any{})
		if err != nil || !strings.Contains(string(out), `"invalid_input"`) {
			t.Fatalf("structured failure json rejected: out=%s err=%v", out, err)
		}
	}
}

func TestCommunitySearchCaptchaErrorPassThrough(t *testing.T) {
	pool, db := poolFixture(t)
	runner := &fakeProviderRunner{handler: func(cmd string, p map[string]any) (any, error) {
		return map[string]any{"ok": false, "code": "captcha", "error": "平台暂时限制了昵称搜索，请输入用户 ID 或粘贴主页链接绑定，或稍后再试"}, nil
	}}
	s := NewService(t.Context(), pool, ServiceOptions{ProviderRunner: runner})
	t.Cleanup(func() { s.Close(context.Background()) })
	mux := http.NewServeMux()
	s.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/accounts/provider/search?q=player-test", nil))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"code":"captcha"`) || !strings.Contains(rec.Body.String(), "昵称搜索") {
		t.Fatalf("captcha status %d body %s", rec.Code, rec.Body.String())
	}
	var count int
	if err := db.QueryRow("select count(*) from tracked_accounts").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestCommunitySearchCaptchaPageURL(t *testing.T) {
	const page = "http://localhost:33111/verify"
	for _, tc := range []struct {
		name, page, code, want string
	}{
		{"captcha with page", page, "captcha", `"captchaUrl":"` + page + `"`},
		{"captcha without page", "", "captcha", ""},
		{"other error", page, "user_not_found", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := poolFixture(t)
			runner := &fakeProviderRunner{handler: func(string, map[string]any) (any, error) {
				return map[string]any{"ok": false, "code": tc.code, "error": "x"}, nil
			}}
			s := NewService(t.Context(), pool, ServiceOptions{ProviderRunner: runner, CaptchaURL: tc.page})
			t.Cleanup(func() { s.Close(context.Background()) })
			mux := http.NewServeMux()
			s.Register(mux)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/accounts/provider/search?q=a", nil))
			body := rec.Body.String()
			if rec.Code != 400 || strings.Contains(body, "captchaUrl") != (tc.want != "") || (tc.want != "" && !strings.Contains(body, tc.want)) {
				t.Fatalf("status %d body %s", rec.Code, body)
			}
		})
	}
}

func TestCommunitySearchDoesNotBind(t *testing.T) {
	pool, db := poolFixture(t)
	runner := &fakeProviderRunner{handler: func(cmd string, p map[string]any) (any, error) {
		if cmd != "search" || p["input"] != "sample" || len(p) != 1 {
			t.Fatalf("unexpected search %s: %v", cmd, p)
		}
		return map[string]any{"ok": true, "users": []map[string]any{{"userId": "1234", "nickname": "sample", "level": 20, "summary": "text", "extra": "private"}}}, nil
	}}
	s := NewService(t.Context(), pool, ServiceOptions{ProviderRunner: runner})
	t.Cleanup(func() { s.Close(context.Background()) })
	mux := http.NewServeMux()
	s.Register(mux)
	for _, tc := range []struct {
		q      string
		status int
	}{{"%20sample%20", 200}, {"%20", 400}, {strings.Repeat("s", 101), 400}} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/accounts/provider/search?q="+tc.q, nil))
		if rec.Code != tc.status || tc.status == 200 && (!strings.Contains(rec.Body.String(), `"userId":"1234"`) || strings.Contains(rec.Body.String(), "private")) {
			t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
		}
	}
	var count int
	if err := db.QueryRow("select count(*) from tracked_accounts").Scan(&count); err != nil || count != 0 || len(runner.calls) != 1 {
		t.Fatal(count, err, runner.calls)
	}
}

func TestCommunitySearchCaptchaTicketForwarded(t *testing.T) {
	pool, _ := poolFixture(t)
	runner := &fakeProviderRunner{handler: func(string, map[string]any) (any, error) {
		return map[string]any{"ok": true, "users": []map[string]any{}}, nil
	}}
	s := NewService(t.Context(), pool, ServiceOptions{ProviderRunner: runner})
	t.Cleanup(func() { s.Close(context.Background()) })
	mux := http.NewServeMux()
	s.Register(mux)
	for _, tc := range []struct {
		query     string
		status    int
		hasTicket bool
	}{
		{"q=sample", 200, false},
		{"q=sample&ticket=tok-sample-1&randstr=nonce1", 200, true},
		{"q=sample&ticket=only", 400, false},
		{"q=sample&randstr=nonce1", 400, false},
		{"q=sample&ticket=" + strings.Repeat("t", captchaTicketMaxLen+1) + "&randstr=nonce1", 400, false},
		{"q=sample&ticket=tok1&randstr=" + strings.Repeat("r", captchaRandstrMaxLen+1), 400, false},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/accounts/provider/search?"+tc.query, nil))
		if rec.Code != tc.status {
			t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
		}
		if tc.hasTicket && (runner.lastReq["captchaTicket"] != "tok-sample-1" || runner.lastReq["captchaRandstr"] != "nonce1") {
			t.Fatalf("ticket not forwarded: %v", runner.lastReq)
		}
	}
	if len(runner.calls) != 2 {
		t.Fatalf("invalid tickets must not reach the provider: %v", runner.calls)
	}
}

func TestLocalProviderRunnerConsultsPluginRegistry(t *testing.T) {
	root := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	unregisteredBin := filepath.Join(root, "unregistered", "ext-wishlist"+ext)
	if err := os.MkdirAll(filepath.Dir(unregisteredBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unregisteredBin, []byte("unregistered"), 0o755); err != nil {
		t.Fatal(err)
	}
	pluginBin := filepath.Join(root, "plugins", "ext-wishlist", "ext-wishlist"+ext)
	if err := os.MkdirAll(filepath.Dir(pluginBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pluginBin, []byte("plugin"), 0o755); err != nil {
		t.Fatal(err)
	}

	enabled := true
	resolver := func(cap string) (string, bool) {
		if cap == "wishlist" && enabled {
			return pluginBin, true
		}
		return "", false
	}
	runner := newLocalProviderRunner(nil, root, root, resolver).(*localProviderRunner)
	if got := runner.resolveScript(context.Background()); got != pluginBin {
		t.Fatalf("enabled resolveScript = %q, want %q", got, pluginBin)
	}
	// Disabling in plugin registry must immediately resolve to empty.
	enabled = false
	if got := runner.resolveScript(context.Background()); got != "" {
		t.Fatalf("disabled resolveScript = %q, want empty", got)
	}
	// Without a plugin resolver, unregistered binaries must not be discovered implicitly.
	plainRunner := newLocalProviderRunner(nil, root, root, nil).(*localProviderRunner)
	if got := plainRunner.resolveScript(context.Background()); got != "" {
		t.Fatalf("unregistered resolveScript = %q, want empty", got)
	}
}
