package access

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBoundedProof_PHCMemoryCapAndPowerOfTwo(t *testing.T) {
	salt := base64.RawURLEncoding.EncodeToString(make([]byte, phcSaltBytes))
	hash := base64.RawURLEncoding.EncodeToString(make([]byte, phcHashBytes))

	nVals := []int{0, 1, 2048, 4096, 4097, 32768, 1 << 20, 1 << 22, 1 << 23}
	rVals := []int{0, 1, 8, 64, 65}
	pVals := []int{0, 1, 8, 9}
	for _, n := range nVals {
		for _, r := range rVals {
			for _, p := range pVals {
				phc := fmt.Sprintf("$scrypt$%d,%d,%d$%s$%s", n, r, p, salt, hash)
				pn, pr, pp, _, _, err := parsePHC(phc)
				valid := n > 0 && n&(n-1) == 0 && n >= phcNMin && n <= phcNMax &&
					r >= 1 && r <= phcRMax && p >= 1 && p <= phcPMax &&
					r*p < 1<<30 && 128*n*r <= phcMemLimit
				if valid && err != nil {
					t.Fatalf("valid PHC (%d,%d,%d) rejected: %v", n, r, p, err)
				}
				if !valid && err == nil {
					t.Fatalf("invalid PHC (%d,%d,%d) accepted: pn=%d pr=%d pp=%d", n, r, p, pn, pr, pp)
				}
			}
		}
	}
	// Salt length != 16 and hash length < 32 must be rejected.
	shortSalt := base64.RawURLEncoding.EncodeToString(make([]byte, phcSaltBytes-1))
	if _, _, _, _, _, err := parsePHC(fmt.Sprintf("$scrypt$4096,8,1$%s$%s", shortSalt, hash)); err == nil {
		t.Fatal("short salt accepted")
	}
	shortHash := base64.RawURLEncoding.EncodeToString(make([]byte, phcHashBytes-1))
	if _, _, _, _, _, err := parsePHC(fmt.Sprintf("$scrypt$4096,8,1$%s$%s", salt, shortHash)); err == nil {
		t.Fatal("short hash accepted")
	}
}

func TestBoundedProof_SessionPeerBindingAndOriginChecks(t *testing.T) {
	g := New()
	reqIssue := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/session/unlock", nil)
	reqIssue.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	g.Issue(rec, reqIssue)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	tok := cookies[0].Value

	cases := []struct {
		remote      string
		wantMatch   bool
		wantForeign bool
	}{
		{"127.0.0.1:54321", true, false},
		{"[::ffff:127.0.0.1]:54321", true, false},
		{"192.168.1.50:54321", false, true},
		{"[::1]:54321", false, true},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/games", nil)
		r.RemoteAddr = tc.remote
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		matched, foreign := g.checkSession(r, true)
		if matched != tc.wantMatch || foreign != tc.wantForeign {
			t.Fatalf("remote=%s: got (matched=%v, foreign=%v), want (%v, %v)",
				tc.remote, matched, foreign, tc.wantMatch, tc.wantForeign)
		}
	}

	// OriginAllowed exhaustive boundary checks.
	originCases := []struct {
		host   string
		origin string
		want   bool
	}{
		{"127.0.0.1:8080", "", true},
		{"127.0.0.1:8080", "null", false},
		{"127.0.0.1:8080", "http://127.0.0.1:8080", true},
		{"127.0.0.1:8080", "https://127.0.0.1:8080", false},
		{"127.0.0.1:8080", "http://localhost:8080", false},
		{"127.0.0.1:8080", "http://127.0.0.1:9999", false},
		{"127.0.0.1:8080", "http://evil.com:8080", false},
		{"127.0.0.1:evil", "http://127.0.0.1:evil", false},
	}
	for _, oc := range originCases {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/x", nil)
		r.Host = oc.host
		if oc.origin != "" {
			r.Header.Set("Origin", oc.origin)
		}
		if got := OriginAllowed(r); got != oc.want {
			t.Fatalf("OriginAllowed(host=%q, origin=%q) = %v, want %v", oc.host, oc.origin, got, oc.want)
		}
	}
	_ = rand.Reader
}
