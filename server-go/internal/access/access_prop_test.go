package access

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPropertyPHCParsingRejectsNonPowerOfTwoAndBoundsBeforeKDF(t *testing.T) {
	rng := rand.New(rand.NewPCG(6061, 1))
	validSalt := base64.RawURLEncoding.EncodeToString(make([]byte, phcSaltBytes))
	validHash := base64.RawURLEncoding.EncodeToString(make([]byte, phcHashBytes))

	// Valid powers of 2 within memory limit must parse cleanly.
	for _, n := range []int{4096, 8192, 16384, 32768} {
		phc := fmt.Sprintf("$scrypt$%d,8,1$%s$%s", n, validSalt, validHash)
		pn, pr, pp, salt, hash, err := parsePHC(phc)
		if err != nil || pn != n || pr != 8 || pp != 1 || len(salt) != phcSaltBytes || len(hash) != phcHashBytes {
			t.Fatalf("valid PHC %q failed to parse: %v", phc, err)
		}
	}

	// Arbitrary non-power-of-2 N (including even numbers like 6144, 10000) or out-of-range N/r/p must be rejected immediately.
	for i := 0; i < 400; i++ {
		n := rng.IntN(1<<22) + 1
		if n&(n-1) == 0 && n >= phcNMin && n <= phcNMax {
			n += 2 // even non-power-of-2
		}
		phc := fmt.Sprintf("$scrypt$%d,8,1$%s$%s", n, validSalt, validHash)
		if _, _, _, _, _, err := parsePHC(phc); err == nil {
			t.Fatalf("parsePHC must reject non-power-of-2/out-of-range N=%d", n)
		}

		// Memory bomb combinations: 128 * N * r > 256MiB must be rejected before scrypt.
		badN := 1 << 20
		badR := 3 + rng.IntN(60) // 128 * 2^20 * 3 = 384 MiB > 256 MiB
		bomb := fmt.Sprintf("$scrypt$%d,%d,1$%s$%s", badN, badR, validSalt, validHash)
		if _, _, _, _, _, err := parsePHC(bomb); err == nil {
			t.Fatalf("parsePHC must reject OOM KDF params N=%d r=%d", badN, badR)
		}
	}

	// Wrong salt or hash length rejected.
	shortSalt := base64.RawURLEncoding.EncodeToString(make([]byte, phcSaltBytes-1))
	shortHash := base64.RawURLEncoding.EncodeToString(make([]byte, phcHashBytes-1))
	if _, _, _, _, _, err := parsePHC(fmt.Sprintf("$scrypt$4096,8,1$%s$%s", shortSalt, validHash)); err == nil {
		t.Fatal("parsePHC must reject short salt")
	}
	if _, _, _, _, _, err := parsePHC(fmt.Sprintf("$scrypt$4096,8,1$%s$%s", validSalt, shortHash)); err == nil {
		t.Fatal("parsePHC must reject short hash")
	}

	// Real HashPassword/VerifyPassword round-trip with varied passwords (including non-ASCII).
	for _, pw := range []string{"password123", "密码口令🔒!", "a-very-long-passphrase-with-symbols-@#$%"} {
		phc := HashPassword(pw)
		if !VerifyPassword(pw, phc) {
			t.Fatalf("VerifyPassword failed for own hash of %q", pw)
		}
		if VerifyPassword(pw+"x", phc) {
			t.Fatalf("VerifyPassword accepted wrong password for %q", pw)
		}
	}
}

func TestPropertyPeerLoopbackAndHostSpoofingDefense(t *testing.T) {
	rng := rand.New(rand.NewPCG(6061, 2))
	// Empty, invalid, and RFC 5737 TEST-NET-1 (192.0.2.x) must NEVER be treated as loopback.
	if PeerIsLoopback("") {
		t.Fatal("empty remoteAddr must not be loopback")
	}
	for i := 0; i < 200; i++ {
		oct := rng.IntN(254) + 1
		port := rng.IntN(60000) + 1024
		testNet := fmt.Sprintf("192.0.2.%d:%d", oct, port)
		if PeerIsLoopback(testNet) {
			t.Fatalf("RFC 5737 %q must never be loopback", testNet)
		}
		lanIP := fmt.Sprintf("192.168.%d.%d:%d", rng.IntN(255), rng.IntN(254)+1, port)
		if PeerIsLoopback(lanIP) {
			t.Fatalf("LAN IP %q must not be loopback", lanIP)
		}
		// Loopback variants (IPv4 127.0.0.0/8, ::1, IPv4-mapped ::ffff:127.x.x.x) must be true & normalize to "loopback" PeerKey.
		v4Loop := fmt.Sprintf("127.%d.%d.%d:%d", rng.IntN(255), rng.IntN(255), rng.IntN(254)+1, port)
		mapped := fmt.Sprintf("[::ffff:127.0.0.%d]:%d", rng.IntN(254)+1, port)
		for _, addr := range []string{v4Loop, mapped, fmt.Sprintf("[::1]:%d", port)} {
			if !PeerIsLoopback(addr) {
				t.Fatalf("loopback %q returned false", addr)
			}
			if PeerKey(addr) != "loopback" {
				t.Fatalf("PeerKey(%q) = %q, want loopback", addr, PeerKey(addr))
			}
		}
	}

	// Host spoofing: non-numeric port suffixes like "127.0.0.1:evil" or "[::1]:evil" must NOT strip port and pass LoopbackHost.
	badHosts := []string{"127.0.0.1:evil", "localhost:abc", "[::1]:evil", "127.0.0.1@evil.com", "evil.127.0.0.1"}
	for _, h := range badHosts {
		if LoopbackHost(h) {
			t.Fatalf("LoopbackHost must reject spoofed host %q", h)
		}
	}
	for _, good := range []string{"127.0.0.1", "127.0.0.1:28767", "LOCALHOST:8080", "[::1]:443", "::1"} {
		if !LoopbackHost(good) {
			t.Fatalf("LoopbackHost must accept %q", good)
		}
	}
}

func TestPropertyUnlockRateLimitIsolationBackoffAndCap(t *testing.T) {
	ResetUnlockState()
	defer ResetUnlockState()

	rng := rand.New(rand.NewPCG(6061, 3))
	// Per-peer isolation: locking peer A never locks peer B.
	for i := 0; i < unlockMaxFails; i++ {
		RecordUnlockFailure("10.0.0.1")
	}
	if UnlockLockedSeconds("10.0.0.1") <= 0 {
		t.Fatal("expected peer 10.0.0.1 to be locked after 5 failures")
	}
	if UnlockLockedSeconds("10.0.0.2") != 0 {
		t.Fatal("locking peer 10.0.0.1 must not affect peer 10.0.0.2")
	}

	// Exponential backoff capped at unlockLockMax (600s).
	ResetUnlockState()
	prevSec := 0.0
	for cycle := 0; cycle < 8; cycle++ {
		for f := 0; f < unlockMaxFails; f++ {
			RecordUnlockFailure("10.0.0.9")
		}
		sec := UnlockLockedSeconds("10.0.0.9")
		if sec <= 0 || sec > unlockLockMax.Seconds()+1 {
			t.Fatalf("cycle %d lock seconds out of (0, %v]: %v", cycle, unlockLockMax.Seconds(), sec)
		}
		if cycle > 0 && sec+0.5 < prevSec && prevSec < unlockLockMax.Seconds()-1 {
			t.Fatalf("cycle %d lock duration shrank: %v -> %v", cycle, prevSec, sec)
		}
		prevSec = sec
	}
	RecordUnlockSuccess("10.0.0.9")
	if UnlockLockedSeconds("10.0.0.9") != 0 {
		t.Fatal("RecordUnlockSuccess must clear lock state")
	}

	// Bucket map must stay bounded <= peerCap (512) even under flood of distinct peer IPs.
	ResetUnlockState()
	for i := 0; i < peerCap+200; i++ {
		ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, (i&0xff)+1)
		if rng.IntN(2) == 0 {
			RecordUnlockFailure(ip)
		} else {
			RecordUnlockFailureFor(ip)
		}
	}
	peersMu.Lock()
	nPeers := len(peers)
	peersMu.Unlock()
	if nPeers > peerCap {
		t.Fatalf("peers bucket exceeded peerCap=%d: got %d", peerCap, nPeers)
	}
}

func TestPropertySessionPeerBindingExpirationAndOrigin(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	gate := New()
	gate.now = func() time.Time { return now }

	rng := rand.New(rand.NewPCG(6061, 4))
	for i := 0; i < 100; i++ {
		peerA := fmt.Sprintf("192.168.1.%d:%d", rng.IntN(200)+1, rng.IntN(30000)+1024)
		peerB := fmt.Sprintf("192.168.2.%d:%d", rng.IntN(200)+1, rng.IntN(30000)+1024)

		rec := httptest.NewRecorder()
		reqA := httptest.NewRequest(http.MethodPost, "/api/v1/session/unlock", nil)
		reqA.RemoteAddr = peerA
		gate.Issue(rec, reqA)
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != SessionCookie || !cookies[0].HttpOnly {
			t.Fatalf("expected HttpOnly session cookie, got %+v", cookies)
		}

		// Same peer authorized, foreign peer rejected and triggers foreign callback.
		authReqA := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		authReqA.RemoteAddr = peerA
		authReqA.AddCookie(cookies[0])
		if !gate.Authorized(authReqA) {
			t.Fatal("session should be authorized from issuing peer")
		}

		authReqB := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		authReqB.RemoteAddr = peerB
		authReqB.AddCookie(cookies[0])
		matched, foreign := gate.checkSession(authReqB, true)
		if matched || !foreign {
			t.Fatalf("session from peerB (%s) vs peerA (%s): matched=%v foreign=%v, want false/true", peerB, peerA, matched, foreign)
		}
	}

	// Expiration after 12h prunes session.
	now = now.Add(sessionTTL + time.Second)
	gate.mu.Lock()
	gate.pruneLocked()
	remaining := len(gate.sessions)
	gate.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected all expired sessions pruned, remaining=%d", remaining)
	}

	// OriginAllowed rejects null, scheme mismatch, port mismatch, host mismatch.
	SetExtraHosts([]string{"192.168.1.50"})
	defer SetExtraHosts(nil)
	cases := []struct {
		host, origin string
		want         bool
	}{
		{"127.0.0.1:28767", "", true},
		{"127.0.0.1:28767", "null", false},
		{"127.0.0.1:28767", "http://127.0.0.1:28767", true},
		{"127.0.0.1:28767", "http://127.0.0.1:28768", false},
		{"127.0.0.1:28767", "https://127.0.0.1:28767", false},
		{"127.0.0.1:28767", "http://evil.example.com:28767", false},
		{"192.168.1.50:80", "http://192.168.1.50", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if got := OriginAllowed(req); got != tc.want {
			t.Fatalf("OriginAllowed(host=%q, origin=%q) = %v, want %v", tc.host, tc.origin, got, tc.want)
		}
	}
	_ = strings.TrimSpace("")
}
