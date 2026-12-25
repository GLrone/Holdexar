package secretbox

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCrossLanguageCredentialMatrix(t *testing.T) {
	const (
		passphrase       = "fixture-pass-123"
		masterHex        = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
		saltHex          = "00a68aa34c727fba4a29a78f2e24d9ae"
		stagingNewHex    = "f0e1d2c3b4a5968778695a4b3c2d1e0f00112233445566778899aabbccddeeff"
		passphraseRecord = `{"v": 1, "mode": "passphrase", "kdf": {"name": "scrypt", "n": 32768, "r": 8, "p": 1, "dklen": 32}, "salt": "rgFCN0NrwLjZzGE2Q9QzUw==", "nonce": "H-LUQwptFYAeFYwz", "ct": "TUUjUNOoeaZMjw1VZT01v9bg8I5b7AOssfolIbV5TrIIZN8DNit3DJRwVZNSvctU"}`
	)
	samples := []struct {
		purpose string
		plain   string
		token   string
	}{
		{"steam-cookies", "sk-0123456789abcdef", "enc1:AApuLQRZMRAnybIN:_3m3oZ1v2-2hLiWsMsK3cVquW03Xvy1It9Hr4leV9wf3ZnQ="},
		{"steam-cookies", "包含中文与符号：///?#&=+ 的凭据值", "enc1:UDkDfRi2gc5oriK8:W_MQKDE_FOwR8DCrNJoGMMg6fqVngyurh9E1NhLkk47D15djNVgeMvNSQfbqIDqPQq-ZV1aL9hKOLLrZkw=="},
		{"kv:account.steam_api_key", "sk-0123456789abcdef", "enc1:aNOUQbunbXoa_XPx:JeYg0wIljfjkyIXPDKHnwgPOYFmsLRXWoahwc9aM4W9KrwE="},
		{"kv:account.steam_api_key", "包含中文与符号：///?#&=+ 的凭据值", "enc1:xjaOwqmgHdIEZQoT:6rHBwru6EOOx6kZuhvAc9HWFjkcCwATjQF0-KZc6HSh3lNt_tSYrm0B67_o5WqrTe57xGMRl5nncFJV_ow=="},
		{"proxy-subscription", "sk-0123456789abcdef", "enc1:JSq6ySb1HreOGI5e:0dDYHcfYxZ2xoYFfro0vTEP77JMRgiaqmGwChf6clMEg9yI="},
		{"proxy-subscription", "包含中文与符号：///?#&=+ 的凭据值", "enc1:z21cv3EebzrXQrJV:RQX1a_QIHJWxBQvE10IhA_bBwbSwhrJM0INz-X7L1qD7sJsC9tX1zm-Tazij5pZfW0o-dkAAxT3ZEUjgFw=="},
		{"proxy-credential", "sk-0123456789abcdef", "enc1:vXkf-qNvoRwpFDpD:ET_mPqz-DSoXlPvvjbO4Uqn6OKj2HRDCxgltF43deuw3dkI="},
		{"proxy-credential", "包含中文与符号：///?#&=+ 的凭据值", "enc1:kvsM2kfw-tjuz62N:5xx3DPwW8oKhvE-3J98ANDFxqKR4cRw-5DuWam43brqaOSmUM2359MRTwwmc5qNcvvStyUYDfjccrcqJOg=="},
	}
	purposes := []string{"steam-cookies", "kv:account.steam_api_key", "proxy-subscription", "proxy-credential"}

	ResetState()
	t.Cleanup(ResetState)

	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "secret.master"), []byte(passphraseRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	saltBytes, _ := hex.DecodeString(saltHex)
	if err := os.WriteFile(filepath.Join(dataDir, saltFile), saltBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	rec, err := ReadRecord(dataDir)
	if err != nil || rec == nil {
		t.Fatalf("读取密钥记录失败: %v", err)
	}
	unlocked, err := unwrapPassphrase(rec, passphrase)
	if err != nil {
		t.Fatalf("scrypt 口令解封失败: %v", err)
	}
	if hex.EncodeToString(unlocked) != masterHex {
		t.Fatalf("scrypt 主密钥不符: got %x want %s", unlocked, masterHex)
	}

	ResetState()
	if _, err := DecryptSecretIn(dataDir, samples[0].token, samples[0].purpose); err == nil || !strings.Contains(err.Error(), "锁定") {
		t.Fatalf("锁定态未拒绝: %v", err)
	}
	LoadUnlockedKey(unlocked)

	for _, s := range samples {
		if got, err := DecryptWith(s.token, s.purpose, unlocked); err != nil || got != s.plain {
			t.Fatalf("显式主密钥解密失败 (%s): %v", s.purpose, err)
		}
		if got, err := DecryptSecretIn(dataDir, s.token, s.purpose); err != nil || got != s.plain {
			t.Fatalf("候选链解密失败 (%s): %v", s.purpose, err)
		}
		for _, other := range purposes {
			if other == s.purpose {
				continue
			}
			if _, err := DecryptSecretIn(dataDir, s.token, other); err == nil {
				t.Fatalf("跨用途解密未被拒绝 (%s→%s)", s.purpose, other)
			}
		}
	}

	stagingNew, _ := hex.DecodeString(stagingNewHex)
	legacyMaster, err := LegacyMaster(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	stagingRec := WrapStaging(legacyMaster, stagingNew)
	unwrappedOld := UnwrapStaging(stagingRec, stagingNew)
	if unwrappedOld == nil || hex.EncodeToString(unwrappedOld) != hex.EncodeToString(legacyMaster) {
		t.Fatal("过渡记录封装与解封不一致")
	}
}
