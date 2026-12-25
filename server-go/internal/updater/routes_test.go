package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/hostkit"
)

func forceWindowsPlatform(t *testing.T, supported bool) {
	t.Helper()
	orig := currentGOOS
	if supported {
		currentGOOS = "windows"
	} else {
		currentGOOS = "linux"
	}
	t.Cleanup(func() { currentGOOS = orig })
}

func writeSignedUpdateFixture(t *testing.T, version string) (string, string, []byte, []byte) {
	t.Helper()
	priv := installTestTrustKey(t, "routes-k")
	var zipBuf bytes.Buffer
	zw := newZipWriter(&zipBuf)
	exeBytes := []byte("MZ-routes-test-payload")
	if err := zw.add("Holdexar/Holdexar.exe", exeBytes); err != nil {
		t.Fatal(err)
	}
	if err := zw.close(); err != nil {
		t.Fatal(err)
	}
	zipBytes := zipBuf.Bytes()
	zipHash := sha256Hex(zipBytes)
	assetName := "Holdexar-win64-v" + version + ".zip"
	release := signReleaseManifestForTest(t, priv, "routes-k", map[string]any{
		"schema":  json.Number("2"),
		"app":     hostkit.AppName,
		"version": version,
		"tag":     "v" + version,
		"notes":   "route test notes",
		"assets": []any{map[string]any{
			"role":   "app",
			"name":   assetName,
			"size":   json.Number(jsonNumberFromInt(len(zipBytes))),
			"sha256": zipHash,
			"files":  map[string]any{"Holdexar.exe": sha256Hex(exeBytes)},
		}},
	})
	raw, err := json.Marshal(release)
	if err != nil {
		t.Fatal(err)
	}
	return assetName, zipHash, zipBytes, raw
}

func TestUpdateCheckRouteSupportedAndUnsupported(t *testing.T) {
	assetName, zipHash, zipBytes, releaseRaw := writeSignedUpdateFixture(t, "0.4.0")
	size := len(zipBytes)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest.json" {
			_, _ = w.Write(releaseRaw)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	t.Setenv("HOLDEXAR_UPDATE_URL", srv.URL)

	forceWindowsPlatform(t, true)
	mux := http.NewServeMux()
	svc := New(Deps{DataDir: t.TempDir(), InstallRoot: t.TempDir(), Version: "0.3.9"})
	svc.Register(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/update-check", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["available"] != true || got["latest"] != "0.4.0" || got["asset"] != assetName || got["sha256"] != zipHash {
		t.Fatalf("unexpected update-check payload: %#v", got)
	}
	if int(got["sizeBytes"].(float64)) != size {
		t.Fatalf("sizeBytes=%v want %d", got["sizeBytes"], size)
	}

	forceWindowsPlatform(t, false)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/update-check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("unsupported status=%d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["available"] != false || got["supported"] != false || got["reason"] != "unsupported_platform" {
		t.Fatalf("unexpected unsupported payload: %#v", got)
	}
}

func TestUpdateDownloadRouteUnsupportedAndTrailingJSON(t *testing.T) {
	mux := http.NewServeMux()
	svc := New(Deps{DataDir: t.TempDir(), InstallRoot: t.TempDir(), Version: "0.3.9"})
	svc.Register(mux)

	forceWindowsPlatform(t, false)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/update-download", strings.NewReader(`{"tag":"v0.4.0"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持应用内换装") {
		t.Fatalf("unsupported platform response=%d %s", rec.Code, rec.Body.String())
	}

	forceWindowsPlatform(t, true)
	for _, tc := range []struct {
		name string
		body *strings.Reader
	}{
		{"empty body", strings.NewReader("")},
		{"trailing json", strings.NewReader(`{"tag":"v0.4.0"}{"extra":1}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/update-download", tc.body))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "请求体无效") {
				t.Fatalf("got %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestUpdateDownloadRouteConflictCancelAndServiceClose(t *testing.T) {
	forceWindowsPlatform(t, true)
	oldMin := minPackageBytes
	minPackageBytes = 0
	t.Cleanup(func() { minPackageBytes = oldMin })

	assetName, zipHash, zipBytes, releaseRaw := writeSignedUpdateFixture(t, "0.4.0")
	size := len(zipBytes)

	downloadEntered := make(chan struct{}, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(releaseRaw)
		case "/" + assetName:
			if r.Header.Get("Range") == "bytes=0-0" {
				w.Header().Set("Content-Range", "bytes 0-0/"+jsonNumberFromInt(size))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte("M"))
				return
			}
			select {
			case downloadEntered <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Length", jsonNumberFromInt(size))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("MZ"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("HOLDEXAR_UPDATE_URL", server.URL)

	root := t.TempDir()
	svc := New(Deps{DataDir: filepath.Join(root, "data"), InstallRoot: root, Version: "0.3.9"})
	mux := http.NewServeMux()
	svc.Register(mux)

	body := `{"tag":"v0.4.0","sha256":"` + zipHash + `","asset":"` + assetName + `","size":` + jsonNumberFromInt(size) + `}`
	reqCtx, reqCancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/update-download", strings.NewReader(body)).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	reqCancel() // Cancelling request context must not cancel background download.
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"started":true`) {
		t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
	}

	select {
	case <-downloadEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("background download did not reach stream handler after request context cancelled")
	}

	// Second concurrent request gets 409 Conflict.
	recDup := httptest.NewRecorder()
	mux.ServeHTTP(recDup, httptest.NewRequest(http.MethodPost, "/api/v1/system/update-download", strings.NewReader(body)))
	if recDup.Code != http.StatusConflict || !strings.Contains(recDup.Body.String(), "已有更新下载进行中") {
		t.Fatalf("concurrent status=%d body=%s", recDup.Code, recDup.Body.String())
	}

	// Progress reports running while download is active.
	recProg := httptest.NewRecorder()
	mux.ServeHTTP(recProg, httptest.NewRequest(http.MethodGet, "/api/v1/system/update-progress", nil))
	var prog map[string]any
	_ = json.Unmarshal(recProg.Body.Bytes(), &prog)
	if prog["running"] != true {
		t.Fatalf("expected running=true, got %#v", prog)
	}

	// Cancel while running sets cancel flag and keeps staging (.part).
	recCancel := httptest.NewRecorder()
	mux.ServeHTTP(recCancel, httptest.NewRequest(http.MethodPost, "/api/v1/system/update-cancel", nil))
	if recCancel.Code != http.StatusOK || !strings.Contains(recCancel.Body.String(), `"cancelled":true`) || !strings.Contains(recCancel.Body.String(), `"cleared":false`) {
		t.Fatalf("cancel while running=%d body=%s", recCancel.Code, recCancel.Body.String())
	}

	// Service.Close cancels service lifetime context, stops download goroutine cleanly.
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer closeCancel()
	if err := svc.Close(closeCtx); err != nil {
		t.Fatalf("svc.Close failed: %v", err)
	}

	// Post-close start returns 503 Service Unavailable without spawning background work.
	recClosed := httptest.NewRecorder()
	mux.ServeHTTP(recClosed, httptest.NewRequest(http.MethodPost, "/api/v1/system/update-download", strings.NewReader(body)))
	if recClosed.Code != http.StatusServiceUnavailable {
		t.Fatalf("post-close status=%d body=%s", recClosed.Code, recClosed.Body.String())
	}

	// Cancel when idle clears staging directory.
	recClear := httptest.NewRecorder()
	mux.ServeHTTP(recClear, httptest.NewRequest(http.MethodPost, "/api/v1/system/update-cancel", nil))
	if recClear.Code != http.StatusOK || !strings.Contains(recClear.Body.String(), `"cleared":true`) {
		t.Fatalf("idle cancel=%d body=%s", recClear.Code, recClear.Body.String())
	}
}

func TestCancelLockedStaging(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows file sharing rules")
	}
	svc := New(Deps{InstallRoot: t.TempDir(), Version: "0.3.9"})
	mux := http.NewServeMux()
	svc.Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	request := func(t *testing.T, method, action string, status int) map[string]any {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+"/api/v1/system/update-"+action, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s HTTP %d: %v", action, resp.StatusCode, body)
		if resp.StatusCode != status {
			t.Fatalf("want status=%d", status)
		}
		return body
	}
	for _, locked := range []string{StagingManifest, "payload"} {
		t.Run(locked, func(t *testing.T) {
			stage := svc.stagingDir()
			writeManifestJSON(t, stage, map[string]any{"tag": "v0.4.0", "ready": true})
			payload := filepath.Join(stage, "payload")
			if err := os.WriteFile(payload, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(filepath.Join(stage, locked))
			if err != nil {
				t.Fatal(err)
			}
			func() {
				defer f.Close()
				body := request(t, http.MethodPost, "cancel", http.StatusInternalServerError)
				pending := request(t, http.MethodGet, "pending", http.StatusOK)
				if body["cleared"] != false || pending["pending"] != (locked == StagingManifest) || !fileExists(payload) {
					t.Fatal("incorrect staging state after failed cleanup")
				}
			}()
			body := request(t, http.MethodPost, "cancel", http.StatusOK)
			pending := request(t, http.MethodGet, "pending", http.StatusOK)
			if body["cleared"] != true || pending["pending"] != false || fileExists(payload) {
				t.Fatal("staging not cleared after retry")
			}
		})
	}
}

type stagedNotes func() any

func (notify stagedNotes) MarshalJSON() ([]byte, error) {
	return json.Marshal(notify())
}

func TestCancelDuringReadyPublication(t *testing.T) {
	svc := New(Deps{InstallRoot: t.TempDir(), Version: "0.3.9"})
	mux := http.NewServeMux()
	svc.Register(mux)
	name, digest, zipBytes, raw := writeSignedUpdateFixture(t, "0.4.0")
	oldMin := minPackageBytes
	minPackageBytes = 0
	t.Cleanup(func() { minPackageBytes = oldMin })
	stage := svc.stagingDir()
	part := filepath.Join(stage, partName)
	if err := os.WriteFile(part, zipBytes, 0600); err != nil {
		t.Fatal(err)
	}
	var release map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&release); err != nil {
		t.Fatal(err)
	}
	files, ok := hostkit.ValidPayloadFiles(release["assets"].([]any)[0].(map[string]any)["files"])
	if !ok {
		t.Fatal("invalid payload files")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/update-cancel", nil)
	started, done := make(chan struct{}), make(chan struct{})
	// 在最终清单编码时发起取消，不依赖下载速度或延时。
	writes := 0
	notes := release["notes"]
	release["notes"] = stagedNotes(func() any {
		writes++
		if writes == 2 {
			go func() {
				close(started)
				mux.ServeHTTP(rec, req)
				close(done)
			}()
			<-started
		}
		return notes
	})
	size := int64(len(zipBytes))
	svc.MarkDownloadStarting("v0.4.0", size)
	result := svc.runDownload(t.Context(), stage, part, filepath.Join(stage, downloadMetaName), "v0.4.0", digest, name, size, "", release, files)
	if writes != 2 {
		t.Fatalf("manifest writes=%d result=%v", writes, result)
	}
	<-done
	pending := svc.PendingStatus()["pending"]
	t.Logf("cancel at publication: status=%d body=%s pending=%v", rec.Code, rec.Body, pending)
	if rec.Code != http.StatusOK || pending != false || svc.Progress()["ok"] != false {
		t.Fatalf("cancel at publication: status=%d body=%s pending=%v progress=%v", rec.Code, rec.Body, pending, svc.Progress())
	}
}

func TestUpdatePendingAndAckRoutes(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(root, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	svc := New(Deps{DataDir: dataDir, InstallRoot: root, Version: "0.4.0"})
	mux := http.NewServeMux()
	svc.Register(mux)

	if err := os.WriteFile(filepath.Join(root, "state", "transaction.json"),
		[]byte(`{"attemptId":"att-1","stage":"committed","targetVersion":"0.4.0","currentVersion":"0.4.0","sourceVersion":"0.3.9","dataAccepted":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "logs", "update-diagnosis.json"),
		[]byte(`{"attemptId":"att-1","targetVersion":"0.4.0","sourceVersion":"0.3.9","stage":"committed","success":true,"notes":"route notes"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	recPending := httptest.NewRecorder()
	mux.ServeHTTP(recPending, httptest.NewRequest(http.MethodGet, "/api/v1/system/update-pending", nil))
	if recPending.Code != http.StatusOK {
		t.Fatalf("pending status=%d", recPending.Code)
	}
	var pending map[string]any
	_ = json.Unmarshal(recPending.Body.Bytes(), &pending)
	if pending["justUpdated"] == nil {
		t.Fatalf("expected justUpdated populated: %#v", pending)
	}

	recAck := httptest.NewRecorder()
	mux.ServeHTTP(recAck, httptest.NewRequest(http.MethodPost, "/api/v1/system/update-ack", nil))
	var ack map[string]any
	_ = json.Unmarshal(recAck.Body.Bytes(), &ack)
	if ack["acknowledged"] != true || ack["updated"] != true {
		t.Fatalf("unexpected ack response: %#v", ack)
	}

	// Stage a ready manifest for a newer version and verify pending projection.
	if err := os.MkdirAll(svc.stagingDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc.stagingDir(), StagingManifest),
		[]byte(`{"ready":true,"tag":"v0.4.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	recPending2 := httptest.NewRecorder()
	mux.ServeHTTP(recPending2, httptest.NewRequest(http.MethodGet, "/api/v1/system/update-pending", nil))
	_ = json.Unmarshal(recPending2.Body.Bytes(), &pending)
	if pending["pending"] != true || pending["tag"] != "v0.4.1" || pending["justUpdated"] != nil {
		t.Fatalf("unexpected pending2 payload: %#v", pending)
	}
}

func TestDoProbeWithProxyChannelUsesTransientClientAndClosesCleanly(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		if r.Header.Get("Range") != "bytes=0-0" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Range", "bytes 0-0/2097152")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("X"))
	}))
	defer proxySrv.Close()

	req, err := http.NewRequest(http.MethodGet, "http://example.invalid/Holdexar.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-0")
	ch := probeChannel{
		Channel: Channel{Proxy: proxySrv.URL, Label: "test-proxy"},
		URL:     "http://example.invalid/Holdexar.zip",
	}
	resp, cleanup, err := doProbe(context.Background(), ch, req)
	if err != nil {
		t.Fatalf("doProbe via proxy failed: %v", err)
	}
	res := probeWithResponse(resp, nil, ch, 2097152, time.Now())
	if cleanup != nil {
		cleanup()
	}
	if proxyHits.Load() != 1 || res.status != http.StatusPartialContent || res.total != 2097152 || res.bogus {
		t.Fatalf("unexpected probe result: hits=%d res=%+v", proxyHits.Load(), res)
	}
}
