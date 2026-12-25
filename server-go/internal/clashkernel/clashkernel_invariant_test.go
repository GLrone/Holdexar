package clashkernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInvariant_StartFailureResetsRuntimeMetadata(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "stub.go")
	stubExe := filepath.Join(dir, KernelFilename())
	if err := os.WriteFile(srcPath, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", stubExe, srcPath).CombinedOutput(); err != nil {
		t.Fatalf("build stub exe failed: %v\n%s", err, out)
	}

	workDir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "kernel.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(workDir, "config.yaml")
	cfg := "mixed-port: 17890\nexternal-controller: 127.0.0.1:19090\nsecret: s3cr3t\nproxies:\n  - name: n1\n    type: socks5\n    server: 127.0.0.1\n    port: 1080\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := &Runtime{}
	_, err := rt.Start(stubExe, cfgPath, StartOptions{SubscriptionURL: "https://example.com/sub"})
	if err == nil {
		t.Fatalf("expected Start to fail when kernel.log is a directory")
	}
	if rt.Process != nil {
		t.Fatalf("expected rt.Process == nil on Spawn failure")
	}
	if rt.Port != 0 || rt.Secret != "" || rt.ControllerURL != "" || rt.SubscriptionURL != "" || rt.startupText != "" || len(rt.ProbeLanes) != 0 {
		t.Fatalf("failed Start left dirty Runtime fields: Port=%d Secret=%q ControllerURL=%q Sub=%q Probes=%d",
			rt.Port, rt.Secret, rt.ControllerURL, rt.SubscriptionURL, len(rt.ProbeLanes))
	}
}
