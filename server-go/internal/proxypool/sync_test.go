package proxypool

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func newSyncer(t *testing.T, db *sql.DB, gate *store.WriteGate, dataDir string, fetch func(url string) (*FetchResult, error)) (*Syncer, *concurrencyProbe) {
	t.Helper()
	probe := &concurrencyProbe{}
	s := &Syncer{
		DB: db, Gate: gate, DataDir: dataDir,
		Channels: []Channel{{Name: ChannelDirect, EgressID: ChannelDirect}},
		Now: func() time.Time {
			return time.Date(2026, 10, 31, 12, 0, 0, 0, time.Local)
		},
		Fetch: func(ctx context.Context, url string, channels []Channel, opts FetchOptions) (*FetchResult, error) {
			return probe.enter(func() (*FetchResult, error) { return fetch(url) })
		},
	}
	return s, probe
}

type concurrencyProbe struct {
	mu      sync.Mutex
	current int
	peak    int
}

func (p *concurrencyProbe) enter(fn func() (*FetchResult, error)) (*FetchResult, error) {
	p.mu.Lock()
	p.current++
	if p.current > p.peak {
		p.peak = p.current
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.current--
		p.mu.Unlock()
	}()
	return fn()
}

func stubResult(url string) *FetchResult {
	raw := []byte(validSubscriptionBody)
	return &FetchResult{
		Raw: raw, HTTPStatus: 200, ContentType: "text/yaml",
		Channel: ChannelDirect, Fmt: FormatYAML,
		EgressID: ChannelDirect, DurationMS: 100,
		Attempts: []FetchAttempt{{Channel: ChannelDirect, OK: true, Fmt: FormatYAML, Stage: "complete", EgressID: ChannelDirect}},
	}
}

func addSubscription(t *testing.T, db *sql.DB, dataDir, url string) int64 {
	t.Helper()
	sealed, err := SealURL(dataDir, url)
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(`INSERT INTO proxy_subscriptions (url) VALUES (?)`, sealed)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestSyncAppliesSubscription(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	ctx := context.Background()
	subID := addSubscription(t, db, dataDir, "https://sub.example.com/a")
	s, probe := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		return stubResult(url), nil
	})
	res, err := s.SyncSubscriptions(ctx)
	if err != nil {
		t.Fatalf("同步失败：%v", err)
	}
	if probe.peak > MaxConcurrentSubscriptionFetches {
		t.Fatalf("跨订阅并发峰值 %d 超上限", probe.peak)
	}
	if len(res.Failures) != 0 || res.NodeCount[subID] != 1 {
		t.Fatalf("同步账目不符：%+v", res)
	}
	var nodeCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM proxy_nodes`).Scan(&nodeCount); err != nil {
		t.Fatal(err)
	}
	if nodeCount != 1 {
		t.Fatalf("Registry 应有 1 节点，got %d", nodeCount)
	}
	var status, rawPath string
	var nodeCountSnap int
	if err := db.QueryRow(
		`SELECT status, raw_path, node_count FROM subscription_snapshots WHERE subscription_id = ?`,
		subID).Scan(&status, &rawPath, &nodeCountSnap); err != nil {
		t.Fatal(err)
	}
	if status != "OK" || nodeCountSnap != 1 {
		t.Fatalf("快照行不符：status=%s nodes=%d", status, nodeCountSnap)
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatalf("原始字节应落盘：%v", err)
	}
	if string(raw) != validSubscriptionBody {
		t.Fatalf("落盘字节应与下载内容一致")
	}
	var fetchStatus string
	var lastError sql.NullString
	if err := db.QueryRow(
		`SELECT last_fetch_status, last_error FROM proxy_subscriptions WHERE id = ?`,
		subID).Scan(&fetchStatus, &lastError); err != nil {
		t.Fatal(err)
	}
	if fetchStatus != "OK" || lastError.Valid {
		t.Fatalf("订阅行应记 OK：%s %v", fetchStatus, lastError)
	}
}

func TestSyncFailureKeepsLastGoodSnapshot(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	ctx := context.Background()
	subID := addSubscription(t, db, dataDir, "https://sub.example.com/a")
	calls := 0
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		calls++
		if calls == 1 {
			return stubResult(url), nil
		}
		return nil, &FetchFailedError{
			URL: url,
			Attempts: []FetchAttempt{
				{Channel: ChannelDirect, Fmt: FormatUnknown, Error: "request_timeout", Stage: "timeout"},
			},
			DurationMS: 24000,
		}
	})
	if _, err := s.SyncSubscriptions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncSubscriptions(ctx); err != nil {
		t.Fatal(err)
	}
	var okCount int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM subscription_snapshots WHERE subscription_id = ? AND status = 'OK'`,
		subID).Scan(&okCount); err != nil {
		t.Fatal(err)
	}
	if okCount != 1 {
		t.Fatalf("失败不得新增 OK 快照行，got %d", okCount)
	}
	var failedCount int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM subscription_snapshots WHERE subscription_id = ? AND status = 'FAILED'`,
		subID).Scan(&failedCount); err != nil {
		t.Fatal(err)
	}
	if failedCount != 1 {
		t.Fatalf("失败应留痕 1 行，got %d", failedCount)
	}
	var lastError string
	if err := db.QueryRow(`SELECT last_error FROM proxy_subscriptions WHERE id = ?`, subID).Scan(&lastError); err != nil {
		t.Fatal(err)
	}
	if lastError == "" {
		t.Fatal("订阅行应带失败原因")
	}
	var nodeCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM proxy_nodes`).Scan(&nodeCount); err != nil {
		t.Fatal(err)
	}
	if nodeCount != 1 {
		t.Fatalf("失败轮不得改 Registry，节点数 %d", nodeCount)
	}
}

func TestSyncURLChangedGuard(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	ctx := context.Background()
	subID := addSubscription(t, db, dataDir, "https://sub.example.com/a")
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		sealed, err := SealURL(dataDir, "https://sub.example.com/ROTATED")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE proxy_subscriptions SET url = ? WHERE id = ?`, sealed, subID); err != nil {
			t.Fatal(err)
		}
		return stubResult(url), nil
	})
	res, err := s.SyncSubscriptions(ctx)
	if err != nil {
		t.Fatalf("编排不得因 URL 变化整体失败：%v", err)
	}
	if res.Failures[subID] != messageURLChanged {
		t.Fatalf("应按 URL 变化记账：%v", res.Failures)
	}
	var okCount int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM subscription_snapshots WHERE status = 'OK'`).Scan(&okCount); err != nil {
		t.Fatal(err)
	}
	if okCount != 0 {
		t.Fatalf("换址结果不得落 OK 快照，got %d", okCount)
	}
}

func TestSyncFailedDownloadAfterURLChangeLeavesNewSubscriptionUntouched(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	oldURL := "https://sub.example.com/old"
	subID := addSubscription(t, db, dataDir, oldURL)
	replacement, err := SealURL(dataDir, "https://sub.example.com/new")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		if _, err := db.Exec(`UPDATE proxy_subscriptions SET url = ? WHERE id = ?`, replacement, subID); err != nil {
			return nil, err
		}
		return nil, &FetchFailedError{URL: url}
	})
	res, err := s.SyncSubscriptions(context.Background())
	if err != nil || res.Failures[subID] != messageURLChanged {
		t.Fatalf("obsolete failed download: result=%+v, err=%v", res, err)
	}
	var status sql.NullString
	if err := db.QueryRow(`SELECT last_fetch_status FROM proxy_subscriptions WHERE id = ?`, subID).Scan(&status); err != nil || status.Valid {
		t.Fatalf("new URL status = %v, err=%v", status, err)
	}
	var snapshots int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subscription_snapshots WHERE subscription_id = ?`, subID).Scan(&snapshots); err != nil || snapshots != 0 {
		t.Fatalf("obsolete download produced %d snapshots, err=%v", snapshots, err)
	}
}

func newSubscriptionSyncDB(t *testing.T) (*sql.DB, *store.WriteGate, string) {
	t.Helper()
	return newOrchestrateDB(t)
}

func TestSyncTrafficProjectionChangesPoolEligibility(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	const url = "https://sub.example.com/traffic"
	subID := addSubscription(t, db, dataDir, url)
	if _, err := db.Exec(`UPDATE proxy_subscriptions SET admission_status = 'ACTIVE',
		last_stats = '{"alive": 4}', deprecated = 1, deprecated_at = '2026-10-31 01:00:00', deprecated_reason = '旧资源已到期'
		WHERE id = ?`, subID); err != nil {
		t.Fatal(err)
	}
	header := "upload=2; download=8; total=10"
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		result := stubResult(url)
		result.Userinfo = header
		return result, nil
	})
	ctx := context.Background()
	for _, step := range []struct {
		header string
		stored string
		count  int
	}{
		{header, header, 0},
		{"", header, 0},
		{"upload=2; download=8; total=100", "upload=2; download=8; total=100", 1},
	} {
		header = step.header
		res, err := s.SyncSubscriptions(ctx)
		if err != nil || res.NodeCount[subID] != 1 {
			t.Fatalf("sync: result=%+v, err=%v", res, err)
		}
		var alive int
		var stored sql.NullString
		if err := db.QueryRow(`SELECT json_extract(last_stats, '$.alive'), json_extract(last_stats, '$.traffic')
			FROM proxy_subscriptions WHERE id = ?`, subID).Scan(&alive, &stored); err != nil || alive != 4 || stored.String != step.stored {
			t.Fatalf("traffic projection: alive=%d, traffic=%v, err=%v", alive, stored, err)
		}
		eligible, err := eligibleNodes(ctx, db, s.Now())
		if err != nil || len(eligible) != step.count {
			t.Fatalf("eligible nodes = %d, want %d, err=%v", len(eligible), step.count, err)
		}
	}
	var deprecated bool
	var at, reason sql.NullString
	if err := db.QueryRow(`SELECT deprecated, CAST(deprecated_at AS TEXT), deprecated_reason FROM proxy_subscriptions WHERE id = ?`, subID).
		Scan(&deprecated, &at, &reason); err != nil || deprecated || at.Valid || reason.Valid {
		t.Fatalf("renewed resources still marked deprecated: %v %v %v, err=%v", deprecated, at, reason, err)
	}
}

func TestSyncPreservesUserTitleAndAdoptsMatchingLegacyProviderTitle(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	const url = "https://sub.example.com/title"
	id := addSubscription(t, db, dataDir, url)
	if _, err := db.Exec(`UPDATE proxy_subscriptions SET label='Old provider title' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	title := "Old provider title"
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		result := stubResult(url)
		result.ProfileTitle = title
		return result, nil
	})
	verify := func(want, source string) {
		t.Helper()
		result, err := s.SyncOne(context.Background(), id)
		if err != nil || len(result.Failures) != 0 {
			t.Fatalf("sync: result=%+v err=%v", result, err)
		}
		var label, labelSource string
		err = db.QueryRow(`SELECT label,json_extract(last_stats,'$.labelSource') FROM proxy_subscriptions WHERE id=?`, id).Scan(&label, &labelSource)
		if err != nil || label != want || labelSource != source {
			t.Fatalf("label %q source %q err %v", label, labelSource, err)
		}
	}
	verify("Old provider title", "panel")
	title = "Renamed provider"
	verify("Renamed provider", "panel")
	if _, err := db.Exec(`UPDATE proxy_subscriptions SET label='User title',
		last_stats=json_set(last_stats,'$.labelSource','user') WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	verify("User title", "user")
}

func TestSyncSnapshotRestoreRoundTrip(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	ctx := context.Background()
	subID := addSubscription(t, db, dataDir, "https://sub.example.com/a")
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		return stubResult(url), nil
	})
	if _, err := s.SyncSubscriptions(ctx); err != nil {
		t.Fatal(err)
	}
	err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		snap, err := RestoreLatestSnapshot(ctx, conn, dataDir, subID, "https://sub.example.com/a")
		if err != nil {
			return err
		}
		if snap == nil {
			t.Fatal("应恢复出快照")
		}
		if snap.URL != "https://sub.example.com/a" || snap.NodeCount != 1 || len(snap.Nodes) != 1 {
			t.Fatalf("恢复元数据不符：%+v", snap)
		}
		if snap.Nodes[0]["name"] != "测试节点" {
			t.Fatalf("恢复节点不符：%v", snap.Nodes[0])
		}
		if len(snap.Attempts) != 1 || !snap.Attempts[0].OK {
			t.Fatalf("恢复尝试留痕不符：%+v", snap.Attempts)
		}
		none, err := RestoreLatestSnapshot(ctx, conn, dataDir, subID, "https://other.example.com/x")
		if err != nil || none != nil {
			t.Fatalf("异 URL 查询应返回空：%v %v", none, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("恢复链失败：%v", err)
	}
}

func TestSyncDeletedSubscriptionDuringFetch(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	ctx := context.Background()
	subID := addSubscription(t, db, dataDir, "https://sub.example.com/a")
	s, _ := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		if _, err := db.Exec(`DELETE FROM proxy_subscriptions WHERE id = ?`, subID); err != nil {
			t.Fatal(err)
		}
		return stubResult(url), nil
	})
	res, err := s.SyncSubscriptions(ctx)
	if err != nil {
		t.Fatalf("编排不得整体失败：%v", err)
	}
	if res.Failures[subID] != "订阅在刷新期间已删除，本次结果未应用" {
		t.Fatalf("删除订阅应记账：%v", res.Failures)
	}
}

func TestUnreadableURLPath(t *testing.T) {
	db, gate, dataDir := newSubscriptionSyncDB(t)
	ctx := context.Background()
	res, err := db.Exec(`INSERT INTO proxy_subscriptions (url) VALUES (?)`, "enc1:not-a-real-token")
	if err != nil {
		t.Fatal(err)
	}
	subID, _ := res.LastInsertId()
	s, probe := newSyncer(t, db, gate, dataDir, func(url string) (*FetchResult, error) {
		t.Fatal("解不开的链接不得发起下载")
		return nil, nil
	})
	if _, err := s.SyncSubscriptions(ctx); err != nil {
		t.Fatal(err)
	}
	if probe.peak != 0 {
		t.Fatal("不可读链接不应进入下载段")
	}
	var lastError string
	if err := db.QueryRow(`SELECT last_error FROM proxy_subscriptions WHERE id = ?`, subID).Scan(&lastError); err != nil {
		t.Fatal(err)
	}
	if lastError != UnreadableMessage {
		t.Fatalf("应记用户语言提示：%q", lastError)
	}
}

func TestSyncRawOrphanOnRollbackKeepsFileIdempotent(t *testing.T) {
	dataDir := t.TempDir()
	path, err := writeRaw(dataDir, 3, "abc", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	path2, err := writeRaw(dataDir, 3, "abc", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if path != path2 {
		t.Fatalf("同内容应同路径：%s vs %s", path, path2)
	}
	if filepath.Base(path) != "abc.bin" {
		t.Fatalf("内容寻址命名不符：%s", path)
	}
}

func TestSyncerInstanceIsolationAndSerialization(t *testing.T) {
	ctx := context.Background()

	db1, gate1, dir1 := newSubscriptionSyncDB(t)
	addSubscription(t, db1, dir1, "https://sub.example.com/one")
	entered1 := make(chan struct{})
	release1 := make(chan struct{})
	var calls1 atomic.Int32
	var inFlight1 atomic.Int32
	var peak1 atomic.Int32
	s1, _ := newSyncer(t, db1, gate1, dir1, func(url string) (*FetchResult, error) {
		cur := inFlight1.Add(1)
		for {
			prev := peak1.Load()
			if cur <= prev || peak1.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight1.Add(-1)
		if calls1.Add(1) == 1 {
			close(entered1)
			<-release1
		}
		return stubResult(url), nil
	})

	db2, gate2, dir2 := newSubscriptionSyncDB(t)
	sub2 := addSubscription(t, db2, dir2, "https://sub.example.com/two")
	s2, _ := newSyncer(t, db2, gate2, dir2, func(url string) (*FetchResult, error) {
		return stubResult(url), nil
	})

	errCh1 := make(chan error, 1)
	go func() {
		_, err := s1.SyncSubscriptions(ctx)
		errCh1 <- err
	}()
	<-entered1

	done2 := make(chan error, 1)
	go func() {
		res, err := s2.SyncSubscriptions(ctx)
		if err == nil && res.NodeCount[sub2] != 1 {
			err = errors.New("unexpected node count on s2")
		}
		done2 <- err
	}()
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("distinct Syncer instance failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(release1)
		t.Fatal("distinct Syncer instance blocked on global slot while s1 was syncing")
	}

	secondDone := make(chan error, 1)
	go func() {
		_, err := s1.SyncSubscriptions(ctx)
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		close(release1)
		t.Fatalf("same Syncer instance should serialize concurrent syncs, returned early: %v", err)
	case <-time.After(80 * time.Millisecond):
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s1.SyncSubscriptions(cancelCtx); !errors.Is(err, context.Canceled) {
		close(release1)
		t.Fatalf("expected context.Canceled while slot held, got %v", err)
	}

	close(release1)
	if err := <-errCh1; err != nil {
		t.Fatalf("s1 first sync failed: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("s1 second sync failed: %v", err)
	}
	if peak1.Load() != 1 {
		t.Fatalf("same Syncer instance concurrency peak=%d, want 1", peak1.Load())
	}
}
