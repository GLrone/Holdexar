package systemx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNASSummarySnapshot(t *testing.T) {
	db, _, mux := diagFixture(t, true)
	if _, err := db.Exec(`
		CREATE TABLE notification_candidates (id INTEGER PRIMARY KEY, status TEXT, delivered_at DATETIME, updated_at DATETIME);
		CREATE TABLE crawl_jobs (id INTEGER PRIMARY KEY, kind TEXT, status TEXT, started_at DATETIME, finished_at DATETIME, error TEXT);
		INSERT INTO crawl_jobs (id, kind, status, started_at, finished_at, error) VALUES (1, 'manual', 'completed', '2026-11-26 09:00:00', '2026-11-26 09:02:00', '');
	`); err != nil {
		t.Fatal(err)
	}
	dataDir := resolveMainDBPath(t.Context(), db)
	backupDir := filepath.Join(filepath.Dir(dataDir), "backups")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "test.db.gz"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := diagDo(mux, "GET", "/api/v1/system/nas-summary")
	if rec.Code != 200 {
		t.Fatalf("nas-summary status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	dbSec := body["database"].(map[string]any)
	if dbSec["ok"] != true || dbSec["sizeBytes"].(float64) <= 0 {
		t.Fatalf("database section 异常: %v", dbSec)
	}
	storageSec := body["storage"].(map[string]any)
	if storageSec["backupCount"].(float64) != 1 || storageSec["backupBytes"].(float64) != 5 {
		t.Fatalf("storage backup section 异常: %v", storageSec)
	}
	acts := body["recentActivities"].([]any)
	if len(acts) != 1 {
		t.Fatalf("recentActivities 应为 1: %v", acts)
	}
}
