package jobrun

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func lifecycleRecorder(t *testing.T, log func(string, ...any)) *Recorder {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(db, path)
	t.Cleanup(gate.Close)
	return New(db, gate, time.Now, log)
}

func TestRunDoesNotExecuteWithoutStartRecord(t *testing.T) {
	r := lifecycleRecorder(t, t.Logf)
	if err := r.Gate.PauseWrites(context.Background()); err != nil {
		t.Fatal(err)
	}
	called := false
	_, err := r.Run(context.Background(), "probe", func() (map[string]any, error) {
		called = true
		return nil, nil
	})
	if called || !errors.Is(err, store.ErrWritesPaused) {
		t.Fatalf("body called=%v error=%v, want no execution and write failure", called, err)
	}
}

func TestRunReturnsSettlementErrorWithoutSuccessLog(t *testing.T) {
	var successLog bool
	r := lifecycleRecorder(t, func(format string, args ...any) {
		if strings.Contains(format, "自动任务已结束") {
			successLog = true
		}
	})
	bodyErr := errors.New("body failure")
	_, err := r.Run(context.Background(), "probe", func() (map[string]any, error) {
		if err := r.Gate.PauseWrites(context.Background()); err != nil {
			t.Fatal(err)
		}
		return nil, bodyErr
	})
	if !errors.Is(err, store.ErrWritesPaused) || !errors.Is(err, bodyErr) || successLog {
		t.Fatalf("settlement error=%v success log=%v", err, successLog)
	}
	var status string
	if err := r.DB.QueryRow("SELECT status FROM agent_runs").Scan(&status); err != nil || status != "running" {
		t.Fatalf("uncommitted terminal state=%s err=%v", status, err)
	}
}

func TestRunSettlesAfterLongWriterReleases(t *testing.T) {
	r := lifecycleRecorder(t, t.Logf)
	var released <-chan struct{}
	_, err := r.Run(context.Background(), "probe", func() (map[string]any, error) {
		lease, err := r.Gate.Acquire(context.Background(), store.PriorityBackground)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		released = done
		go func() {
			defer close(done)
			timer := time.NewTimer(5200 * time.Millisecond)
			defer timer.Stop()
			<-timer.C
			lease.Done()
		}()
		return map[string]any{"count": 1}, nil
	})
	<-released
	if err != nil {
		t.Fatal(err)
	}
	var status string
	var finished int
	if err := r.DB.QueryRow("SELECT status FROM agent_runs").Scan(&status); err != nil || status != "done" {
		t.Fatalf("settled status=%s err=%v", status, err)
	}
	if err := r.DB.QueryRow("SELECT count(*) FROM agent_events WHERE event_type='run.finished'").Scan(&finished); err != nil || finished != 1 {
		t.Fatalf("terminal events=%d err=%v", finished, err)
	}
}
