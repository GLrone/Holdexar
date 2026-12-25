package access

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/crypto/scrypt"
)

func makeTestPHC(t *testing.T, n, r, p int, password string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	dk, err := scrypt.Key([]byte(password), salt, n, r, p, phcHashBytes)
	if err != nil {
		t.Fatalf("scrypt.Key(%d,%d,%d): %v", n, r, p, err)
	}
	return fmt.Sprintf("$%s$%d,%d,%d$%s$%s",
		phcAlgo, n, r, p,
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(dk))
}

func TestHashAndVerifyPassword(t *testing.T) {
	phc := HashPassword("correct-horse-battery")
	if !strings.HasPrefix(phc, "$scrypt$") {
		t.Fatalf("unexpected PHC prefix: %q", phc)
	}
	if !VerifyPassword("correct-horse-battery", phc) {
		t.Fatal("VerifyPassword rejected matching password")
	}
	if VerifyPassword("wrong-password", phc) {
		t.Fatal("VerifyPassword accepted wrong password")
	}
}

func TestParsePHCValidN16384AndBounds(t *testing.T) {
	phc16384 := makeTestPHC(t, 16384, 8, 1, "secret-16384")
	n, r, p, salt, expected, err := parsePHC(phc16384)
	if err != nil {
		t.Fatalf("parsePHC(n=16384) failed: %v", err)
	}
	if n != 16384 || r != 8 || p != 1 || len(salt) != phcSaltBytes || len(expected) != phcHashBytes {
		t.Fatalf("unexpected parsed params: n=%d r=%d p=%d salt=%d hash=%d", n, r, p, len(salt), len(expected))
	}
	if !VerifyPassword("secret-16384", phc16384) {
		t.Fatal("VerifyPassword failed for valid n=16384 PHC")
	}
	if VerifyPassword("not-secret", phc16384) {
		t.Fatal("VerifyPassword accepted wrong password for n=16384")
	}

	phc4096 := makeTestPHC(t, 4096, 8, 1, "secret-4096")
	if !VerifyPassword("secret-4096", phc4096) {
		t.Fatal("VerifyPassword failed for minimum power-of-2 n=4096")
	}
}

func TestParsePHCRejectsNonPowerOfTwoAndMalformedParams(t *testing.T) {
	validSalt := base64.RawURLEncoding.EncodeToString(make([]byte, phcSaltBytes))
	validHash := base64.RawURLEncoding.EncodeToString(make([]byte, phcHashBytes))

	cases := []struct {
		name string
		phc  string
	}{
		{"even non-power-of-two n=6", fmt.Sprintf("$scrypt$6,8,1$%s$%s", validSalt, validHash)},
		{"even non-power-of-two n=6144", fmt.Sprintf("$scrypt$6144,8,1$%s$%s", validSalt, validHash)},
		{"even non-power-of-two n=10000", fmt.Sprintf("$scrypt$10000,8,1$%s$%s", validSalt, validHash)},
		{"even non-power-of-two n=16386", fmt.Sprintf("$scrypt$16386,8,1$%s$%s", validSalt, validHash)},
		{"odd n=16385", fmt.Sprintf("$scrypt$16385,8,1$%s$%s", validSalt, validHash)},
		{"zero n", fmt.Sprintf("$scrypt$0,8,1$%s$%s", validSalt, validHash)},
		{"negative n", fmt.Sprintf("$scrypt$-4096,8,1$%s$%s", validSalt, validHash)},
		{"below min n=2048", fmt.Sprintf("$scrypt$2048,8,1$%s$%s", validSalt, validHash)},
		{"above max n", fmt.Sprintf("$scrypt$%d,1,1$%s$%s", phcNMax<<1, validSalt, validHash)},
		{"r zero", fmt.Sprintf("$scrypt$16384,0,1$%s$%s", validSalt, validHash)},
		{"r above max", fmt.Sprintf("$scrypt$16384,65,1$%s$%s", validSalt, validHash)},
		{"p zero", fmt.Sprintf("$scrypt$16384,8,0$%s$%s", validSalt, validHash)},
		{"p above max", fmt.Sprintf("$scrypt$16384,8,9$%s$%s", validSalt, validHash)},
		{"exceeds memory limit", fmt.Sprintf("$scrypt$%d,1,1$%s$%s", phcNMax, validSalt, validHash)},
		{"wrong algo", fmt.Sprintf("$argon2id$16384,8,1$%s$%s", validSalt, validHash)},
		{"missing leading dollar", fmt.Sprintf("scrypt$16384,8,1$%s$%s", validSalt, validHash)},
		{"wrong segment count", fmt.Sprintf("$scrypt$16384,8$%s$%s", validSalt, validHash)},
		{"non-integer n", fmt.Sprintf("$scrypt$abc,8,1$%s$%s", validSalt, validHash)},
		{"bad base64 salt", fmt.Sprintf("$scrypt$16384,8,1$***$%s", validHash)},
		{"short salt", fmt.Sprintf("$scrypt$16384,8,1$%s$%s", base64.RawURLEncoding.EncodeToString([]byte("short")), validHash)},
		{"bad base64 hash", fmt.Sprintf("$scrypt$16384,8,1$%s$***", validSalt)},
		{"short hash", fmt.Sprintf("$scrypt$16384,8,1$%s$%s", validSalt, base64.RawURLEncoding.EncodeToString(make([]byte, 16)))},
		{"empty string", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, _, _, err := parsePHC(tc.phc); err == nil {
				t.Fatalf("parsePHC accepted invalid input %q", tc.phc)
			}
			if VerifyPassword("anything", tc.phc) {
				t.Fatalf("VerifyPassword accepted invalid PHC %q", tc.phc)
			}
		})
	}
}
