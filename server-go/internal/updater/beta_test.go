package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"holdexar/hostkit"
)

func buildSignedZipAndManifest(t *testing.T, priv ed25519.PrivateKey, keyID, version string) ([]byte, map[string]any) {
	t.Helper()
	exeBody := []byte("MZ-holdexar-" + version)
	var buf bytes.Buffer
	zw := newZipWriter(&buf)
	if err := zw.add(hostkit.AppName+"/Holdexar.exe", exeBody); err != nil {
		t.Fatal(err)
	}
	if err := zw.close(); err != nil {
		t.Fatal(err)
	}
	zipBytes := buf.Bytes()
	assetName := "Holdexar-win64-v" + version + ".zip"
	manifest := signReleaseManifestForTest(t, priv, keyID, map[string]any{
		"schema":  json.Number("2"),
		"app":     hostkit.AppName,
		"version": version,
		"tag":     "v" + version,
		"notes":   "notes for " + version,
		"assets": []any{
			map[string]any{
				"role":   "app",
				"name":   assetName,
				"size":   json.Number(strconv.Itoa(len(zipBytes))),
				"sha256": sha256Hex(zipBytes),
				"files": map[string]any{
					"Holdexar.exe": sha256Hex(exeBody),
				},
			},
		},
	})
	return zipBytes, manifest
}

func TestBetaChannelSelectionAndDownload(t *testing.T) {
	prevOS := currentGOOS
	currentGOOS = "windows"
	t.Cleanup(func() { currentGOOS = prevOS })

	prevMin := minPackageBytes
	minPackageBytes = 1
	t.Cleanup(func() { minPackageBytes = prevMin })

	priv := installTestTrustKey(t, "beta-test-k")

	t.Run("beta off ignores beta.json and filters prerelease in latest.json", func(t *testing.T) {
		_, stable := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.2")
		_, beta := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.3-beta.1")
		var betaHits int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/latest.json":
				_ = json.NewEncoder(w).Encode(stable)
			case "/beta.json":
				betaHits++
				_ = json.NewEncoder(w).Encode(beta)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("HOLDEXAR_UPDATE_URL", srv.URL)

		svc := New(Deps{
			Version:     "0.4.2",
			InstallRoot: t.TempDir(),
			IncludeBeta: func() bool { return false },
		})
		res := svc.CheckUpdate(srv.Client())
		if betaHits != 0 {
			t.Fatalf("expected beta.json not to be requested when toggle OFF, got %d hits", betaHits)
		}
		if res["available"] != false || res["latest"] != "0.4.2" || res["is_prerelease"] != false || res["channel"] != "stable" {
			t.Fatalf("unexpected stable result: %#v", res)
		}

		// Even if latest.json somehow contains a prerelease, toggle OFF must filter it out.
		srvPre := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/latest.json" {
				_ = json.NewEncoder(w).Encode(beta)
				return
			}
			http.NotFound(w, r)
		}))
		defer srvPre.Close()
		t.Setenv("HOLDEXAR_UPDATE_URL", srvPre.URL)

		filtered := svc.CheckUpdate(srvPre.Client())
		if filtered["available"] != false || filtered["is_prerelease"] != false || filtered["channel"] != "stable" {
			t.Fatalf("expected prerelease in latest.json to be filtered when beta OFF, got: %#v", filtered)
		}
	})

	t.Run("beta on picks 0.4.3-beta.1 over 0.4.2", func(t *testing.T) {
		_, stable := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.2")
		_, beta := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.3-beta.1")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/latest.json":
				_ = json.NewEncoder(w).Encode(stable)
			case "/beta.json":
				_ = json.NewEncoder(w).Encode(beta)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("HOLDEXAR_UPDATE_URL", srv.URL)

		svc := New(Deps{
			Version:     "0.4.2",
			InstallRoot: t.TempDir(),
			IncludeBeta: func() bool { return true },
		})
		res := svc.CheckUpdate(srv.Client())
		if res["available"] != true || res["latest"] != "0.4.3-beta.1" || res["is_prerelease"] != true || res["channel"] != "beta" {
			t.Fatalf("expected beta update 0.4.3-beta.1, got: %#v", res)
		}
	})

	t.Run("beta on graduates to stable 0.4.3 over 0.4.3-beta.1", func(t *testing.T) {
		_, stable := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.3")
		_, beta := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.3-beta.1")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/latest.json":
				_ = json.NewEncoder(w).Encode(stable)
			case "/beta.json":
				_ = json.NewEncoder(w).Encode(beta)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("HOLDEXAR_UPDATE_URL", srv.URL)

		svc := New(Deps{
			Version:     "0.4.3-beta.1",
			InstallRoot: t.TempDir(),
			IncludeBeta: func() bool { return true },
		})
		res := svc.CheckUpdate(srv.Client())
		if res["available"] != true || res["latest"] != "0.4.3" || res["is_prerelease"] != false || res["channel"] != "stable" {
			t.Fatalf("expected graduation to stable 0.4.3, got: %#v", res)
		}
	})

	t.Run("beta on falls back to latest.json when beta.json is 404", func(t *testing.T) {
		_, stable := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.3")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/latest.json" {
				_ = json.NewEncoder(w).Encode(stable)
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		t.Setenv("HOLDEXAR_UPDATE_URL", srv.URL)

		svc := New(Deps{
			Version:     "0.4.2",
			InstallRoot: t.TempDir(),
			IncludeBeta: func() bool { return true },
		})
		res := svc.CheckUpdate(srv.Client())
		if res["available"] != true || res["latest"] != "0.4.3" || res["is_prerelease"] != false || res["channel"] != "stable" {
			t.Fatalf("expected fallback to stable 0.4.3, got: %#v", res)
		}
	})

	t.Run("Download stages beta manifest when toggle ON", func(t *testing.T) {
		_, stable := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.2")
		betaZip, beta := buildSignedZipAndManifest(t, priv, "beta-test-k", "0.4.3-beta.1")
		assetName := "Holdexar-win64-v0.4.3-beta.1.zip"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/latest.json":
				_ = json.NewEncoder(w).Encode(stable)
			case "/beta.json":
				_ = json.NewEncoder(w).Encode(beta)
			case "/" + assetName:
				w.Header().Set("Content-Length", strconv.Itoa(len(betaZip)))
				_, _ = w.Write(betaZip)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("HOLDEXAR_UPDATE_URL", srv.URL)

		installRoot := t.TempDir()
		svc := New(Deps{
			Version:     "0.4.2",
			InstallRoot: installRoot,
			DataDir:     t.TempDir(),
			IncludeBeta: func() bool { return true },
		})
		svc.HTTPClient = srv.Client()
		res := svc.Download(context.Background(), "v0.4.3-beta.1", sha256Hex(betaZip), assetName, int64(len(betaZip)), "")
		if res["ok"] != true {
			t.Fatalf("expected beta Download to succeed, got: %#v", res)
		}
		stagingDir := filepath.Join(installRoot, StagingDirName)
		if err := hostkit.VerifyStagedTrust(stagingDir, "0.4.3-beta.1"); err != nil {
			t.Fatalf("VerifyStagedTrust failed on staged beta: %v", err)
		}
		raw, err := os.ReadFile(filepath.Join(stagingDir, StagingManifest))
		if err != nil || !strings.Contains(string(raw), `"v0.4.3-beta.1"`) {
			t.Fatalf("staged manifest missing beta tag: err=%v body=%s", err, string(raw))
		}
	})
}
