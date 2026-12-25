//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"holdexar/hostkit"
)

type copyJob struct {
	src string
	dst string
}

// copyTreeFast 并发复制载荷文件树（跳过逐文件 fsync，仅用于版本目录与静态资产安装）。
func copyTreeFast(source, target string) error {
	var jobs []copyJob
	err := filepath.WalkDir(source, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(source, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(target, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		jobs = append(jobs, copyJob{src: path, dst: dst})
		return nil
	})
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return nil
	}
	workers := min(max(runtime.NumCPU(), 1), 8)
	if len(jobs) < workers {
		workers = len(jobs)
	}
	ch := make(chan copyJob, len(jobs))
	for _, j := range jobs {
		ch <- j
	}
	close(ch)

	var firstErr error
	var errMu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 256*1024)
			for j := range ch {
				errMu.Lock()
				failed := firstErr != nil
				errMu.Unlock()
				if failed {
					return
				}
				if cerr := copyFileNoSync(j.src, j.dst, buf); cerr != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = cerr
					}
					errMu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func copyFileNoSync(source, target string, buf []byte) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	if _, err = io.CopyBuffer(out, in, buf); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	buf := make([]byte, 256*1024)
	if _, err = io.CopyBuffer(out, in, buf); err != nil {
		_ = out.Close()
		return err
	}
	if err = out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// safeReplaceExecutable 运行期 EXE 安全覆盖：哈希一致跳过覆写，占用时旧件改名让位并按退避重试（应对杀软临时锁文件）。
func safeReplaceExecutable(src, dest string) error {
	if fileExists(dest) {
		srcSum, srcErr := fileSHA256Sum(src)
		dstSum, dstErr := fileSHA256Sum(dest)
		if srcErr == nil && dstErr == nil && strings.EqualFold(srcSum, dstSum) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	suffix := randomHex(4)
	temporary := dest + fmt.Sprintf(".%s.tmp", suffix)
	defer os.Remove(temporary)
	if err := copyFile(src, temporary); err != nil {
		return err
	}
	if file, err := os.OpenFile(temporary, os.O_RDWR, 0); err == nil {
		_ = file.Sync()
		_ = file.Close()
	}
	retryDelays := []time.Duration{
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1200 * time.Millisecond,
	}
	var lastErr error
	for attempt := 0; attempt <= len(retryDelays); attempt++ {
		if attempt > 0 {
			time.Sleep(retryDelays[attempt-1])
		}
		lastErr = trySwapExecutableOnce(temporary, dest, suffix)
		if lastErr == nil {
			return nil
		}
	}
	return lastErr
}

func trySwapExecutableOnce(temporary, dest, suffix string) error {
	if err := os.Rename(temporary, dest); err == nil {
		return nil
	}
	if !fileExists(dest) {
		return errors.New("目标可执行文件覆盖失败")
	}
	oldDest := strings.TrimSuffix(dest, filepath.Ext(dest)) + fmt.Sprintf(".old_%s%s", suffix, filepath.Ext(dest))
	if err := os.Rename(dest, oldDest); err != nil {
		return err
	}
	if err := os.Rename(temporary, dest); err != nil {
		_ = os.Rename(oldDest, dest)
		return err
	}
	return nil
}

func cleanupOldExecutables(directory string) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.Contains(entry.Name(), ".old_") {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
}

func randomHex(bytes int) string {
	buf := make([]byte, bytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// installVersionPayload 仅将目标版本装入 versions/<target>/，验收前不改写根入口与更新宿主。
func installVersionPayload(root, stagingDir, targetVersion string) error {
	if !hostkit.IsManagedVersionName(targetVersion) {
		return fmt.Errorf("目标版本号不可用作目录名：%q", targetVersion)
	}
	state, _ := readCurrentState(root)
	active := stateString(state, "version")
	if active != "" && strings.EqualFold(getVersionDir(root, active), getVersionDir(root, targetVersion)) {
		return errors.New("更新载荷不得覆盖正在使用的版本目录")
	}
	payload := filepath.Join(stagingDir, appName)
	if !fileExists(payload) && !directoryExists(payload) {
		payload = stagingDir
	}
	if !directoryExists(payload) {
		return errors.New("更新载荷目录不存在")
	}
	dest, err := hostkit.VersionDir(root, targetVersion)
	if err != nil {
		return err
	}
	_ = os.RemoveAll(dest)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	versionsSub := filepath.Join(payload, versionsDir)
	if directoryExists(versionsSub) {
		srcVer := filepath.Join(versionsSub, targetVersion)
		if !directoryExists(srcVer) {
			return fmt.Errorf("更新载荷的 versions/ 下未找到版本目录：%s", targetVersion)
		}
		if err := copyTreeFast(srcVer, dest); err != nil {
			return err
		}
	} else {
		if err := copyTreeFast(payload, dest); err != nil {
			return err
		}
	}
	if !hostkit.IsVersionValid(root, targetVersion) {
		return fmt.Errorf("安装到 %s 失败：缺少主可执行程序", dest)
	}
	return nil
}

// refreshRootArtifacts 在健康、页面与数据验收全部通过后刷新根入口、更新宿主及随包许可资产，并清理遗留根级 web/dist。
func refreshRootArtifacts(root, stagingDir string) error {
	if stagingDir != "" {
		payload := filepath.Join(stagingDir, appName)
		if !fileExists(payload) && !directoryExists(payload) {
			payload = stagingDir
		}
		if directoryExists(payload) {
			srcUpdater := filepath.Join(payload, "updater", "UpdateHost.exe")
			if fileExists(srcUpdater) {
				if err := os.MkdirAll(filepath.Join(root, "updater"), 0o755); err != nil {
					return err
				}
				if err := safeReplaceExecutable(srcUpdater, filepath.Join(root, "updater", "UpdateHost.exe")); err != nil {
					return err
				}
			}
			srcLauncher := filepath.Join(payload, appName+".exe")
			if fileExists(srcLauncher) {
				if err := safeReplaceExecutable(srcLauncher, filepath.Join(root, appName+".exe")); err != nil {
					return err
				}
			}
			srcClash := filepath.Join(payload, "assets", "clash")
			if directoryExists(srcClash) {
				dstClash := filepath.Join(root, "assets", "clash")
				if err := os.MkdirAll(dstClash, 0o755); err != nil {
					return err
				}
				if err := copyTreeFast(srcClash, dstClash); err != nil {
					return err
				}
			}
		}
	}
	_ = os.RemoveAll(filepath.Join(root, "web", "dist"))
	_ = os.Remove(filepath.Join(root, "web"))
	return nil
}

func directoryExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
