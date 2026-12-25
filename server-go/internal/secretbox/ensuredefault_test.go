package secretbox

import (
	"testing"
)

func TestEnsureDefaultRecordProvisionsDPAPIOnFreshDir(t *testing.T) {
	if !DpapiAvailable() {
		t.Skip("DPAPI 仅 Windows")
	}
	dir := t.TempDir()
	if err := EnsureDefaultRecord(dir); err != nil {
		t.Fatal(err)
	}
	mode, err := ModeOf(dir)
	if err != nil || mode != ModeDPAPI {
		t.Fatalf("新目录应默认 dpapi：%q %v", mode, err)
	}
	before := SnapshotRecord(dir)
	if err := EnsureDefaultRecord(dir); err != nil {
		t.Fatal(err)
	}
	if string(SnapshotRecord(dir)) != string(before) {
		t.Fatal("重复调用不得改写既有密钥记录")
	}
}

func TestEnsureDefaultRecordKeepsExistingRecord(t *testing.T) {
	dir := t.TempDir()
	master := randBytes(keyBytes)
	recFile, err := WrapPassphrase(master, "pass-hxtest-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteRecord(dir, recFile); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultRecord(dir); err != nil {
		t.Fatal(err)
	}
	mode, _ := ModeOf(dir)
	if mode != ModePassphrase {
		t.Fatalf("已有记录不得被改写：%q", mode)
	}
}

func TestLegacyCiphertextDecryptsAfterDefaultUpgrade(t *testing.T) {
	if !DpapiAvailable() {
		t.Skip("DPAPI 仅 Windows")
	}
	dir := t.TempDir()
	legacy, err := LegacyMaster(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacyTok, err := EncryptWith("HXTEST-legacy-secret", "steam-cookies", legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultRecord(dir); err != nil {
		t.Fatal(err)
	}
	got, err := DecryptSecretIn(dir, legacyTok, "steam-cookies")
	if err != nil || got != "HXTEST-legacy-secret" {
		t.Fatalf("升级后存量 legacy 密文应经候选链兜底解开：%q %v", got, err)
	}
	tok, err := EncryptSecretIn(dir, "HXTEST-new-secret", "steam-cookies")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecryptSecretIn(dir, tok, "steam-cookies"); err != nil || got != "HXTEST-new-secret" {
		t.Fatalf("新写入往返失败：%q %v", got, err)
	}
}
