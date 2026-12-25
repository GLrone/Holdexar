package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDevBatchLaunchers(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows batch launcher")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("default_dev_delegates_to_dev_go", func(t *testing.T) {
		dir := t.TempDir()
		raw, err := os.ReadFile(filepath.Join(repoRoot, "dev.bat"))
		if err != nil {
			t.Fatal(err)
		}
		launcher := filepath.Join(dir, "dev.bat")
		if err := os.WriteFile(launcher, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "dev-go.bat"), []byte("@echo off\r\necho GO_DEFAULT=%*\r\nexit /b 7\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("cmd.exe", "/d", "/c", launcher, "--server")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != 7 || !strings.Contains(string(out), "GO_DEFAULT=--server") {
			t.Fatalf("exit=%d out=%s err=%v", cmd.ProcessState.ExitCode(), out, err)
		}
	})

	t.Run("dev_go_native_delegates_to_dev_go", func(t *testing.T) {
		dir := t.TempDir()
		raw, err := os.ReadFile(filepath.Join(repoRoot, "dev-go-native.bat"))
		if err != nil {
			t.Fatal(err)
		}
		launcher := filepath.Join(dir, "dev-go-native.bat")
		if err := os.WriteFile(launcher, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "dev-go.bat"), []byte("@echo off\r\necho NATIVE_DELEGATE=%*\r\nexit /b 5\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("cmd.exe", "/d", "/c", launcher, "--dev", "--port", "29000")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != 5 || !strings.Contains(string(out), "NATIVE_DELEGATE=--dev --port 29000") {
			t.Fatalf("exit=%d out=%s err=%v", cmd.ProcessState.ExitCode(), out, err)
		}
	})

	t.Run("dev_go_uses_fixed_bin_dir_and_persists_across_runs", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(repoRoot, "dev-go.bat"))
		if err != nil {
			t.Fatal(err)
		}
		script := string(raw)
		if !strings.Contains(script, `%LOCALAPPDATA%\Holdexar-dev-bin`) || strings.Contains(script, `%TEMP%\holdexar-dev-bin`) {
			t.Fatalf("dev-go.bat must default to %%LOCALAPPDATA%%\\Holdexar-dev-bin instead of %%TEMP%%:\n%s", script)
		}

		probeDir := t.TempDir()
		probeSrc := filepath.Join(probeDir, "main.go")
		src := `package main
import (
	"encoding/json"
	"fmt"
	"os"
)
func main() {
	cwd, _ := os.Getwd()
	srv := os.Getenv("HOLDEXAR_SERVER_EXE")
	_, err := os.Stat(srv)
	b, _ := json.Marshal(map[string]any{
		"root": os.Getenv("HOLDEXAR_INSTALL_ROOT"),
		"cwd": cwd,
		"port": os.Getenv("HOLDEXAR_PORT"),
		"lock": os.Getenv("HOLDEXAR_LOCK_PORT"),
		"watch": os.Getenv("HOLDEXAR_DEV_WATCH"),
		"buildDir": os.Getenv("HOLDEXAR_DEV_BUILD_DIR"),
		"server": srv,
		"serverExists": err == nil,
		"args": os.Args[1:],
	})
	fmt.Println("PROBE_JSON=" + string(b))
}
`
		if err := os.WriteFile(probeSrc, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		probeExe := filepath.Join(probeDir, "probe.exe")
		buildCmd := exec.Command("go", "build", "-o", probeExe, probeSrc)
		buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("build probe failed: %v\n%s", err, out)
		}

		dir := t.TempDir()
		root := filepath.Join(dir, "checkout with spaces")
		if err := os.MkdirAll(filepath.Join(root, "server-go"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "desktop", "windowhost"), 0o755); err != nil {
			t.Fatal(err)
		}
		launcher := filepath.Join(root, "dev-go.bat")
		if err := os.WriteFile(launcher, raw, 0o644); err != nil {
			t.Fatal(err)
		}

		tools := filepath.Join(dir, "tools")
		if err := os.MkdirAll(tools, 0o755); err != nil {
			t.Fatal(err)
		}
		goStub := "@echo off\r\nif not \"%~1\"==\"build\" exit /b 2\r\nif not \"%~2\"==\"-o\" exit /b 2\r\n" +
			"if not \"%~4\"==\"./server-go/cmd/serverd\" exit /b 2\r\nif not \"%~5\"==\"./desktop/windowhost\" exit /b 2\r\n" +
			"copy /y \"" + probeExe + "\" \"%~3\\serverd.exe\" >nul\r\ncopy /y \"" + probeExe + "\" \"%~3\\windowhost.exe\" >nul\r\nexit /b 0\r\n"
		if err := os.WriteFile(filepath.Join(tools, "go.cmd"), []byte(goStub), 0o644); err != nil {
			t.Fatal(err)
		}

		fixedBin := filepath.Join(dir, "dev-bin")
		runOnce := func() map[string]any {
			t.Helper()
			cmd := exec.Command("cmd.exe", "/d", "/c", launcher, "-h", "--server")
			cmd.Dir = dir
			var env []string
			for _, kv := range os.Environ() {
				upper := strings.ToUpper(kv)
				if !strings.HasPrefix(upper, "PATH=") &&
					!strings.HasPrefix(upper, "HOLDEXAR_PORT=") &&
					!strings.HasPrefix(upper, "HOLDEXAR_DEV_BIN=") &&
					!strings.HasPrefix(upper, "HOLDEXAR_DEV_BUILD_DIR=") {
					env = append(env, kv)
				}
			}
			env = append(env,
				"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
				"HOLDEXAR_DEV_BIN="+fixedBin+`\`,
			)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("dev-go.bat failed: %v\n%s", err, out)
			}
			var payload map[string]any
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if after, ok := strings.CutPrefix(line, "PROBE_JSON="); ok {
					if err := json.Unmarshal([]byte(after), &payload); err != nil {
						t.Fatal(err)
					}
				}
			}
			if payload == nil {
				t.Fatalf("missing PROBE_JSON in output:\n%s", out)
			}
			return payload
		}

		payload := runOnce()
		if payload["port"] != "28767" || payload["lock"] != "28966" || payload["serverExists"] != true {
			t.Fatalf("unexpected probe payload: %#v", payload)
		}
		if payload["server"] != filepath.Join(fixedBin, "serverd.exe") {
			t.Fatalf("unexpected HOLDEXAR_SERVER_EXE: %v", payload["server"])
		}
		if payload["buildDir"] != filepath.Join(fixedBin, "reload") {
			t.Fatalf("unexpected HOLDEXAR_DEV_BUILD_DIR: %v", payload["buildDir"])
		}
		if _, err := os.Stat(filepath.Join(fixedBin, "Holdexar.exe")); err != nil {
			t.Fatalf("Holdexar.exe should persist in fixed bin dir after exit: %v", err)
		}
		// Second run into the same non-empty bin dir must replace Holdexar.exe cleanly.
		runOnce()
	})
}
