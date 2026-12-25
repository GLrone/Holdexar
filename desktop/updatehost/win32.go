//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"holdexar/hostkit"
)

var (
	modUser32UH        = windows.NewLazySystemDLL("user32.dll")
	procMessageBoxWUH  = modUser32UH.NewProc("MessageBoxW")
	procCreateMutexWUH = windows.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW")
	procWaitSingleUH   = windows.NewLazyDLL("kernel32.dll").NewProc("WaitForSingleObject")
	procReleaseMutexUH = windows.NewLazyDLL("kernel32.dll").NewProc("ReleaseMutex")
	procCloseHandleUH  = windows.NewLazyDLL("kernel32.dll").NewProc("CloseHandle")
)

func utf16ptrUH(s string) uintptr {
	ptr, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return 0
	}
	return uintptr(unsafe.Pointer(ptr))
}

func callUH(proc *windows.LazyProc, args ...uintptr) uintptr {
	value, _, _ := proc.Call(args...)
	return value
}

func messageBox(owner uintptr, message, title string, flags uintptr) {
	if os.Getenv("CI") == "1" {
		return
	}
	callUH(procMessageBoxWUH, owner, utf16ptrUH(message), utf16ptrUH(title), flags)
}

// acquireSwapMutex 换装互斥体：0 超时单次尝试并绑定所属 OS 线程释放，0x80（弃置）算取得。
func acquireSwapMutex() (func(), error) {
	errCh := make(chan error, 1)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		handle, _, _ := procCreateMutexWUH.Call(0, 0, utf16ptrUH(updateMutexName()))
		if handle == 0 {
			errCh <- fmt.Errorf("无法创建换装互斥体")
			close(done)
			return
		}
		status, _, _ := procWaitSingleUH.Call(handle, 0)
		if status != 0 && status != 0x80 {
			callUH(procCloseHandleUH, handle)
			errCh <- fmt.Errorf("已有更新正在进行或无法核对更新权限")
			close(done)
			return
		}
		errCh <- nil
		<-stop
		callUH(procReleaseMutexUH, handle)
		callUH(procCloseHandleUH, handle)
		close(done)
	}()
	if err := <-errCh; err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}, nil
}

func newDetachedCommand(exe string, args []string, root string) *exec.Cmd {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = append(os.Environ(), envPrefix+"INSTALL_ROOT="+root)
	env := cmd.Env
	cleaned := env[:0]
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case envPrefix + "UPDATE_ATTEMPT_ID", envPrefix + "UPDATE_DATA_TOKEN",
			envPrefix + "LAUNCHER_PID", envPrefix + "DEV_URL", envPrefix + "UPDATE_RESTART",
			envPrefix + "PREV_PID":
			continue
		}
		cleaned = append(cleaned, entry)
	}
	if dataDir := os.Getenv(envPrefix + "DATA_DIR"); dataDir != "" {
		cleaned = append(cleaned, envPrefix+"DATA_DIR="+dataDir)
	} else if _, err := os.Stat(filepath.Join(root, dataDirName, appSlug+".db")); err == nil {
		cleaned = append(cleaned, envPrefix+"DATA_DIR="+filepath.Join(root, dataDirName))
	}
	cmd.Env = cleaned
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200 | 0x08000000, // DETACHED|NEW_GROUP|NO_WINDOW
	}
	return cmd
}

var residualBinaryAllowlist = map[string]struct{}{
	"holdexar.exe": {},
	"serverd.exe":  {},
	"mihomo.exe":   {},
	"clash.exe":    {},
}

func shouldStopResidualProcess(imagePath, root, dataDir string, pid, selfPID int) bool {
	if pid <= 0 || pid == selfPID || strings.TrimSpace(imagePath) == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(imagePath))
	if _, ok := residualBinaryAllowlist[base]; !ok {
		return false
	}
	if root != "" && hostkit.IsUnderPath(imagePath, root) {
		return true
	}
	if dataDir != "" {
		return hostkit.IsUnderPath(imagePath, filepath.Join(dataDir, "clash")) ||
			hostkit.IsUnderPath(imagePath, dataDir)
	}
	return false
}

func stopResidualInstallProcesses(root, dataDir string, logf func(string)) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return
	}

	selfPID := os.Getpid()
	type procTarget struct {
		pid  uint32
		name string
	}
	var targets []procTarget
	for {
		pid := int(entry.ProcessID)
		if pid > 0 && pid != selfPID {
			if img := processImage(pid); shouldStopResidualProcess(img, root, dataDir, pid, selfPID) {
				targets = append(targets, procTarget{pid: entry.ProcessID, name: filepath.Base(img)})
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	if len(targets) == 0 {
		return
	}

	var desc []string
	for _, t := range targets {
		desc = append(desc, fmt.Sprintf("%s(%d)", t.name, t.pid))
	}
	logf("换装前检测到残留应用进程，等待其退出并清理占用：" + strings.Join(desc, ", "))

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		alive := false
		for _, t := range targets {
			if pidAlive(int(t.pid)) {
				alive = true
				break
			}
		}
		if !alive {
			logf("残留应用进程已全部自行退出")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}

	for _, t := range targets {
		if !pidAlive(int(t.pid)) {
			continue
		}
		h, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, t.pid)
		if openErr != nil {
			continue
		}
		if termErr := windows.TerminateProcess(h, 1); termErr == nil {
			_, _ = windows.WaitForSingleObject(h, 5000)
			logf(fmt.Sprintf("已结束残留进程：%s（PID %d）", t.name, t.pid))
		}
		_ = windows.CloseHandle(h)
	}
}
