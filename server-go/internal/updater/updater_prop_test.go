package updater

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"unicode/utf8"
)

func TestPropertyVersionGTOrderingAndPrefixGuard(t *testing.T) {
	rng := rand.New(rand.NewPCG(18181, 1))
	genVer := func() string {
		maj := rng.IntN(3)
		min := rng.IntN(20)
		pat := rng.IntN(30)
		if rng.IntN(3) == 0 {
			return fmt.Sprintf("%d.%d.%d-beta.%d", maj, min, pat, rng.IntN(5)+1)
		}
		return fmt.Sprintf("%d.%d.%d", maj, min, pat)
	}

	for i := 0; i < 400; i++ {
		a, b, c := genVer(), genVer(), genVer()
		// Irreflexivity: same version must NEVER allow upgrade (anti-downgrade/same-version guard).
		if versionGT(a, a) {
			t.Fatalf("versionGT(%q, %q) must be false", a, a)
		}
		// Asymmetry
		if versionGT(a, b) && versionGT(b, a) {
			t.Fatalf("versionGT asymmetry failed: %q vs %q", a, b)
		}
		// Transitivity
		if versionGT(a, b) && versionGT(b, c) && !versionGT(a, c) {
			t.Fatalf("versionGT transitivity failed: %q > %q > %q", a, b, c)
		}
	}

	// Double-v or non-digit prefixed tags must NEVER pass versionGT (vv0.4.0 bug).
	for _, bad := range []string{"", "vv0.4.0", "v0.4.0", "beta1", "-1.0.0", "abc"} {
		if versionGT(bad, "0.1.0") {
			t.Fatalf("versionGT must reject non-digit-prefixed tag %q", bad)
		}
	}
	// Stable release beats pre-release of the same triple.
	if !versionGT("0.4.0", "0.4.0-beta.1") || versionGT("0.4.0-beta.1", "0.4.0") {
		t.Fatal("stable release must strictly outrank prerelease of same version")
	}
}

func TestPropertyUpdateURLFromEnvLoopbackOnlyAndClipUTF8(t *testing.T) {
	for _, allowed := range []string{"http://127.0.0.1:8080", "http://localhost:9000/", "http://[::1]:8081"} {
		t.Setenv("HOLDEXAR_UPDATE_URL", allowed)
		if got := UpdateURLFromEnv(); got == "" {
			t.Fatalf("expected loopback update URL %q accepted", allowed)
		}
	}
	for _, remote := range []string{
		"http://192.168.1.10:8080",
		"https://evil.example.com",
		"http://192.0.2.1:8080",
		"http://127.0.0.1.evil.example.com",
		"://bad",
	} {
		t.Setenv("HOLDEXAR_UPDATE_URL", remote)
		if got := UpdateURLFromEnv(); got != "" {
			t.Fatalf("UpdateURLFromEnv must reject non-loopback/malformed %q, got %q", remote, got)
		}
	}

	rng := rand.New(rand.NewPCG(18181, 2))
	text := "版本更新说明：修复若干问题与稳定性提升 🎉✨"
	for i := 0; i < 100; i++ {
		limit := rng.IntN(30)
		out := clip(text, limit)
		if !utf8.ValidString(out) || utf8.RuneCountInString(out) > limit {
			t.Fatalf("clip invalid UTF-8 or exceeded limit=%d: %q", limit, out)
		}
	}
}
