package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"holdexar/hostkit"
)

func TestSignedTransfers(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "test.pem")
	pub, err := generateSigningKeypair(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hostkit.SetTrustedPubkey("transfer-test", pub))
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const version = "1.0.3"
	data := make([]byte, 64<<10)
	rand.New(rand.NewSource(9)).Read(data)
	pack := func(v string) string {
		app := filepath.Join(dir, v, hostkit.AppName)
		check(os.MkdirAll(filepath.Join(app, "versions", v), 0755))
		check(os.WriteFile(filepath.Join(app, "versions", v, "Holdexar.exe"), append([]byte(v), data...), 0644))
		check(signPayloadDir(app, v, key))
		p := filepath.Join(dir, appZipName(v))
		if cmdPackZip([]string{"--dir", app, "--out", p}) != 0 {
			t.Fatal("pack-zip failed")
		}
		return p
	}
	older, old, next := pack("1.0.1"), pack("1.0.2"), pack(version)
	if priorArchive(dir, version) != old {
		t.Fatal("did not select the nearest previous version")
	}
	standalone := filepath.Join(dir, installName(version))
	check(os.WriteFile(standalone, []byte("test"), 0644))
	if _, err := buildAndWriteManifest(dir, dir, next, version, key); err == nil {
		t.Fatal("unpaired standalone archive accepted")
	}
	zipHash, err := sha256File(next)
	check(err)
	hash, err := sha256File(standalone)
	check(err)
	sums := fmt.Sprintf("%s  %s\n%s  %s\n", zipHash, filepath.Base(next), hash, filepath.Base(standalone))
	check(os.WriteFile(filepath.Join(dir, "sha256.txt"), []byte(sums), 0644))
	for _, sources := range [][]string{nil, {older, old}} {
		signed, err := buildAndWriteManifest(dir, dir, next, version, key, sources...)
		check(err)
		if len(signed["assets"].([]any)) != 1 {
			t.Fatal("legacy asset list changed")
		}
		deltas := signed["deltas"].(map[string]any)
		if len(deltas) != max(len(sources), 1) || deltas["1.0.2"] == nil {
			t.Fatal("wrong direct transfers")
		}
		paths, err := transferArtifacts(dir, version, signed, findAppAsset(signed))
		check(err)
		if len(paths) != len(deltas)+2 {
			t.Fatal("missing artifact")
		}
		deltas["1.0.2"].(map[string]any)["from"] = "1.0.1"
		if ok, _ := hostkit.CheckManifestTrusted(signed); ok {
			t.Fatal("signature did not cover transfer")
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, manifestAsset))
	check(err)
	signed, err := decodeJSONUseNumber(b)
	check(err)
	check(os.WriteFile(standalone, []byte("evil"), 0644))
	if _, err := transferArtifacts(dir, version, signed, findAppAsset(signed)); err == nil {
		t.Fatal("changed artifact accepted")
	}
}
