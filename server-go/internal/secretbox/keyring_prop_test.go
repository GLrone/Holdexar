package secretbox

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"testing"
)

func TestPropertyValidatePassphraseRecordRejectsInvalidAndNoFallback(t *testing.T) {
	rng := rand.New(rand.NewPCG(7071, 1))
	validSalt := b64Encode(make([]byte, saltBytes))
	validNonce := b64Encode(make([]byte, nonceBytes))
	validCT := b64Encode(make([]byte, nonceBytes+gcmTagBytes+16))

	makeRec := func(n, r, p, dk int) map[string]any {
		return map[string]any{
			"v":    json.Number("1"),
			"mode": ModePassphrase,
			"kdf": map[string]any{
				"name":  "scrypt",
				"n":     json.Number(intStr(n)),
				"r":     json.Number(intStr(r)),
				"p":     json.Number(intStr(p)),
				"dklen": json.Number(intStr(dk)),
			},
			"salt":  validSalt,
			"nonce": validNonce,
			"ct":    validCT,
		}
	}

	// Valid powers of 2 within memory cap succeed.
	for _, n := range []int{kdfNMin, 1 << 14, 1 << 15} {
		parsed, err := validatePassphraseRecord(makeRec(n, 8, 1, keyBytes))
		if err != nil || parsed.n != n || parsed.r != 8 || parsed.p != 1 || parsed.dk != keyBytes {
			t.Fatalf("expected valid passphrase record for N=%d, got err=%v", n, err)
		}
	}

	// Non-power-of-2 N (even numbers included) and OOM combinations must fail before any KDF execution.
	for i := 0; i < 300; i++ {
		n := rng.IntN(kdfNMax) + 1
		if n&(n-1) == 0 && n >= kdfNMin && n <= kdfNMax {
			n += 2
		}
		if _, err := validatePassphraseRecord(makeRec(n, 8, 1, keyBytes)); err == nil {
			t.Fatalf("validatePassphraseRecord must reject N=%d", n)
		}

		// Memory bomb: 128 * N * r > 256MiB.
		badR := 3 + rng.IntN(60)
		if _, err := validatePassphraseRecord(makeRec(1<<20, badR, 1, keyBytes)); err == nil {
			t.Fatalf("validatePassphraseRecord must reject OOM N=1<<20 r=%d", badR)
		}
	}

	// Missing/nil required KDF fields must fail rather than falling back to defaults.
	for _, field := range []string{"n", "r", "p", "dklen", "name"} {
		rec := makeRec(kdfNMin, 8, 1, keyBytes)
		kdf := rec["kdf"].(map[string]any)
		if rng.IntN(2) == 0 {
			delete(kdf, field)
		} else {
			kdf[field] = nil
		}
		if _, err := validatePassphraseRecord(rec); err == nil {
			t.Fatalf("missing/nil kdf.%s must be rejected without default fallback", field)
		}
	}

	// Empty passphrase must be rejected by WrapPassphrase.
	if _, err := WrapPassphrase(make([]byte, keyBytes), ""); err == nil {
		t.Fatal("WrapPassphrase must reject empty passphrase")
	}
}

func TestPropertyResolveDMKCloningAndModeOfRejectsExplicitLegacy(t *testing.T) {
	dir := t.TempDir()
	ResetState()
	defer ResetState()

	// ResolveDMK returns defensive clones: mutating caller slice must NEVER corrupt cache.
	dmk1, err := ResolveDMK(dir)
	if err != nil || len(dmk1) != keyBytes {
		t.Fatalf("ResolveDMK failed: %v", err)
	}
	snapshot := bytes.Clone(dmk1)
	for i := range dmk1 {
		dmk1[i] ^= 0xff
	}
	dmk2, err := ResolveDMK(dir)
	if err != nil {
		t.Fatalf("ResolveDMK cached call failed: %v", err)
	}
	if !bytes.Equal(dmk2, snapshot) {
		t.Fatalf("mutating caller DMK slice corrupted cached key")
	}

	// EncryptSecretIn / DecryptSecretIn round-trip with arbitrary plaintexts and purposes.
	rng := rand.New(rand.NewPCG(7071, 2))
	purposes := []string{"steam_cookie", "proxy_cred", "smtp_password", "pilot_key"}
	for i := 0; i < 100; i++ {
		purpose := purposes[rng.IntN(len(purposes))]
		raw := make([]byte, rng.IntN(64)+1)
		for j := range raw {
			raw[j] = byte('a' + rng.IntN(26))
		}
		plain := string(raw)
		ct, err := EncryptSecretIn(dir, plain, purpose)
		if err != nil || !IsEncrypted(ct) {
			t.Fatalf("EncryptSecretIn failed: %v (%q)", err, ct)
		}
		got, err := DecryptSecretIn(dir, ct, purpose)
		if err != nil || got != plain {
			t.Fatalf("DecryptSecretIn mismatch: got %q want %q err=%v", got, plain, err)
		}
		wrongPurpose := purposes[(rng.IntN(len(purposes)-1)+1)%len(purposes)]
		if wrongPurpose != purpose {
			if _, err := DecryptSecretIn(dir, ct, wrongPurpose); err == nil {
				t.Fatalf("purpose separation failed: %q decrypted under %q", purpose, wrongPurpose)
			}
		}
	}

	// Explicit mode="legacy" inside secret.master must be rejected by ModeOf.
	if err := WriteRecord(dir, map[string]any{"v": 1, "mode": ModeLegacy}); err != nil {
		t.Fatalf("WriteRecord failed: %v", err)
	}
	if _, err := ModeOf(dir); err == nil {
		t.Fatal("ModeOf must reject explicit mode=legacy inside secret.master")
	}
}

func intStr(n int) string {
	return json.Number(string(appendInt(nil, n))).String()
}

func appendInt(b []byte, n int) []byte {
	if n == 0 {
		return append(b, '0')
	}
	if n < 0 {
		b = append(b, '-')
		n = -n
	}
	var tmp [20]byte
	i := len(tmp)
	for n > 0 {
		i--
		tmp[i] = byte('0' + n%10)
		n /= 10
	}
	return append(b, tmp[i:]...)
}
