package access

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 会话绑定签发对端：同 IP（含 IPv4-mapped 归一）放行，异源重放一律拒绝且不吊销原会话。
func TestSessionBoundToIssuingPeer(t *testing.T) {
	g := New()
	w := httptest.NewRecorder()
	issue := httptest.NewRequest(http.MethodPost, "/api/v1/session/unlock", nil)
	issue.RemoteAddr = "203.0.113.7:4444"
	g.Issue(w, issue)

	tok := ""
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookie {
			tok = c.Value
		}
	}
	if tok == "" {
		t.Fatal("未签发会话 Cookie")
	}

	authed := func(remote string, useHeader bool) bool {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)
		r.RemoteAddr = remote
		if useHeader {
			r.Header.Set(SessionHeader, tok)
		} else {
			r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		}
		return g.Authorized(r)
	}
	if !authed("203.0.113.7:9999", false) {
		t.Fatal("同 IP 换端口应放行")
	}
	if !authed("[::ffff:203.0.113.7]:7000", false) {
		t.Fatal("IPv4-mapped 同源应归一放行")
	}
	if !authed("203.0.113.7:9999", true) {
		t.Fatal("会话头承载同源应放行")
	}
	if authed("198.51.100.9:5555", false) {
		t.Fatal("异源 Cookie 重放必须被拒绝")
	}
	if authed("198.51.100.9:5555", true) {
		t.Fatal("异源会话头重放必须被拒绝")
	}
	if !authed("203.0.113.7:1", false) {
		t.Fatal("异源拒绝不得吊销原会话（防重放式拒绝服务）")
	}
}

func TestForeignSessionSignalRequiresLiveCredentialAndDeniedAPIRequest(t *testing.T) {
	g := New()
	notices := 0
	g.OnForeignSession = func() { notices++ }
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/session/unlock", nil)
	r.RemoteAddr = "127.0.0.2:1234"
	g.Issue(w, r)
	cookie := w.Result().Cookies()[0]
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func(peer, credential string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/private", nil)
		r.RemoteAddr = peer
		r.Header.Set(SessionHeader, credential)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("status = %d, want %d", w.Code, want)
		}
	}
	request("127.0.0.1:2345", "made-up-credential", http.StatusUnauthorized)
	request("127.0.0.2:2345", cookie.Value, http.StatusNoContent)
	request("127.0.0.1:2345", cookie.Value, http.StatusUnauthorized)
	g.InvalidateSessions()
	request("127.0.0.1:2345", cookie.Value, http.StatusUnauthorized)
	if notices != 1 {
		t.Fatalf("foreign-session signals = %d, want 1", notices)
	}
}
