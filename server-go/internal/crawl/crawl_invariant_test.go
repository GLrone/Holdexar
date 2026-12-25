package crawl

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func TestInvariant_RecoverPendingStagesReusesOrphanRunningJob(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "crawl_invariant.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	wdb, err := store.OpenWrite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer wdb.Close()
	gate := store.NewWriteGate(wdb, dbPath)
	defer gate.Close()

	// Simulate crash mid-stage between crawl_jobs insert and saveSpecs().
	if _, err := db.Exec(`INSERT INTO price_cycles(id,kind,status,scope,started_at,specs_json,batches_expected,batches_done)
		VALUES(1,'scheduled','running','pool','2026-06-01 10:00:00.000000','[{"scope":"pool","resolved_appids":[101,102],"resolved_regions":["cn"]}]',2,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO crawl_jobs(id,kind,status,mode,regions_json,stats_json,started_at,cycle_id)
		VALUES(1,'scheduled','running','app','["cn"]','{"targets":{"appids":[101,102],"regions":["CN"]},"targetStartedAt":"2026-06-01T10:00:00.000000"}','2026-06-01 10:00:01.000000',1)`); err != nil {
		t.Fatal(err)
	}

	rt := New(db, gate, nil, Options{
		Now: func() time.Time { return time.Date(2026, 6, 1, 10, 5, 0, 0, beijing) },
	})
	if err := rt.Recover(ctx); err != nil {
		t.Fatalf("Recover failed: %v", err)
	}

	var jobCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM crawl_jobs WHERE cycle_id=1`).Scan(&jobCount); err != nil {
		t.Fatal(err)
	}
	if jobCount != 1 {
		t.Fatalf("expected exactly 1 linked crawl_jobs row for cycle_id=1, got %d", jobCount)
	}
	var specsJSON string
	if err := db.QueryRow(`SELECT specs_json FROM price_cycles WHERE id=1`).Scan(&specsJSON); err != nil {
		t.Fatal(err)
	}
	if specsJSON == "" || !containsStr(specsJSON, `"jobId":1`) || !containsStr(specsJSON, `"state":"recovering"`) {
		t.Fatalf("expected cycle 1 specs_json linked to jobId=1 recovering, got %s", specsJSON)
	}
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
