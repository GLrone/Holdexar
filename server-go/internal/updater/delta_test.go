package updater

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"holdexar/hostkit"
	"holdexar/server-go/internal/updatebundle"
)

func TestDownloadSignedDelta(t *testing.T) {
	forceWindowsPlatform(t, true)
	const key, old, next = "delta-test", "1.0.0", "1.1.0"
	const tag, fullName = "v" + next, "Holdexar-win64-v" + next + ".zip"
	const source = "versions/" + old + "/Holdexar.exe"
	priv := installTestTrustKey(t, key)
	base := make([]byte, 1<<20)
	rand.New(rand.NewSource(3)).Read(base)
	target := append([]byte("new header"), base...)
	oldManifest := signReleaseManifestForTest(t, priv, key, map[string]any{
		"schema": hostkit.ManifestSchema, "app": hostkit.AppName, "kind": hostkit.PayloadManifestKind,
		"version": old, "tag": "v" + old, "files": map[string]string{source: sha256Hex(base)},
	})
	raw, err := json.Marshal(oldManifest)
	if err != nil {
		t.Fatal(err)
	}
	archive := func(files map[string][]byte) (string, []byte) {
		t.Helper()
		var buf bytes.Buffer
		w := newZipWriter(&buf)
		for name, data := range files {
			if err := w.add(appPayloadDir+"/"+name, data); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "fixture.zip")
		if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return path, buf.Bytes()
	}
	prior, _ := archive(map[string][]byte{source: base, hostkit.EmbeddedPayloadManifestRel: raw})
	current, full := archive(map[string][]byte{"Holdexar.exe": target})
	files := map[string]string{"Holdexar.exe": sha256Hex(target)}
	_, patch, err := updatebundle.Build(prior, current, next, files)
	if err != nil {
		t.Fatal(err)
	}
	patchName := updatebundle.Name(old, next)
	fullHash, patchHash := sha256Hex(full), sha256Hex(patch)
	bad := bytes.Clone(patch)
	bad[len(bad)/2] ^= 1
	badFull := bytes.Clone(full)
	badFull[len(badFull)/2] ^= 1
	for _, tc := range []struct {
		name, version               string
		installed, served, fullPart []byte
		reject, cancel, resume      bool
		want                        []string
	}{
		{name: "delta only", want: []string{patchName}},
		{name: "changed delta", served: bad, want: []string{patchName, fullName}},
		{name: "changed installation", installed: []byte("other build"), want: []string{patchName, fullName}},
		{name: "other version", version: "0.9.0", want: []string{fullName}},
		{name: "unsigned delta change", reject: true},
		{name: "complete full part", fullPart: full},
		{name: "corrupt full part", fullPart: badFull, want: []string{fullName}},
		{name: "cancel after restore", cancel: true, want: []string{patchName}},
		{name: "resume delta", resume: true, want: []string{patchName}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.version == "" {
				tc.version = old
			}
			if tc.installed == nil {
				tc.installed = base
			}
			if tc.served == nil {
				tc.served = patch
			}
			edge := map[string]any{
				"format": updatebundle.Format, "name": patchName, "from": old, "to": next,
				"sha256": patchHash, "size": len(patch),
			}
			release := signReleaseManifestForTest(t, priv, key, map[string]any{
				"schema": hostkit.ManifestSchema, "app": hostkit.AppName, "version": next, "tag": tag,
				"assets": []any{map[string]any{
					"role": "app", "name": fullName, "size": len(full), "sha256": fullHash, "files": files,
				}},
				"deltas": map[string]any{old: edge},
			})
			if tc.reject {
				edge["size"] = len(patch) + 1
			}
			manifest, err := json.Marshal(release)
			if err != nil {
				t.Fatal(err)
			}

			root := t.TempDir()
			path := filepath.Join(root, "versions", tc.version, "Holdexar.exe")
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, tc.installed, 0600); err != nil {
				t.Fatal(err)
			}
			svc := &Service{InstallRoot: root, Version: tc.version}
			stage := svc.stagingDir()
			patchPart := "delta-" + patchHash + ".part"
			seed := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.fullPart != nil {
				seed(partName, tc.fullPart)
				meta := fmt.Sprintf(`{"tag":%q,"asset":%q,"size":%d,"sha256":%q}`, tag, fullName, len(full), fullHash)
				seed(downloadMetaName, []byte(meta))
			}
			var wantRange string
			if tc.resume {
				split := len(patch) / 2
				seed(patchPart, patch[:split])
				wantRange = fmt.Sprintf("bytes=%d-", split)
			}
			var cancelled bool
			if tc.cancel {
				svc.Log = func(format string, _ ...any) {
					if strings.HasPrefix(format, "差量还原完成") {
						cancelled = true
						svc.CancelDownload()
					}
				}
			}
			var mu sync.Mutex
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				name := r.URL.Path[1:]
				if name == ManifestAsset {
					_, _ = w.Write(manifest)
					return
				}
				if rng := r.Header.Get("Range"); rng != "bytes=0-0" || len(tc.want) == 0 {
					if rng != wantRange {
						t.Errorf("Range %q, want %q", rng, wantRange)
					}
					mu.Lock()
					requests = append(requests, name)
					mu.Unlock()
				}
				switch name {
				case patchName:
					http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(tc.served))
				case fullName:
					http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(full))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Setenv("HOLDEXAR_UPDATE_URL", server.URL)
			svc.HTTPClient = server.Client()
			result := svc.Download(t.Context(), tag, fullHash, fullName, int64(len(full)), "")
			server.Close()
			progress, pending := svc.Progress(), svc.PendingStatus()
			t.Logf("downloads=%v progress=%v pending=%v", requests, progress, pending)
			if !slices.Equal(requests, tc.want) {
				t.Fatalf("requests %v, want %v", requests, tc.want)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, tc.installed) {
				t.Fatal("download changed the installed file")
			}
			if leftovers, err := filepath.Glob(filepath.Join(stage, ".transfer-*")); err != nil || len(leftovers) > 0 {
				t.Fatalf("temporary transfers %v, err=%v", leftovers, err)
			}
			if tc.cancel {
				_, _, reason := hostkit.VerifyStagedPayload(stage, tc.version)
				if !cancelled || result["cancelled"] != true || progress["code"] != "cancelled" || pending["pending"] != false || reason == "" {
					t.Fatalf("cancelled restore must not be ready: %v", result)
				}
				return
			}
			if tc.reject {
				if result["ok"] != false || progress["code"] != "verify_failed" || pending["pending"] != false {
					t.Fatalf("invalid release accepted: %v", result)
				}
				return
			}
			if result["ok"] != true || pending["pending"] != true || pending["tag"] != tag {
				t.Fatalf("not ready for restart: %v", result)
			}
			size := len(full)
			if len(tc.want) > 0 && tc.want[len(tc.want)-1] == patchName {
				size = len(patch)
			}
			if progress["phase"] != "done" || progress["percent"] != float64(100) ||
				progress["total"] != int64(size) || progress["received"] != int64(size) {
				t.Fatalf("incorrect final progress: %v", progress)
			}
			version, _, reason := hostkit.VerifyStagedPayload(stage, tc.version)
			if version != next || reason != "" {
				t.Fatalf("staged version %q: %s", version, reason)
			}
			for _, name := range []string{patchPart, partName, downloadMetaName} {
				if _, err := os.Stat(filepath.Join(stage, name)); !os.IsNotExist(err) {
					t.Fatalf("temporary %s not cleared: %v", name, err)
				}
			}
		})
	}
}
