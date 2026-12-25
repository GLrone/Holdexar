package updatebundle_test

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"holdexar/hostkit"
	"holdexar/server-go/internal/updatebundle"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func hashes(files map[string][]byte) map[string]string {
	out := map[string]string{}
	for name, data := range files {
		out[name] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	return out
}

func sign(t *testing.T, version string, files map[string][]byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	check(t, err)
	id := "test-bundle-" + version
	t.Cleanup(hostkit.SetTrustedPubkey(id, hex.EncodeToString(pub)))
	m := map[string]any{
		"app": hostkit.AppName, "schema": hostkit.ManifestSchema, "kind": hostkit.PayloadManifestKind,
		"tag": "v" + version, "version": version, "files": hashes(files),
	}
	body, err := hostkit.CanonicalManifestBytes(m)
	check(t, err)
	m[hostkit.SignatureField] = map[string]string{
		"alg": "ed25519", "keyId": id, "sig": base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body)),
	}
	raw, err := json.Marshal(m)
	check(t, err)
	files[hostkit.EmbeddedPayloadManifestRel] = raw
}

func releaseZip(t *testing.T, files map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.zip")
	f, err := os.Create(path)
	check(t, err)
	w := zip.NewWriter(f)
	for name, data := range files {
		dst, err := w.Create(hostkit.PayloadDirName + "/" + name)
		check(t, err)
		_, err = dst.Write(data)
		check(t, err)
	}
	check(t, w.Close())
	check(t, f.Close())
	return path
}

func TestReadPatchRequiresExactSignedBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "part")
	body := []byte("data")
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	check(t, os.WriteFile(path, body, 0600))
	got, err := updatebundle.ReadPatch(path, 4, digest)
	check(t, err)
	if !bytes.Equal(got, body) {
		t.Fatal("changed data")
	}
	for _, size := range []int64{-1, 0, 3, 5, 1 << 30} {
		if _, err := updatebundle.ReadPatch(path, size, digest); err == nil {
			t.Fatalf("accepted size %d", size)
		}
	}
	if _, err := updatebundle.ReadPatch(path, 4, "bad"); err == nil {
		t.Fatal("accepted different bytes")
	}
}

func TestBuildAndRestore(t *testing.T) {
	const old, next = "1.0.0", "1.1.0"
	const launcher = "Holdexar.exe"
	const updater = "updater/UpdateHost.exe"
	const basePath, copyPath = "versions/" + old + "/" + launcher, "versions/" + next + "/" + launcher
	base := make([]byte, 64<<10)
	rand.New(rand.NewSource(5)).Read(base)
	change := append([]byte("prefix"), base...)
	icon := []byte("unchanged image")
	source := map[string][]byte{
		launcher: base, basePath: base, "versions/" + old + "/icon.png": icon,
		updater: []byte("unchanged helper"),
	}
	target := map[string][]byte{
		launcher: change, copyPath: change, "versions/" + next + "/icon.png": icon,
		updater:                         source[updater],
		"versions/" + next + "/new.txt": []byte("new file"),
	}
	sign(t, old, source)
	sign(t, next, target)
	prior, current := releaseZip(t, source), releaseZip(t, target)
	expected := hashes(target)
	from, patch, err := updatebundle.Build(prior, current, next, expected)
	check(t, err)
	if from != old {
		t.Fatalf("source version %q", from)
	}

	z, err := zip.NewReader(bytes.NewReader(patch), int64(len(patch)))
	check(t, err)
	entries := map[string]*zip.File{}
	for _, f := range z.File {
		entries[f.Name] = f
	}
	if len(z.File) != len(target)-1 || len(entries) != len(z.File) {
		t.Fatalf("expected one copy of the shared launcher, got %d entries", len(z.File))
	}
	delta := entries[expected[launcher]]
	if delta == nil || delta.Comment != hashes(source)[basePath] || delta.UncompressedSize64 <= 4 || delta.UncompressedSize64 >= uint64(len(change)/10) {
		t.Fatal("launcher was not encoded against its signed source")
	}
	for _, name := range []string{updater, "versions/" + next + "/icon.png"} {
		e := entries[expected[name]]
		if e == nil || e.Comment != e.Name || e.UncompressedSize64 != 0 {
			t.Fatalf("unchanged %s was not reused", name)
		}
	}

	root, stage := t.TempDir(), t.TempDir()
	for name, data := range source {
		if name == launcher {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(name))
		check(t, os.MkdirAll(filepath.Dir(path), 0755))
		check(t, os.WriteFile(path, data, 0644))
	}
	var total int64
	for _, b := range target {
		total += int64(len(b))
	}
	dest := filepath.Join(stage, hostkit.PayloadDirName)
	check(t, updatebundle.Restore(t.Context(), root, dest, old, next, expected, patch, total))
	if reason := hostkit.VerifyFilesExactSet(dest, expected); reason != "" {
		t.Fatal(reason)
	}
	tag, err := json.Marshal(map[string]string{"tag": "v" + next})
	check(t, err)
	check(t, os.WriteFile(filepath.Join(stage, hostkit.StagingManifestName), tag, 0644))
	check(t, hostkit.VerifyStagedTrust(stage, next))

	badPatch := bytes.Clone(patch)
	off, err := delta.DataOffset()
	check(t, err)
	badPatch[off+4] ^= 1
	badHashes := maps.Clone(expected)
	badHashes[launcher] = hashes(source)[basePath]
	for _, tc := range []struct {
		name, version string
		files         map[string]string
		data          []byte
		limit         int64
	}{
		{"wrong version", "1.2.0", expected, patch, total},
		{"wrong hash", next, badHashes, patch, total},
		{"tampered", next, expected, badPatch, total},
		{"truncated", next, expected, patch[:len(patch)/2], total},
		{"expanded size", next, expected, patch, int64(len(change) - 1)},
		{"total includes copies", next, expected, patch, total - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), hostkit.PayloadDirName)
			if err := updatebundle.Restore(t.Context(), root, output, old, tc.version, tc.files, tc.data, tc.limit); err == nil {
				t.Fatal("accepted invalid bundle")
			}
		})
	}
	check(t, os.WriteFile(filepath.Join(root, basePath), []byte("different installed file"), 0644))
	if err := updatebundle.Restore(t.Context(), root, filepath.Join(t.TempDir(), hostkit.PayloadDirName), old, next, expected, patch, total); err == nil {
		t.Fatal("accepted different installed file")
	}
}

func TestBuildRequiresSignedSourceAndExactTarget(t *testing.T) {
	const old, next = "1.0.0", "1.1.0"
	const src, dst = "versions/1.0.0/a.txt", "versions/1.1.0/a.txt"
	const signed = hostkit.EmbeddedPayloadManifestRel
	data := []byte("same bytes")
	source := map[string][]byte{src: data}
	target := map[string][]byte{dst: data, "versions/1.1.0/b.txt": data}
	sign(t, old, source)
	sign(t, next, target)
	expected := hashes(target)
	for _, tc := range []struct {
		name, key string
		change    []byte
		target    bool
	}{
		{"missing signature", signed, nil, false},
		{"altered signed content", signed, bytes.Replace(source[signed], []byte(`"schema":`), []byte(`"extra":true,"schema":`), 1), false},
		{"trailing manifest data", signed, bytes.Join([][]byte{source[signed], []byte("{}")}, nil), false},
		{"altered source", src, []byte("different source"), false},
		{"altered target", dst, []byte("different target"), true},
		{"altered duplicate", "versions/1.1.0/b.txt", []byte("different duplicate"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := maps.Clone(source), maps.Clone(target)
			changed := a
			if tc.target {
				changed = b
			}
			if tc.change == nil {
				delete(changed, tc.key)
			} else {
				changed[tc.key] = tc.change
			}
			if _, _, err := updatebundle.Build(releaseZip(t, a), releaseZip(t, b), next, expected); err == nil {
				t.Fatal("accepted invalid release")
			}
		})
	}
}
