//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestFailureNoticeRequiresConfirmedRollback(t *testing.T) {
	tx := map[string]any{"stage": stageRolledBack, "attemptId": "this", "sourceVersion": "0.4.0",
		"dataRecoveryPhase": "restored", "dataRollbackReleased": true}
	if text := failureNotice(tx, "this", "0.4.0"); !strings.Contains(text, "已恢复") || !strings.Contains(text, "0.4.0") {
		t.Fatal(text)
	}
	for _, key := range []string{"attemptId", "sourceVersion", "dataRecoveryPhase", "stage", "dataRollbackReleased"} {
		value := tx[key]
		delete(tx, key)
		if text := failureNotice(tx, "this", "0.4.0"); strings.Contains(text, "已恢复") {
			t.Fatal(key, text)
		}
		tx[key] = value
	}
	for _, args := range [][2]string{{"other", "0.4.0"}, {"this", "0.4.2"}, {"", ""}} {
		if text := failureNotice(tx, args[0], args[1]); strings.Contains(text, "已恢复") {
			t.Fatal(args, text)
		}
	}
}

func TestProgressCaptions(t *testing.T) {
	u := swapProgressUI{fromVer: "0.4.2", toVer: "0.4.3"}
	title, version, _ := u.captions(86, false)
	if !strings.Contains(title, "更新") || version != "v0.4.2 → v0.4.3" {
		t.Fatal(title, version)
	}
	title, version, hint := u.captions(86, true)
	if !strings.Contains(title, "恢复") || version != "恢复到 v0.4.2" || strings.Contains(hint, "打开应用") {
		t.Fatal(title, version, hint)
	}
	title, _, _ = u.captions(100, false)
	if !strings.Contains(title, "更新完成") {
		t.Fatal(title)
	}
}

func TestProgressClosedBeforeWindowIsReady(t *testing.T) {
	u := &swapProgressUI{done: make(chan struct{})}
	u.Update(86, "正在加载主界面", false)
	u.Close()
	u.Update(100, "已就绪", false)
	if !u.closed.Load() || u.percent != 86 || u.stage != "正在加载主界面" {
		t.Fatal("unexpected state before first paint")
	}
	u.runLoop()
	if u.hwnd.Load() != 0 {
		t.Fatal("window opened after close")
	}
}

func TestWaitProcessExit(t *testing.T) {
	start := time.Now()
	if waitProcessExit(os.Getpid(), 15*time.Millisecond) {
		t.Fatal("live process reported as exited")
	}
	t.Logf("15ms wait: %s", time.Since(start))
	child := exec.Command(os.Args[0], "-test.run=^$")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := waitProcessExit(child.Process.Pid, 5*time.Second)
	if err := child.Wait(); err != nil || !exited {
		t.Fatalf("child exit: reported=%t, err=%v", exited, err)
	}
}
