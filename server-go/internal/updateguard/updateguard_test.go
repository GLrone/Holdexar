package updateguard

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"holdexar/server-go/internal/config"
)

func resetGuardState(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		current.protected.Store(false)
		current.pageReady.Store(false)
		current.attemptID.Store("")
		current.token.Store("")
		current.dataDirPath.Store("")
	})
	current.protected.Store(false)
	current.pageReady.Store(false)
	current.attemptID.Store("")
	current.token.Store("")
	current.dataDirPath.Store("")
}

func clearUpdateEnv(t *testing.T) {
	t.Helper()
	t.Setenv(config.EnvPrefix+"UPDATE_ATTEMPT_ID", "")
	t.Setenv(config.EnvPrefix+"INSTALL_ROOT", "")
	t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "")
}

func writeGuardJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestHandleUpdateReadyValidationAndStateTransitions(t *testing.T) {
	resetGuardState(t)

	cases := []struct {
		name       string
		body       string
		nilBody    bool
		active     bool
		attemptID  string
		wantStatus int
		wantDetail string
		wantReady  bool
	}{
		{name: "nil body", nilBody: true, wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "empty body", body: "", wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "invalid json", body: "{", wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "json null", body: "null", wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "json array", body: `["a"]`, wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "json string", body: `"att-1"`, wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "trailing json", body: `{"attemptId":"att-1"} {}`, wantStatus: http.StatusBadRequest, wantDetail: "请求体无效"},
		{name: "inactive guard", body: `{"attemptId":"att-1"}`, active: false, wantStatus: http.StatusConflict, wantDetail: "当前不在更新验收期间"},
		{name: "missing attemptId when active", body: `{}`, active: true, attemptID: "att-1", wantStatus: http.StatusConflict, wantDetail: "当前不在更新验收期间"},
		{name: "mismatched attemptId", body: `{"attemptId":"wrong"}`, active: true, attemptID: "att-1", wantStatus: http.StatusConflict, wantDetail: "当前不在更新验收期间"},
		{name: "matching attemptId", body: `{"attemptId":"att-1"}`, active: true, attemptID: "att-1", wantStatus: http.StatusOK, wantReady: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current.protected.Store(tc.active)
			current.attemptID.Store(tc.attemptID)
			current.pageReady.Store(false)

			var req *http.Request
			if tc.nilBody {
				req = httptest.NewRequest(http.MethodPost, "/api/v1/system/update-ready", nil)
				req.Body = nil
			} else {
				req = httptest.NewRequest(http.MethodPost, "/api/v1/system/update-ready", strings.NewReader(tc.body))
			}
			req.RemoteAddr = "127.0.0.1:1234"
			rec := httptest.NewRecorder()
			HandleUpdateReady(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var payload map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if tc.wantDetail != "" && payload["detail"] != tc.wantDetail {
				t.Fatalf("detail = %v, want %q", payload["detail"], tc.wantDetail)
			}
			if tc.wantReady {
				if payload["ready"] != true || !PageReady() {
					t.Fatalf("expected page ready, payload=%v pageReady=%v", payload, PageReady())
				}
			} else if PageReady() {
				t.Fatalf("expected PageReady() == false")
			}
		})
	}

	t.Run("non-loopback rejected with 403", func(t *testing.T) {
		current.protected.Store(true)
		current.attemptID.Store("att-1")
		current.pageReady.Store(false)
		for _, remote := range []string{"192.168.1.25:51234", "192.0.2.1:1234", ""} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/system/update-ready", strings.NewReader(`{"attemptId":"att-1"}`))
			req.RemoteAddr = remote
			rec := httptest.NewRecorder()
			HandleUpdateReady(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("remote=%q status = %d, want 403, body = %s", remote, rec.Code, rec.Body.String())
			}
			if PageReady() {
				t.Fatalf("remote=%q must not flip PageReady()", remote)
			}
		}
	})
}

func TestMiddlewareBlocksWritesWhileActive(t *testing.T) {
	resetGuardState(t)

	nextCalled := 0
	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled++
		w.WriteHeader(http.StatusNoContent)
	}))

	current.protected.Store(true)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/health"},
		{http.MethodHead, "/api/v1/health"},
		{http.MethodOptions, "/api/v1/settings"},
		{http.MethodPost, "/api/v1/system/update-ready"},
		{http.MethodPost, "/non-api/action"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("%s %s code = %d, want 204", tc.method, tc.path, rec.Code)
		}
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/v1/settings", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s /api/v1/settings code = %d, want 503", method, rec.Code)
		}
	}

	ClearProtection()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("after ClearProtection code = %d, want 204", rec.Code)
	}
	if nextCalled != 6 {
		t.Fatalf("nextCalled = %d, want 6", nextCalled)
	}
}

func TestActivateNormalAndProtectedLifecycle(t *testing.T) {
	resetGuardState(t)
	clearUpdateEnv(t)

	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tok, err := Activate(dataDir)
	if err != nil || tok != "" || Active() {
		t.Fatalf("clean Activate = (%q, %v), Active=%v", tok, err, Active())
	}

	installRoot := filepath.Join(t.TempDir(), "root")
	writeGuardJSON(t, MarkerPath(dataDir), map[string]any{
		"purpose":     "update",
		"attemptId":   "att-1",
		"token":       "tok-1",
		"installRoot": filepath.Clean(installRoot),
		"dataDir":     filepath.Clean(dataDir),
		"pid":         os.Getpid(),
	})
	if _, err := Activate(dataDir); err == nil {
		t.Fatalf("expected error when env vars missing with update marker")
	}

	writeGuardJSON(t, filepath.Join(installRoot, "state", "transaction.json"), map[string]any{
		"attemptId":                     "att-1",
		"dataToken":                     "tok-1",
		"dataDir":                       filepath.Clean(dataDir),
		"dataDbPath":                    filepath.Join(dataDir, "holdexar.db"),
		"dataPrepared":                  true,
		"dataAccepted":                  false,
		"dataRecoveryPhase":             "prepared",
		"dataProbeRegistrationRequired": true,
		"launchPending":                 false,
		"children": []any{
			map[string]any{"pid": os.Getpid(), "stopped": false},
		},
	})
	t.Setenv(config.EnvPrefix+"UPDATE_ATTEMPT_ID", "att-1")
	t.Setenv(config.EnvPrefix+"INSTALL_ROOT", installRoot)
	t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "tok-1")

	tok, err = Activate(dataDir)
	if err != nil {
		t.Fatalf("valid Activate failed: %v", err)
	}
	if tok != "tok-1" || !Active() || AttemptID() != "att-1" || Token() != "tok-1" || DataDir() != filepath.Clean(dataDir) {
		t.Fatalf("unexpected state tok=%q active=%v attempt=%q token=%q dataDir=%q",
			tok, Active(), AttemptID(), Token(), DataDir())
	}

	resetGuardState(t)
	t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "wrong-tok")
	if _, err := Activate(dataDir); err == nil {
		t.Fatalf("expected error on token mismatch")
	}
}

func TestActivateRestoreMaintenanceAndFailClosedCases(t *testing.T) {
	t.Run("restore and maintenance markers without UPDATE_ATTEMPT_ID pass to migration", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			marker map[string]any
		}{
			{
				name:   "restore_restored",
				marker: map[string]any{"purpose": "restore", "phase": "restored", "pid": os.Getpid()},
			},
			{
				name:   "restore_replacing",
				marker: map[string]any{"purpose": "restore", "phase": "replacing", "pid": os.Getpid()},
			},
			{
				name:   "maintenance",
				marker: map[string]any{"purpose": "maintenance", "pid": os.Getpid()},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				resetGuardState(t)
				clearUpdateEnv(t)
				dataDir := filepath.Join(t.TempDir(), "data")
				writeGuardJSON(t, MarkerPath(dataDir), tc.marker)

				tok, err := Activate(dataDir)
				if err != nil || tok != "" || Active() {
					t.Fatalf("Activate = (%q, %v), Active=%v, want (\"\", nil), Active=false", tok, err, Active())
				}
				if _, statErr := os.Stat(MarkerPath(dataDir)); statErr != nil {
					t.Fatalf("marker should remain for migration stage: %v", statErr)
				}
			})
		}
	})

	t.Run("update marker without env vars returns ErrProtected", func(t *testing.T) {
		resetGuardState(t)
		clearUpdateEnv(t)
		dataDir := filepath.Join(t.TempDir(), "data")
		writeGuardJSON(t, MarkerPath(dataDir), map[string]any{
			"purpose": "update",
			"pid":     os.Getpid(),
		})
		if tok, err := Activate(dataDir); !errors.Is(err, ErrProtected) || tok != "" || Active() {
			t.Fatalf("Activate = (%q, %v), Active=%v, want ErrProtected", tok, err, Active())
		}
	})

	t.Run("restore marker with UPDATE_ATTEMPT_ID fails closed", func(t *testing.T) {
		for _, withAllEnv := range []bool{false, true} {
			resetGuardState(t)
			clearUpdateEnv(t)
			dataDir := filepath.Join(t.TempDir(), "data")
			writeGuardJSON(t, MarkerPath(dataDir), map[string]any{
				"purpose": "restore",
				"phase":   "restored",
				"pid":     os.Getpid(),
			})
			t.Setenv(config.EnvPrefix+"UPDATE_ATTEMPT_ID", "att-mismatch")
			if withAllEnv {
				t.Setenv(config.EnvPrefix+"INSTALL_ROOT", t.TempDir())
				t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "tok-mismatch")
			}
			if tok, err := Activate(dataDir); err == nil || tok != "" || Active() {
				t.Fatalf("withAllEnv=%v Activate = (%q, %v), Active=%v, want error", withAllEnv, tok, err, Active())
			}
		}
	})

	t.Run("corrupt or invalid JSON marker fails closed", func(t *testing.T) {
		for _, raw := range []string{"", "{broken", "null", "[]", "{}", `{"purpose":"unknown"}`} {
			resetGuardState(t)
			clearUpdateEnv(t)
			dataDir := filepath.Join(t.TempDir(), "data")
			lockPath := MarkerPath(dataDir)
			if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(lockPath, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if tok, err := Activate(dataDir); err == nil || tok != "" || Active() {
				t.Fatalf("raw=%q Activate = (%q, %v), Active=%v, want error", raw, tok, err, Active())
			}
		}
	})

	t.Run("non-regular directory marker fails closed", func(t *testing.T) {
		resetGuardState(t)
		clearUpdateEnv(t)
		dataDir := filepath.Join(t.TempDir(), "data")
		if err := os.MkdirAll(MarkerPath(dataDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if tok, err := Activate(dataDir); err == nil || tok != "" || Active() {
			t.Fatalf("directory marker Activate = (%q, %v), Active=%v, want error", tok, err, Active())
		}
	})

	t.Run("junction reparse point marker fails closed", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Windows junction only")
		}
		resetGuardState(t)
		clearUpdateEnv(t)
		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		lockPath := MarkerPath(dataDir)
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		targetDir := filepath.Join(root, "target-dir")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", lockPath, targetDir).CombinedOutput(); err != nil {
			t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
		}
		if tok, err := Activate(dataDir); err == nil || tok != "" || Active() {
			t.Fatalf("junction marker Activate = (%q, %v), Active=%v, want error", tok, err, Active())
		}
	})

	t.Run("symlink marker fails closed", func(t *testing.T) {
		resetGuardState(t)
		clearUpdateEnv(t)
		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		lockPath := MarkerPath(dataDir)
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, "target.json")
		if err := os.WriteFile(target, []byte(`{"purpose":"restore","phase":"restored"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, lockPath); err != nil {
			t.Skipf("os.Symlink unavailable: %v", err)
		}
		if tok, err := Activate(dataDir); err == nil || tok != "" || Active() {
			t.Fatalf("symlink marker Activate = (%q, %v), Active=%v, want error", tok, err, Active())
		}
	})
}

func TestProcessAlive(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Fatalf("expected current PID %d to be alive", os.Getpid())
	}
	if processAlive(0) {
		t.Fatalf("expected PID 0 not alive")
	}
}
