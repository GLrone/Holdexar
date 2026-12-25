package logredact

import (
	"fmt"
	mathrand "math/rand"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
	"testing/quick"
)

func TestPropertyRedactURLNeverLeaksCredentialsOrPath(t *testing.T) {
	rng := rand.New(rand.NewPCG(5051, 1))
	schemes := []string{"http", "https", "socks5"}
	hosts := []string{"proxy.example.com:8080", "127.0.0.1:7890", "sub.example.org"}
	alpha := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	randSecret := func(minLen, maxLen int) string {
		n := minLen + rng.IntN(maxLen-minLen+1)
		b := make([]byte, n)
		for i := range b {
			b[i] = alpha[rng.IntN(len(alpha))]
		}
		return string(b)
	}

	for i := 0; i < 300; i++ {
		scheme := schemes[rng.IntN(len(schemes))]
		host := hosts[rng.IntN(len(hosts))]
		user := "usr_" + randSecret(6, 12)
		pass := "pwd_" + randSecret(8, 14)
		pathSeg := "sub_" + randSecret(10, 18)
		queryVal := "q_" + randSecret(10, 16)

		// User+pass URL
		rawWithPass := fmt.Sprintf("%s://%s:%s@%s/%s?token=%s", scheme, user, pass, host, pathSeg, queryVal)
		redacted := RedactURL(rawWithPass)
		if strings.Contains(redacted, user) || strings.Contains(redacted, pass) ||
			strings.Contains(redacted, pathSeg) || strings.Contains(redacted, queryVal) {
			t.Fatalf("RedactURL leaked secret: %q -> %q", rawWithPass, redacted)
		}
		if redacted != scheme+"://***:***@"+host+"/***" {
			t.Fatalf("unexpected RedactURL format: %q", redacted)
		}
		// User-only URL
		rawUserOnly := fmt.Sprintf("%s://%s@%s/%s", scheme, user, host, pathSeg)
		redUser := RedactURL(rawUserOnly)
		if strings.Contains(redUser, user) || strings.Contains(redUser, pathSeg) {
			t.Fatalf("RedactURL leaked user-only secret: %q -> %q", rawUserOnly, redUser)
		}
		if redUser != scheme+"://***@"+host+"/***" {
			t.Fatalf("unexpected user-only RedactURL format: %q", redUser)
		}
	}

	// Malformed or hostless URLs must return "***" (or "" for "").
	if RedactURL("") != "" {
		t.Fatal("RedactURL empty must return empty")
	}
	for _, bad := range []string{"not-a-url", "://bad", "/relative/path?secret=123", "http:///nohost/token"} {
		if got := RedactURL(bad); got != "***" {
			t.Fatalf("RedactURL(%q) = %q, want ***", bad, got)
		}
	}
}

func TestPropertyRedactIdempotencyAndMultiChannelCoverage(t *testing.T) {
	rng := rand.New(rand.NewPCG(5051, 2))
	alpha := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	randToken := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alpha[rng.IntN(len(alpha))]
		}
		// Ensure mixed alpha+digit for segmentIsToken.
		b[0] = 'a'
		b[1] = '9'
		return string(b)
	}

	proxySchemes := []string{"vless", "vmess", "trojan", "ss", "ssr", "hysteria2", "tuic", "wireguard"}
	queryKeys := []string{"api_key", "token", "secret", "password", "steamloginsecure", "authorization"}
	jsonKeys := []string{"api_key", "access_token", "password", "cookie", "credential"}
	envKeys := []string{"API_KEY", "AUTH_TOKEN", "STEAM_SECRET", "USER_PASSWORD"}

	for i := 0; i < 300; i++ {
		sec1 := randToken(16)
		sec2 := randToken(18)
		sec3 := randToken(20)
		sec4 := randToken(16)
		pScheme := proxySchemes[rng.IntN(len(proxySchemes))]
		qKey := queryKeys[rng.IntN(len(queryKeys))]
		jKey := jsonKeys[rng.IntN(len(jsonKeys))]
		eKey := envKeys[rng.IntN(len(envKeys))]

		line := fmt.Sprintf(
			`proxy=%s://%s@node.example.com:443 url=https://sub.example.com/%s/feed?%s=%s `+
				`hdr="Bearer %s" json={"%s":"%s","key":"games"} %s=%s`,
			pScheme, sec1, sec2, qKey, sec3, sec4, jKey, sec1, eKey, sec3,
		)
		out1 := Redact(line)
		out2 := Redact(out1)
		if out1 != out2 {
			t.Fatalf("Redact not idempotent:\n1: %s\n2: %s", out1, out2)
		}
		for _, secret := range []string{sec1, sec2, sec3, sec4} {
			if strings.Contains(out1, secret) {
				t.Fatalf("secret %q leaked in Redact(%q) -> %q", secret, line, out1)
			}
		}
		if !strings.Contains(out1, `"key":"games"`) {
			t.Fatalf("benign JSON field {\"key\":\"games\"} was corrupted: %q", out1)
		}
	}

	// Quick check: Redact never panics and is always idempotent on arbitrary strings.
	cfg := &quick.Config{MaxCount: 250, Rand: mathrand.New(mathrand.NewSource(5051))}
	if err := quick.Check(func(s string) bool {
		// Avoid strings with URL-unsafe control chars breaking nothing; verify idempotency.
		r1 := Redact(s)
		r2 := Redact(r1)
		return r1 == r2
	}, cfg); err != nil {
		t.Fatalf("Redact quick idempotency failed: %v", err)
	}
	_ = url.URL{}
}
