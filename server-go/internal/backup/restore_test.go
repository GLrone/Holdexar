package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/config"
	"holdexar/server-go/internal/migration"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/updateguard"
)

func restoreFixture(t *testing.T) (*Service, *sql.DB, string) {
	t.Helper()
	t.Cleanup(occupancy.EndMaintenance)
	dir := t.TempDir()
	path := filepath.Join(dir, "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag,
			diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES(620, 'Portal 2', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(db, path)
	s := New(db, path, time.Now, gate)
	t.Cleanup(func() { db.Close() })
	return s, db, path
}

func TestRestoreRestoresCommittedStateAndRequestsRestart(t *testing.T) {
	s, db, path := restoreFixture(t)
	created, err := s.Create(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag,
			diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES(440, 'HL2', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	result, err := s.Restore(context.Background(), created.Name)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !result.Restored || !result.Restarting || result.RolledBack {
		t.Fatalf("result=%+v", result)
	}
	if err := s.gate.WithWrite(context.Background(), store.PriorityInteractive, func(*sql.Conn) error { return nil }); !errors.Is(err, store.ErrWritesPaused) {
		t.Fatalf("换库关库后写闸必须保持暂停直至重启，实得：%v", err)
	}
	if !occupancy.MaintenanceActive() {
		t.Fatal("换库关库后维护占用必须保持直至重启")
	}
	occupancy.EndMaintenance()
	db.Close()

	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := reopened.QueryRow("SELECT COUNT(*) FROM games").Scan(&count); err != nil {
		reopened.Close()
		t.Fatal(err)
	}
	reopened.Close()
	if count != 1 {
		t.Fatalf("恢复后应只有备份时点的 1 行，实得 %d", count)
	}
	marker, err := os.ReadFile(filepath.Join(filepath.Dir(path), "backups", ".restore.lock"))
	if err != nil {
		t.Fatal("恢复后保护标记应保留到下次启动:", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(marker, &parsed); err != nil || parsed["purpose"] != "restore" || parsed["phase"] != "restored" {
		t.Fatalf("标记阶段不符：%v %v", parsed, err)
	}
	t.Setenv(config.EnvPrefix+"UPDATE_ATTEMPT_ID", "")
	t.Setenv(config.EnvPrefix+"INSTALL_ROOT", "")
	t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "")
	t.Cleanup(updateguard.ClearProtection)
	updateToken, err := updateguard.Activate(filepath.Dir(path))
	if err != nil || updateToken != "" || updateguard.Active() {
		t.Fatalf("恢复重启时 updateguard.Activate 不应阻塞或激活：%q %v active=%v", updateToken, err, updateguard.Active())
	}
	prepared, preparedWrite, err := migration.PrepareDatabaseAuthorized(context.Background(), path, updateToken)
	if err != nil {
		t.Fatalf("恢复后的库未通过启动校验：%v", err)
	}
	prepared.Close()
	preparedWrite.Close()
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "backups", ".restore.lock")); !os.IsNotExist(err) {
		t.Fatalf("启动校验后保护标记应被清除: %v", err)
	}
	if _, err := os.Stat(path + ".rollback.db"); !os.IsNotExist(err) {
		t.Fatalf("启动校验后回滚副本应被清除: %v", err)
	}
	nextToken, err := updateguard.Activate(filepath.Dir(path))
	if err != nil || nextToken != "" || updateguard.Active() {
		t.Fatalf("二次启动 updateguard.Activate 应正常放行：%q %v active=%v", nextToken, err, updateguard.Active())
	}
	nextRead, nextWrite, err := migration.PrepareDatabaseAuthorized(context.Background(), path, nextToken)
	if err != nil {
		t.Fatalf("二次启动校验失败：%v", err)
	}
	nextRead.Close()
	nextWrite.Close()
}

func TestRestoreRejectsCorruptArchive(t *testing.T) {
	s, db, _ := restoreFixture(t)
	created, err := s.Create(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 40; i < len(raw); i++ {
		raw[i] ^= 0xFF
	}
	if err := os.WriteFile(created.Path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(context.Background(), created.Name); err == nil {
		t.Fatal("损坏归档必须被拒绝")
	} else if !strings.Contains(err.Error(), "哈希不符") && !strings.Contains(err.Error(), "校验失败") && !strings.Contains(err.Error(), "解压") {
		t.Fatalf("拒绝原因不合预期：%v", err)
	}
	if _, err := db.Exec("SELECT COUNT(*) FROM games"); err != nil {
		t.Fatalf("原库应保持可用：%v", err)
	}
	entries, _ := os.ReadDir(s.dir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".restore-") || strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("段 1 失败遗留探针文件：%s", entry.Name())
		}
	}
}

func TestRestoreRejectsOlderTableSet(t *testing.T) {
	s, db, _ := restoreFixture(t)
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(s.dir, "holdexar-20000101-000000.db")
	plain, err := os.Create(older)
	if err != nil {
		t.Fatal(err)
	}
	plain.Close()
	if err := os.Remove(older); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ATTACH ? AS legacy", older); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE legacy.games(appid INTEGER PRIMARY KEY); INSERT INTO legacy.games VALUES(1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DETACH legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(context.Background(), filepath.Base(older)); err == nil {
		t.Fatal("缺表备份必须被拒绝")
	} else if !strings.Contains(err.Error(), "缺表") {
		t.Fatalf("拒绝原因不合预期：%v", err)
	}
	if _, err := db.Exec("SELECT COUNT(*) FROM games"); err != nil {
		t.Fatalf("原库应保持可用：%v", err)
	}
}

func TestRestoreRejectsNewerSchemaVersion(t *testing.T) {
	s, db, _ := restoreFixture(t)
	defer func() {
		if !dbClosed(db) {
			db.Close()
		}
	}()
	future := filepath.Join(s.dir, "holdexar-20000101-010000.db")
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyDatabase(path0(t, s), future, 999999); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(context.Background(), filepath.Base(future)); err == nil ||
		!strings.Contains(err.Error(), "拒绝恢复") {
		t.Fatalf("超前版本必须被拒绝：%v", err)
	}
}

func copyDatabase(src, dest string, version int) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dest)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	if err != nil {
		return err
	}
	_, err = db.Exec(fmt.Sprintf("PRAGMA user_version=%d", version))
	return err
}

func path0(t *testing.T, s *Service) string {
	t.Helper()
	return s.dbPath
}

func dbClosed(db *sql.DB) bool {
	return db == nil
}

func TestRestoreFailureBeforeReplaceKeepsOriginalReadable(t *testing.T) {
	s, db, path := restoreFixture(t)
	blocker, err := store.BeginBackupMaintenance(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker()
	if _, err := s.Restore(context.Background(), "holdexar-19700101-000000.db.gz"); err == nil {
		t.Fatal("保护被占必须拒绝")
	}
	if _, err := db.Exec("SELECT COUNT(*) FROM games"); err != nil {
		t.Fatalf("原库应保持可用：%v", err)
	}
	_ = errors.Is
}

func TestCompactRespectsPausedGateAndProcessWriteLock(t *testing.T) {
	s, _, _ := restoreFixture(t)
	ctx := context.Background()

	// 外部已暂停写闸（如更新写保护）时，Compact 必须失败且不得误解除写保护。
	if err := s.gate.PauseWrites(ctx); err != nil {
		t.Fatal(err)
	}
	shortCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if _, err := s.Compact(shortCtx); err == nil {
		t.Fatal("写闸已暂停时 Compact 必须失败")
	}
	if err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(*sql.Conn) error { return nil }); !errors.Is(err, store.ErrWritesPaused) {
		t.Fatalf("Compact 失败后不得解除原有写闸暂停：%v", err)
	}
	s.gate.ResumeWrites()

	// 外部持有跨进程写锁时，Compact 必须等待或超时失败。
	releaseLock, err := s.gate.LockProcessWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lockCtx, cancel2 := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel2()
	if _, err := s.Compact(lockCtx); err == nil {
		t.Fatal("外部持有跨进程写锁时 Compact 必须失败")
	}
	releaseLock()

	// 锁释放后 Compact 正常完成且写闸恢复可写。
	if res, err := s.Compact(ctx); err != nil || !res.OK {
		t.Fatalf("释放锁后 Compact 应成功：res=%+v err=%v", res, err)
	}
	if err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(*sql.Conn) error { return nil }); err != nil {
		t.Fatalf("Compact 完成后写闸应恢复可用：%v", err)
	}
}

func TestRestoreDualPoolClosesReadAndWriteHandles(t *testing.T) {
	t.Cleanup(occupancy.EndMaintenance)
	dir := t.TempDir()
	path := filepath.Join(dir, "holdexar.db")

	readDB, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { readDB.Close() })
	writeDB, err := store.OpenWrite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writeDB.Close() })

	if err := store.InitializeFreshDatabase(context.Background(), writeDB); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDB.Exec(`INSERT INTO games(appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag,
			diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES(620, 'Portal 2', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(writeDB, path)
	s := New(readDB, path, time.Now, gate)

	created, err := s.Create(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.WithWrite(context.Background(), store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `INSERT INTO games(appid, name, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag,
			diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
			VALUES(440, 'HL2', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := readDB.QueryRow("SELECT COUNT(*) FROM games").Scan(&before); err != nil || before != 2 {
		t.Fatalf("读库池应在恢复前看到 2 行，实得 %d err=%v", before, err)
	}

	result, err := s.Restore(context.Background(), created.Name)
	if err != nil {
		t.Fatalf("双连接池 Restore 失败：%v", err)
	}
	if !result.Restored || !result.Restarting || result.RolledBack {
		t.Fatalf("意外结果：%+v", result)
	}
	if err := readDB.Ping(); err == nil || readDB.Stats().OpenConnections != 0 {
		t.Fatalf("恢复后读连接池须已关闭: ping=%v open=%d", err, readDB.Stats().OpenConnections)
	}
	if err := writeDB.Ping(); err == nil || writeDB.Stats().OpenConnections != 0 {
		t.Fatalf("恢复后写连接池须已关闭: ping=%v open=%d", err, writeDB.Stats().OpenConnections)
	}

	t.Setenv(config.EnvPrefix+"UPDATE_ATTEMPT_ID", "")
	t.Setenv(config.EnvPrefix+"INSTALL_ROOT", "")
	t.Setenv(config.EnvPrefix+"UPDATE_DATA_TOKEN", "")
	t.Cleanup(updateguard.ClearProtection)
	token, err := updateguard.Activate(dir)
	if err != nil || token != "" {
		t.Fatalf("updateguard.Activate 异常: %q %v", token, err)
	}
	reRead, reWrite, err := migration.PrepareDatabaseAuthorized(context.Background(), path, token)
	if err != nil {
		t.Fatalf("重启校验失败：%v", err)
	}
	defer reRead.Close()
	defer reWrite.Close()
	var after int
	if err := reRead.QueryRow("SELECT COUNT(*) FROM games").Scan(&after); err != nil || after != 1 {
		t.Fatalf("恢复重启后应回到 1 行，实得 %d err=%v", after, err)
	}
}

func TestPauseWritesRetriesThroughErrWritesBusy(t *testing.T) {
	s, _, _ := restoreFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	lease, err := s.gate.Acquire(ctx, store.PriorityInteractive)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		lease.Done()
	}()

	if err := s.pauseWrites(ctx); err != nil {
		t.Fatalf("pauseWrites 应在写锁释放后成功，实得：%v", err)
	}
	s.gate.ResumeWrites()
}
