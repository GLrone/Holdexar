//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"holdexar/hostkit"
	sqlite "modernc.org/sqlite"
)

const (
	writeWaitTimeout = 60 * time.Second
	updatePurpose    = "update"
)

var errNoTransaction = errors.New("升级事务不存在或无法读取")

func dbPathOf(dataDir string) string {
	return filepath.Join(dataDir, appSlug+".db")
}

func markerPath(dataDir string) string {
	return filepath.Join(dataDir, "backups", ".restore.lock")
}

func readMarker(dataDir string) (map[string]any, error) {
	raw, err := os.ReadFile(markerPath(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("升级数据保护记录无法读取，已停止自动处理: %w", err)
	}
	var marker map[string]any
	if err := json.Unmarshal(raw, &marker); err != nil || marker == nil {
		return nil, errors.New("升级数据保护记录无效")
	}
	return marker, nil
}

func markerString(marker map[string]any, key string) string {
	if marker == nil {
		return ""
	}
	value, _ := marker[key].(string)
	return value
}

// acquireRestoreLock 建保护标记（O_EXCL）；purpose=update/restore 不参与陈旧清理。
func acquireRestoreLock(dataDir, purpose, installRoot, attemptID string) (string, error) {
	path := markerPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	token := fmt.Sprintf("%d-%d-%s", os.Getpid(), time.Now().UnixNano(), randomHex(6))
	marker := map[string]any{
		"pid": os.Getpid(), "created_at": time.Now().Format(time.RFC3339Nano),
		"token": token, "purpose": purpose,
		"installRoot": hostkit.CanonicalPath(installRoot), "attemptId": attemptID,
		"dbPath": dbPathOf(dataDir),
	}
	payload, _ := json.Marshal(marker)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", errors.New("数据库维护正在进行中")
	}
	if _, err = file.Write(payload); err != nil {
		file.Close()
		os.Remove(path)
		return "", err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		os.Remove(path)
		return "", err
	}
	return token, file.Close()
}

// releaseRestoreLock 仅 token 归属人可删（保护记录可能已被原子改写）。
func releaseRestoreLock(dataDir, token string) error {
	path := markerPath(dataDir)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var marker map[string]any
	if json.Unmarshal(raw, &marker) != nil || markerString(marker, "token") != token {
		return nil
	}
	return os.Remove(path)
}

func matchingMarker(root string, tx map[string]any) error {
	dataDir := txString(tx, "dataDir")
	marker, err := readMarker(dataDir)
	if err != nil {
		return err
	}
	if marker == nil || markerString(marker, "purpose") != updatePurpose ||
		markerString(marker, "token") != txString(tx, "dataToken") || txString(tx, "dataToken") == "" ||
		markerString(marker, "attemptId") != txString(tx, "attemptId") ||
		!hostkit.SamePath(markerString(marker, "installRoot"), root) ||
		!hostkit.SamePath(dbPathOf(dataDir), txString(tx, "dataDbPath")) {
		return errors.New("升级数据保护与当前事务不匹配，已停止自动处理")
	}
	return nil
}

func transactionOrError(root string) (map[string]any, error) {
	tx := readTransaction(root)
	if tx == nil || txString(tx, "attemptId") == "" {
		return nil, errNoTransaction
	}
	return tx, nil
}

// recordTx 更新事务字段并 fsync 事务文件（更新协议的关键持久化点）。
func recordTx(root string, stage string, fields map[string]any) error {
	if err := updateTransaction(root, stage, fields); err != nil {
		return err
	}
	path := filepath.Join(root, stateDirName, transactionF)
	if file, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
		file.Sync()
		file.Close()
	}
	return nil
}

func sqliteURI(path string) string {
	p := filepath.ToSlash(hostkit.CanonicalPath(path))
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(p, "/"), RawQuery: "mode=ro"}).String()
}

func sqliteWriteURI(path string) string {
	p := filepath.ToSlash(hostkit.CanonicalPath(path))
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(p, "/"), RawQuery: "mode=rwc"}).String()
}

// hasActiveWAL 检查源库是否存在非空 WAL 侧车文件。
func hasActiveWAL(src string) bool {
	info, err := os.Stat(src + "-wal")
	return err == nil && !info.IsDir() && info.Size() > 0
}

// isSQLiteWALHeader 检查 SQLite 头部第 18/19 字节是否标记为 WAL 模式。
func isSQLiteWALHeader(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var hdr [20]byte
	n, err := io.ReadFull(file, hdr[:])
	if err != nil || n < 20 {
		return false
	}
	return hdr[18] == 2 || hdr[19] == 2
}

// copyStreamWithHash 流式复制文件并同步计算 SHA-256（避免全文件读入内存）。
func copyStreamWithHash(src, dest string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 1024*1024)
	if _, err := io.CopyBuffer(io.MultiWriter(out, h), in, buf); err != nil {
		_ = out.Close()
		_ = os.Remove(dest)
		return "", err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dest)
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dest)
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// snapshotTo 生成回滚快照：无活跃 WAL 帧时直接流式复制，有活跃 WAL 时走 SQLite 在线页级备份，均不触发业务 UDF。
func snapshotTo(src, dest string) error {
	_, err := snapshotToWithDigest(src, dest)
	return err
}

func snapshotToWithDigest(src, dest string) (string, error) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dest + suffix)
	}
	if !hasActiveWAL(src) {
		digest, err := copyStreamWithHash(src, dest)
		if err != nil {
			return "", err
		}
		if isSQLiteWALHeader(dest) {
			dstDB, err := sql.Open("sqlite", sqliteWriteURI(dest))
			if err != nil {
				return "", err
			}
			_, jerr := dstDB.Exec("PRAGMA journal_mode=DELETE")
			_ = dstDB.Close()
			if jerr != nil {
				return "", jerr
			}
			// 仅在改写头部模式字节后重算摘要
			return fileSHA256Sum(dest)
		}
		return digest, nil
	}
	connection, err := sql.Open("sqlite", sqliteURI(src))
	if err != nil {
		return "", err
	}
	defer connection.Close()
	if _, err := connection.Exec("PRAGMA busy_timeout=30000"); err != nil {
		return "", err
	}
	conn, err := connection.Conn(context.Background())
	if err != nil {
		return "", err
	}
	err = conn.Raw(func(driverConn any) error {
		backuper, ok := driverConn.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("sqlite 驱动不支持在线备份接口")
		}
		bck, err := backuper.NewBackup(sqliteWriteURI(dest))
		if err != nil {
			return err
		}
		_, stepErr := bck.Step(-1)
		finishErr := bck.Finish()
		if stepErr != nil {
			return stepErr
		}
		return finishErr
	})
	_ = conn.Close()
	if err != nil {
		return "", err
	}
	// 快照统一收口为单文件回滚日志模式，避免遗留 WAL/SHM 侧车导致只读快检或回滚复制异常。
	dstDB, err := sql.Open("sqlite", sqliteWriteURI(dest))
	if err != nil {
		return "", err
	}
	defer dstDB.Close()
	if _, err := dstDB.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		return "", err
	}
	return "", nil
}

func quickCheck(path string) (string, error) {
	connection, err := sql.Open("sqlite", sqliteURI(path))
	if err != nil {
		return "", err
	}
	defer connection.Close()
	var result string
	err = connection.QueryRow("PRAGMA quick_check").Scan(&result)
	return result, err
}

func fileSHA256Sum(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	buf := make([]byte, 1024*1024)
	if _, err := io.CopyBuffer(h, file, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func prepareData(root, dataDir, attempt string) error {
	tx, err := transactionOrError(root)
	if err != nil {
		return err
	}
	if txString(tx, "attemptId") != attempt || txBool(tx, "dataPrepared") || txBool(tx, "dataAccepted") {
		return errors.New("升级数据准备与当前事务不匹配")
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	db := dbPathOf(dataDir)
	name := attemptHash(attempt)
	snapshot := filepath.Join(dataDir, "backups", fmt.Sprintf("update-%s.original.db", name))
	if fileExists(snapshot) {
		return errors.New("本次升级的原始快照已存在，拒绝覆盖")
	}
	releaseWriteLock, err := acquireCrossProcessWriteLock(db)
	if err != nil {
		return err
	}
	defer releaseWriteLock()
	token, err := acquireRestoreLock(dataDir, updatePurpose, root, attempt)
	if err != nil {
		return err
	}
	snapshotReady := false
	defer func() {
		if !snapshotReady {
			_ = releaseRestoreLock(dataDir, token)
		}
	}()
	hadDatabase := fileExists(db)
	digest := ""
	if hadDatabase {
		snapDigest, err := snapshotToWithDigest(db, snapshot)
		if err != nil {
			return fmt.Errorf("升级原始数据库快照失败：%w", err)
		}
		if result, err := quickCheck(snapshot); err != nil || strings.ToLower(result) != "ok" {
			os.Remove(snapshot)
			return fmt.Errorf("升级原始数据库快照校验失败: %s, %v", result, err)
		}
		if snapDigest != "" {
			digest = snapDigest
		} else {
			if digest, err = fileSHA256Sum(snapshot); err != nil {
				return err
			}
			if file, err := os.OpenFile(snapshot, os.O_RDWR, 0); err == nil {
				file.Sync()
				file.Close()
			}
		}
	}
	snapshotReady = true
	snapshotField := any(nil)
	if hadDatabase {
		snapshotField = snapshot
	}
	digestField := any(nil)
	if hadDatabase {
		digestField = digest
	}
	return recordTx(root, txString(tx, "stage"), map[string]any{
		"dataDir": dataDir, "dataDbPath": db,
		"dataHadDatabase": hadDatabase,
		"dataSnapshot":    snapshotField, "dataSnapshotSha256": digestField,
		"dataToken": token, "dataPrepared": true, "dataAccepted": false,
		"dataRecoveryPhase": "prepared",
	})
}
