//go:build windows

package main

import (
	"bytes"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSafeReplaceExecutableSkipsIdenticalHash(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.exe")
	dest := filepath.Join(dir, "dest.exe")
	payload := []byte("identical-executable-bytes-v1")
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(dest, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	if err := safeReplaceExecutable(src, dest); err != nil {
		t.Fatalf("safeReplaceExecutable failed: %v", err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(oldTime) {
		t.Fatalf("expected identical dest to remain untouched, modTime=%v want=%v", info.ModTime(), oldTime)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".old_") || strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("unexpected leftover artifact %q", entry.Name())
		}
	}
}

func TestSafeReplaceExecutableReplacesChangedBinary(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.exe")
	dest := filepath.Join(dir, "dest.exe")
	if err := os.WriteFile(dest, []byte("old-binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := []byte("new-binary-v2")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := safeReplaceExecutable(src, dest); err != nil {
		t.Fatalf("safeReplaceExecutable failed: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("dest content mismatch: got %q want %q", got, want)
	}
}

func TestShouldStopResidualProcess(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "custom-data")
	otherDir := t.TempDir()
	selfPID := 9001

	cases := []struct {
		name  string
		image string
		pid   int
		want  bool
	}{
		{
			name:  "root Holdexar stopped",
			image: filepath.Join(root, "Holdexar.exe"),
			pid:   1001,
			want:  true,
		},
		{
			name:  "version serverd stopped",
			image: filepath.Join(root, "versions", "0.3.12", "serverd.exe"),
			pid:   1002,
			want:  true,
		},
		{
			name:  "dataDir clash mihomo stopped",
			image: filepath.Join(dataDir, "clash", "mihomo.exe"),
			pid:   1003,
			want:  true,
		},
		{
			name:  "UpdateHost under root never stopped",
			image: filepath.Join(root, "updater", "UpdateHost.exe"),
			pid:   1004,
			want:  false,
		},
		{
			name:  "self PID never stopped",
			image: filepath.Join(root, "serverd.exe"),
			pid:   selfPID,
			want:  false,
		},
		{
			name:  "unrelated directory binary never stopped",
			image: filepath.Join(otherDir, "Holdexar.exe"),
			pid:   1005,
			want:  false,
		},
		{
			name:  "unknown binary under root never stopped",
			image: filepath.Join(root, "notepad.exe"),
			pid:   1006,
			want:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldStopResidualProcess(tc.image, root, dataDir, tc.pid, selfPID); got != tc.want {
				t.Fatalf("shouldStopResidualProcess(%q, pid=%d) = %v, want %v", tc.image, tc.pid, got, tc.want)
			}
		})
	}
}

func TestCopyTreeFastPreservesNestedFiles(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	files := map[string]string{
		"Holdexar.exe":            "binary-payload-1",
		"serverd.exe":             "binary-payload-2",
		"web/dist/index.html":     "<html>ok</html>",
		"web/dist/assets/app.js":  "console.log('fast');",
		"plugins/ext-tool/tool.exe": "tool-bin",
	}
	for rel, body := range files {
		full := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyTreeFast(src, dst); err != nil {
		t.Fatalf("copyTreeFast failed: %v", err)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing copied file %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("content mismatch for %s: got %q want %q", rel, string(got), want)
		}
	}
}

func TestListeningPortsOfPIDSetFindsOwnListenerOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	wantPort := ln.Addr().(*net.TCPAddr).Port

	pids := collectProcessTreePIDs(os.Getpid(), "")
	ports := listeningPortsOfPIDSet(pids)
	found := false
	for _, p := range ports {
		if p == wantPort {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected listeningPortsOfPIDSet to contain own port %d, got %v", wantPort, ports)
	}
	if empty := listeningPortsOfPIDSet(map[int]struct{}{99999999: {}}); len(empty) != 0 {
		t.Fatalf("expected no ports for nonexistent PID, got %v", empty)
	}
}

func TestSnapshotToHandlesActiveWALAndCleanDB(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "active.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA wal_autocheckpoint=0",
		"CREATE TABLE kv(k TEXT PRIMARY KEY, v TEXT)",
		"INSERT INTO kv VALUES('a','1'),('b','2')",
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	// 保持连接打开，确保存在活跃 -wal 侧车文件走在线页备份路径
	if !hasActiveWAL(src) {
		db.Close()
		t.Fatal("expected active -wal file while connection holds uncheckpointed WAL frames")
	}
	snapWAL := filepath.Join(dir, "snap-wal.db")
	if err := snapshotTo(src, snapWAL); err != nil {
		db.Close()
		t.Fatalf("snapshotTo (active WAL) failed: %v", err)
	}
	_ = db.Close()

	// 验证快照包含 WAL 里的新行且无残留侧车
	checkRows := func(path string) {
		t.Helper()
		if fileExists(path+"-wal") || fileExists(path+"-shm") {
			t.Fatalf("snapshot %s left WAL/SHM sidecars", path)
		}
		res, err := quickCheck(path)
		if err != nil || strings.ToLower(res) != "ok" {
			t.Fatalf("quickCheck(%s) = %q, %v", path, res, err)
		}
		vdb, err := sql.Open("sqlite", sqliteURI(path))
		if err != nil {
			t.Fatal(err)
		}
		defer vdb.Close()
		var cnt int
		if err := vdb.QueryRow("SELECT COUNT(*) FROM kv").Scan(&cnt); err != nil || cnt != 2 {
			t.Fatalf("snapshot %s row count = %d, err=%v", path, cnt, err)
		}
	}
	checkRows(snapWAL)

	// 关闭后无活跃 WAL 侧车，走快速流式复制路径
	if hasActiveWAL(src) {
		t.Fatal("expected clean DB without active -wal after close")
	}
	snapFast := filepath.Join(dir, "snap-fast.db")
	digest, err := snapshotToWithDigest(src, snapFast)
	if err != nil {
		t.Fatalf("snapshotToWithDigest (clean DB) failed: %v", err)
	}
	wantDigest, err := fileSHA256Sum(snapFast)
	if err != nil || digest != wantDigest {
		t.Fatalf("digest mismatch: got %q want %q err=%v", digest, wantDigest, err)
	}
	checkRows(snapFast)
}
