package devwatch

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWatchParentRenewAndShutdown(t *testing.T) {
	closed := make(chan struct{})
	renew := WatchParent(strings.NewReader("xB"), func() { close(closed) })
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("parent close ignored")
	}
	if len(renew) != 1 {
		t.Fatal("missing desktop session request")
	}
	other := make(chan struct{})
	silent := WatchParent(strings.NewReader("x"), func() { close(other) })
	<-other
	if len(silent) != 0 {
		t.Fatal("unexpected request")
	}
}

func TestFingerprintTracksContentAddDeleteAndEmbeddedSQL(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "internal", "example")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "value.go")
	write := func(path, content string) {
		t.Helper()
		if e := os.WriteFile(path, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	snapshot := func() string {
		t.Helper()
		v, e := fingerprint(root)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	write(file, "one")
	first := snapshot()
	info, _ := os.Stat(file)
	write(file, "two")
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if snapshot() == first {
		t.Fatal("equal-size same-mtime content change missed")
	}
	stable := snapshot()
	write(filepath.Join(dir, "value_test.go"), "test only")
	write(filepath.Join(root, "serverd.exe"), "build output")
	if snapshot() != stable {
		t.Fatal("test/build output triggered reload")
	}
	write(filepath.Join(dir, "schema.sql"), "create table example(id)")
	if snapshot() == stable {
		t.Fatal("embedded SQL change missed")
	}
	if err := os.Remove(filepath.Join(dir, "schema.sql")); err != nil {
		t.Fatal(err)
	}
	if snapshot() != stable {
		t.Fatal("file removal not reflected")
	}
	write(filepath.Join(root, "go.mod"), "module changed")
	if snapshot() == stable {
		t.Fatal("module change missed")
	}
}

type lockedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}
func (b *lockedBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.text.String() }

func TestRunRebuildFailurePreservesServiceAndCancelClosesChild(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := t.TempDir()
	dir := filepath.Join(root, "cmd", "serverd")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module fixture\n\ngo 1.27.0\n"), 0600); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(dir, "main.go")
	source := func(version string) string {
		return `package main
import("io";"net";"net/http";"os")
func main(){ listener,e:=net.Listen("tcp",os.Args[1]);if e!=nil{panic(e)};server:=&http.Server{Handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){io.WriteString(w,"` + version + `")})};go server.Serve(listener);io.Copy(io.Discard,os.Stdin);server.Close() }
`
	}
	write := func(content string) {
		t.Helper()
		if e := os.WriteFile(file, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(source("one"))
	exe := filepath.Join(t.TempDir(), "initial.exe")
	build := exec.Command("go", "build", "-o", exe, "./cmd/serverd")
	build.Dir = root
	if output, e := build.CombinedOutput(); e != nil {
		t.Fatalf("build %v: %s", e, output)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := listener.Addr().String()
	listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var log lockedBuffer
	done := make(chan struct{})
	var runErr error
	go func() {
		runErr = Run(ctx, root, exe, []string{addr}, &log, nil)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("supervisor did not stop")
		}
	})
	client := &http.Client{Timeout: 200 * time.Millisecond, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	read := func() string {
		res, e := client.Get("http://" + addr)
		if e != nil {
			return ""
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	wait := func(label string, fn func() bool) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for time.Now().Before(deadline) {
			if fn() {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("%s: %s", label, log.String())
	}
	wait("initial service", func() bool { return read() == "one" })
	wait("timestamped dev log", func() bool {
		out := log.String()
		return strings.Contains(out, "[开发] 已监视后端源码") && len(out) >= 9 && out[2] == ':' && out[5] == ':'
	})
	write("package main\nsyntax error")
	wait("compile failure", func() bool { return strings.Contains(log.String(), "编译失败") })
	if got := read(); got != "one" {
		t.Fatalf("old service stopped on failed build: %q", got)
	}
	write(source("two"))
	wait("new service", func() bool { return read() == "two" })
	write("package main\nfunc main(){panic(\"startup failure\")}\n")
	wait("runtime startup failure", func() bool { return strings.Contains(log.String(), "后端已退出") })
	write(source("three"))
	wait("repair after runtime failure", func() bool { return read() == "three" })
	cancel()
	wait("child closes on supervisor cancellation", func() bool { return read() == "" })
	select {
	case <-done:
		if runErr != nil {
			t.Fatalf("Run returned error on cancel: %v", runErr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("supervisor did not exit after cancel")
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(exe), "reload", "serverd-*.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("reload binaries left behind after Run exit: %v", leftovers)
	}
}

func TestResolveBuildDirUsesConfiguredOrSiblingDir(t *testing.T) {
	base := t.TempDir()
	exe := filepath.Join(base, "bin", "serverd.exe")

	t.Setenv(EnvBuildDir, "")
	dir, err := resolveBuildDir(exe)
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := filepath.Join(base, "bin", "reload")
	if dir != wantDefault {
		t.Fatalf("default buildDir=%q, want %q", dir, wantDefault)
	}

	custom := filepath.Join(base, "custom-reload")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	staleExe := filepath.Join(custom, "serverd-9.exe")
	keepFile := filepath.Join(custom, "keep.txt")
	if err := os.WriteFile(staleExe, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keepFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvBuildDir, custom)
	got, err := resolveBuildDir(exe)
	if err != nil {
		t.Fatal(err)
	}
	if got != custom {
		t.Fatalf("configured buildDir=%q, want %q", got, custom)
	}
	if _, err := os.Stat(staleExe); !os.IsNotExist(err) {
		t.Fatalf("stale reload exe not cleaned: %v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
}

func TestSourceWatcherDetectsEditsAndIgnoresTests(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "server-go")
	cmdDir := filepath.Join(root, "cmd", "serverd")
	hostkitDir := filepath.Join(workspace, "shared", "hostkit")
	for _, d := range []string{cmdDir, hostkitDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	goMod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(goMod, []byte("module example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hkFile := filepath.Join(hostkitDir, "version.go")
	if err := os.WriteFile(hkFile, []byte("package hostkit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, stop, err := startSourceWatcher(ctx, root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	drain := func() {
		for {
			select {
			case <-events:
			default:
				return
			}
		}
	}
	expectEvent := func(label string) {
		t.Helper()
		select {
		case <-events:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for watch event: %s", label)
		}
	}
	expectNoEvent := func(label string) {
		t.Helper()
		select {
		case <-events:
			t.Fatalf("unexpected watch event: %s", label)
		case <-time.After(150 * time.Millisecond):
		}
	}

	drain()
	if err := os.WriteFile(filepath.Join(cmdDir, "main_test.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectNoEvent("_test.go write")

	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\nfunc main(){}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectEvent(".go write")

	if err := os.WriteFile(filepath.Join(cmdDir, "schema.sql"), []byte("select 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectEvent(".sql write")

	if err := os.WriteFile(hkFile, []byte("package hostkit\nconst V = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectEvent("hostkit .go write")

	if err := os.WriteFile(goMod, []byte("module example\ngo 1.27.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectEvent("go.mod write")

	internalSub := filepath.Join(root, "internal", "latepkg")
	if err := os.MkdirAll(internalSub, 0o755); err != nil {
		t.Fatal(err)
	}
	expectEvent("late internal dir creation")
	drain()
	if err := os.WriteFile(filepath.Join(internalSub, "late.go"), []byte("package latepkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectEvent("late internal .go write")
}

func TestStatStampAndHostkitTracking(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "server-go")
	hostkitDir := filepath.Join(workspace, "shared", "hostkit")
	if err := os.MkdirAll(filepath.Join(root, "internal", "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hostkitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hkFile := filepath.Join(hostkitDir, "version.go")
	if err := os.WriteFile(hkFile, []byte("package hostkit\nconst V = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s1, err := statStamp(root)
	if err != nil {
		t.Fatal(err)
	}
	f1, err := fingerprint(root)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(hostkitDir, "version_test.go"), []byte("package hostkit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sTest, err := statStamp(root)
	if err != nil {
		t.Fatal(err)
	}
	fTest, err := fingerprint(root)
	if err != nil {
		t.Fatal(err)
	}
	if sTest != s1 || fTest != f1 {
		t.Fatal("hostkit _test.go should be ignored by statStamp and fingerprint")
	}

	if err := os.WriteFile(hkFile, []byte("package hostkit\nconst V = 22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := statStamp(root)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := fingerprint(root)
	if err != nil {
		t.Fatal(err)
	}
	if s2 == s1 || f2 == f1 {
		t.Fatal("shared/hostkit .go modification missed by statStamp or fingerprint")
	}
}
