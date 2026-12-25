package devwatch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	EnvWatch    = "HOLDEXAR_DEV_WATCH"
	EnvChild    = "HOLDEXAR_DEV_CHILD"
	EnvBuildDir = "HOLDEXAR_DEV_BUILD_DIR"
)

type watchTarget struct {
	dir      string
	allowSQL bool
}

func sourceTargets(cleanRoot string) []watchTarget {
	return []watchTarget{
		{dir: filepath.Join(cleanRoot, "cmd"), allowSQL: true},
		{dir: filepath.Join(cleanRoot, "internal"), allowSQL: true},
		{dir: filepath.Join(cleanRoot, "..", "shared", "hostkit"), allowSQL: false},
	}
}

func watchedSourceFile(path string, allowSQL bool) bool {
	if strings.HasSuffix(path, "_test.go") {
		return false
	}
	ext := filepath.Ext(path)
	return ext == ".go" || (allowSQL && ext == ".sql")
}

func walkSourceDirs(cleanRoot string, visit func(rel string, path string, entry fs.DirEntry) error) error {
	for _, t := range sourceTargets(cleanRoot) {
		err := filepath.WalkDir(t.dir, func(path string, entry fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() || !watchedSourceFile(path, t.allowSQL) {
				return nil
			}
			rel, err := filepath.Rel(cleanRoot, path)
			if err != nil {
				return err
			}
			return visit(filepath.ToSlash(rel), path, entry)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// statStamp 仅用目录项元数据计算轻量指纹（零文件打开），供轮询快路径判变。
func statStamp(root string) (string, error) {
	cleanRoot := filepath.Clean(root)
	hash := sha256.New()
	for _, name := range []string{"go.mod", "go.sum"} {
		info, err := os.Stat(filepath.Join(cleanRoot, name))
		if err != nil {
			if name == "go.sum" && os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00%d\n", name, info.Size(), info.ModTime().UnixNano())
	}
	err := walkSourceDirs(cleanRoot, func(rel string, _ string, entry fs.DirEntry) error {
		info, err := entry.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00%d\n", rel, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func fingerprint(root string) (string, error) {
	cleanRoot := filepath.Clean(root)
	hash := sha256.New()
	add := func(rel string, path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", rel, len(data))
		_, err = hash.Write(data)
		return err
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		if err := add(name, filepath.Join(cleanRoot, name)); err != nil && !(name == "go.sum" && os.IsNotExist(err)) {
			return "", err
		}
	}
	if err := walkSourceDirs(cleanRoot, func(rel string, path string, _ fs.DirEntry) error {
		return add(rel, path)
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

type child struct {
	cmd   *exec.Cmd
	input io.WriteCloser
	done  chan struct{}
	err   error
}

func start(exe string, args []string, output io.Writer) (*child, error) {
	cmd := exec.Command(exe, args...)
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if !strings.EqualFold(key, EnvWatch) && !strings.EqualFold(key, EnvChild) {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, EnvChild+"=1")
	cmd.Stdout, cmd.Stderr = output, output
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		return nil, err
	}
	c := &child{cmd: cmd, input: input, done: make(chan struct{})}
	go func() { c.err = cmd.Wait(); close(c.done) }()
	return c, nil
}

func (c *child) stop() error {
	_ = c.input.Close()
	select {
	case <-c.done:
		return nil
	case <-time.After(15 * time.Second):
		if err := c.cmd.Process.Kill(); err != nil {
			return err
		}
		select {
		case <-c.done:
			return nil
		case <-time.After(5 * time.Second):
			return fmt.Errorf("旧服务尚未退出")
		}
	}
}

func resolveBuildDir(executable string) (string, error) {
	dir := strings.TrimSpace(os.Getenv(EnvBuildDir))
	if dir == "" {
		dir = filepath.Join(filepath.Dir(filepath.Clean(executable)), "reload")
	} else {
		dir = filepath.Clean(dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	cleanReloadArtifacts(dir)
	return dir, nil
}

func cleanReloadArtifacts(dir string) {
	matches, err := filepath.Glob(filepath.Join(dir, "serverd-*.exe"))
	if err != nil {
		return
	}
	for _, match := range matches {
		_ = os.Remove(match)
	}
}

func resetDebounce(timer *time.Timer, delay time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(delay)
}

// 父进程专用管道只接受重新引导信号，关闭管道仍结束子进程。
func WatchParent(input io.Reader, stop func()) <-chan struct{} {
	renew := make(chan struct{}, 1)
	go func() {
		defer stop()
		var buf [1]byte
		for {
			if _, err := io.ReadFull(input, buf[:]); err != nil {
				return
			}
			if buf[0] == 'B' {
				select {
				case renew <- struct{}{}:
				default:
				}
			}
		}
	}()
	return renew
}

func logDev(output io.Writer, format string, args ...any) {
	fmt.Fprintf(output, "%s [开发] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func Run(ctx context.Context, root, executable string, args []string, output io.Writer, renew <-chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	watchEvents, stopWatcher, err := startSourceWatcher(ctx, root, output)
	if err != nil {
		return err
	}
	defer stopWatcher()
	// 启动期仅采轻量元数据指纹，避免在拉起子进程前全量读取并哈希全部源码文件。
	lastStamp, err := statStamp(root)
	if err != nil {
		return err
	}
	buildDir, err := resolveBuildDir(executable)
	if err != nil {
		return err
	}
	defer cleanReloadArtifacts(buildDir)
	active, err := start(executable, args, output)
	if err != nil {
		return err
	}
	defer func() {
		if err := active.stop(); err != nil {
			logDev(output, "服务关闭失败：%v", err)
		}
	}()
	logDev(output, "已监视后端源码，保存后自动编译并重启")
	debounce := time.NewTimer(0)
	if !debounce.Stop() {
		<-debounce.C
	}
	defer debounce.Stop()
	attempted := ""
	generation := 0
	childDone := active.done
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-renew:
			if _, err := active.input.Write([]byte{'B'}); err != nil {
				logDev(output, "桌面会话请求未送达")
			}
			continue
		case <-childDone:
			if exitCodeOf(active.err) == restartExitCode {
				// 数据库恢复换库：原样重启子进程（不重编译），监视继续
				logDev(output, "数据库恢复完成，正在重启后端")
				replacement, err := start(executable, args, output)
				if err != nil {
					return fmt.Errorf("恢复后重启开发服务失败：%w", err)
				}
				active = replacement
				childDone = active.done
				generation++
				continue
			}
			if generation == 0 {
				return fmt.Errorf("开发服务启动后退出：%v", active.err)
			}
			logDev(output, "后端已退出：%v；修正并保存后自动重试", active.err)
			childDone = nil
		case <-watchEvents:
			resetDebounce(debounce, 300*time.Millisecond)
			continue
		case <-debounce.C:
		}
		stamp, err := statStamp(root)
		if err != nil {
			logDev(output, "暂未读取到完整源码：%v", err)
			resetDebounce(debounce, 500*time.Millisecond)
			continue
		}
		if stamp == lastStamp {
			continue
		}
		next, err := fingerprint(root)
		if err != nil {
			logDev(output, "暂未读取到完整源码：%v", err)
			resetDebounce(debounce, 500*time.Millisecond)
			continue
		}
		lastStamp = stamp
		if attempted != "" && next == attempted {
			continue
		}
		attempted = next
		generation++
		candidate := filepath.Join(buildDir, fmt.Sprintf("serverd-%d.exe", generation))
		logDev(output, "检测到后端改动，正在编译；当前服务继续运行")
		build := exec.CommandContext(ctx, "go", "build", "-o", candidate, "./cmd/serverd")
		build.Dir = root
		build.Stdout, build.Stderr = output, output
		if err = build.Run(); err != nil {
			_ = os.Remove(candidate)
			if ctx.Err() != nil {
				return nil
			}
			logDev(output, "编译失败，保留当前服务；修正并保存后自动重试")
			continue
		}
		latest, err := fingerprint(root)
		if err != nil || latest != next {
			_ = os.Remove(candidate)
			logDev(output, "编译期间源码又有改动，继续合并后重建")
			resetDebounce(debounce, 300*time.Millisecond)
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if err = active.stop(); err != nil {
			return fmt.Errorf("无法交接旧服务：%w", err)
		}
		replacement, err := start(candidate, args, output)
		if err != nil {
			return err
		}
		oldExecutable := active.cmd.Path
		active = replacement
		childDone = active.done
		if filepath.Dir(oldExecutable) == buildDir {
			_ = os.Remove(oldExecutable)
		}
		logDev(output, "新后端已启动，窗口将自动重新连接")
	}
}

// restartExitCode 重启请求退出码（跨进程契约，与 systemx.RestartExitCode 同值）。
const restartExitCode = 75

func exitCodeOf(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}
