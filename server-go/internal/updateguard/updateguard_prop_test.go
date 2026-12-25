package updateguard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/config"
)

func TestPropertyRestoreLockMarkerAllowancesAndMiddlewareProtection(t *testing.T) {
	dir := t.TempDir()
	lockPath := MarkerPath(dir)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv(config.EnvPrefix+"UPDATE_ATTEMPT_ID", "")
	t.Setenv(config.EnvPrefix+"INSTALL_ROOT", "")
	t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "")

	// No marker -> passes cleanly.
	if tok, err := validateStartup(dir); err != nil || tok != "" {
		t.Fatalf("expected clean pass with no marker, got tok=%q err=%v", tok, err)
	}

	// purpose=restore and purpose=maintenance without UPDATE_ATTEMPT_ID must NOT deadlock startup.
	for _, purpose := range []string{"restore", "maintenance"} {
		raw, _ := json.Marshal(map[string]any{"purpose": purpose})
		if err := os.WriteFile(lockPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if tok, err := validateStartup(dir); err != nil || tok != "" {
			t.Fatalf("purpose=%q without UPDATE_ATTEMPT_ID should pass to migration prepare, got tok=%q err=%v", purpose, tok, err)
		}
	}

	// purpose=update without UPDATE_ATTEMPT_ID must fail closed with ErrProtected.
	rawUpdate, _ := json.Marshal(map[string]any{"purpose": "update"})
	if err := os.WriteFile(lockPath, rawUpdate, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := validateStartup(dir); err != ErrProtected {
		t.Fatalf("purpose=update without env must return ErrProtected, got %v", err)
	}

	// Unknown purpose or corrupt JSON must fail closed.
	for _, bad := range []string{`{"purpose":"evil"}`, `{not json`, `[]`} {
		if err := os.WriteFile(lockPath, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := validateStartup(dir); err == nil {
			t.Fatalf("corrupt/unknown marker %q must fail closed", bad)
		}
	}

	// Middleware property: when active, mutating /api/* (except update-ready) return 503,
	// while GET/HEAD/OPTIONS and /api/v1/system/update-ready pass through.
	ClearProtection()
	defer ClearProtection()
	current.protected.Store(true)

	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/api/v1/games", http.StatusOK},
		{http.MethodHead, "/api/v1/health", http.StatusOK},
		{http.MethodOptions, "/api/v1/settings", http.StatusOK},
		{http.MethodPost, "/api/v1/system/update-ready", http.StatusOK},
		{http.MethodPost, "/api/v1/settings", http.StatusServiceUnavailable},
		{http.MethodPut, "/api/v1/alerts/1", http.StatusServiceUnavailable},
		{http.MethodDelete, "/api/v1/proxies/1", http.StatusServiceUnavailable},
		{http.MethodPatch, "/api/v1/pilot/config", http.StatusServiceUnavailable},
		{http.MethodPost, "/non-api/submit", http.StatusOK},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("Middleware(%s %s) = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}
