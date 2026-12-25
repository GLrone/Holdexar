package secretbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvariant_ReadRecordNonNotExistErrorFailsClosed(t *testing.T) {
	ResetState()
	defer ResetState()

	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, masterFile), 0o700); err != nil {
		t.Fatal(err)
	}

	if mode, err := ModeOf(dataDir); err == nil {
		t.Fatalf("ModeOf succeeded (%q) on unreadable secret.master, expected fail-closed error", mode)
	}
	if locked, err := IsLocked(dataDir); err == nil {
		t.Fatalf("IsLocked succeeded (%v) on unreadable secret.master, expected fail-closed error", locked)
	}
	if dmk, err := ResolveDMK(dataDir); err == nil || len(dmk) > 0 {
		t.Fatalf("ResolveDMK succeeded (len=%d) on unreadable secret.master, expected fail-closed error", len(dmk))
	}
}

func TestBoundedProof_PassphraseKDFValidation(t *testing.T) {
	salt := b64Encode(make([]byte, saltBytes))
	nonce := b64Encode(make([]byte, nonceBytes))
	ct := b64Encode(make([]byte, nonceBytes+gcmTagBytes+1))

	nVals := []int{0, 2048, 4096, 4097, 32768, 1 << 22, 1 << 23}
	rVals := []int{0, 1, 8, 64, 65}
	pVals := []int{0, 1, 8, 9}
	for _, n := range nVals {
		for _, r := range rVals {
			for _, p := range pVals {
				rec := map[string]any{
					"v":    fileVersion,
					"mode": ModePassphrase,
					"kdf": map[string]any{
						"name": "scrypt", "n": n, "r": r, "p": p, "dklen": keyBytes,
					},
					"salt":  salt,
					"nonce": nonce,
					"ct":    ct,
				}
				_, err := validatePassphraseRecord(rec)
				valid := n > 0 && n&(n-1) == 0 && n >= kdfNMin && n <= kdfNMax &&
					r >= 1 && r <= kdfRMax && p >= 1 && p <= kdfPMax &&
					uint64(r)*uint64(p) < 1<<30 && uint64(n)*uint64(r)*128 <= kdfMemLimit
				if valid && err != nil {
					t.Fatalf("valid passphrase record (%d,%d,%d) rejected: %v", n, r, p, err)
				}
				if !valid && err == nil {
					t.Fatalf("invalid passphrase record (%d,%d,%d) accepted", n, r, p)
				}
			}
		}
	}
}
