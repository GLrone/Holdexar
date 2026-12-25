package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"holdexar/hostkit"
)

func TestBuildManifestSignAndVerifyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ver := "0.9.1"
	zipPath := filepath.Join(dir, appZipName(ver))
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for rel, body := range map[string]string{
		hostkit.AppName + "/Holdexar.exe":       "MZ-root",
		hostkit.AppName + "/LICENSE":            "GPL-3.0",
		hostkit.AppName + "/versions/0.9.1/a.x": "payload",
	} {
		w, err := zw.Create(rel)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}

	notesPath := filepath.Join(dir, "RELEASE_NOTES.md")
	if err := os.WriteFile(notesPath, []byte("## 本次更新\n### 修复\n- 修复回滚流程\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	keyPath := filepath.Join(dir, "release.pem")
	pubHex, err := generateSigningKeypair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hex.DecodeString(pubHex); err != nil || len(pubHex) != 64 {
		t.Fatalf("公钥 hex 非法：%s", pubHex)
	}
	restore := hostkit.SetTrustedPubkey("test-k", pubHex)
	t.Cleanup(restore)

	signed, err := buildAndWriteManifest(dir, dir, zipPath, ver, keyPath)
	if err != nil {
		t.Fatalf("buildAndWriteManifest: %v", err)
	}
	if ok, reason := hostkit.CheckManifestTrusted(signed); !ok {
		t.Fatalf("签名清单未通过 hostkit 信任校验：%s", reason)
	}
	raw, err := os.ReadFile(filepath.Join(dir, manifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := decodeJSONUseNumber(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ok, reason := hostkit.CheckManifestTrusted(reloaded); !ok {
		t.Fatalf("落盘重读清单未通过 hostkit 信任校验：%s", reason)
	}
	if !fileExists(filepath.Join(dir, "scoop", hostkit.AppSlug+".json")) {
		t.Fatal("未生成 Scoop 渠道清单")
	}
}

func TestValidateReleaseNotesAndBump(t *testing.T) {
	if msg := validateReleaseNotes("## 本次更新\n### 修复\n- 修复一处回滚缺陷\n", "RELEASE_NOTES.md"); msg != "" {
		t.Fatalf("标准版式应通过：%s", msg)
	}
	if msg := validateReleaseNotes("新增：在此写本次更新内容\n更新：\n优化：\n修复：\n", "RELEASE_NOTES.md"); msg == "" {
		t.Fatal("占位文案必须被拒")
	}
	if got, err := bumpVersion("0.3.6", "patch"); err != nil || got != "0.3.7" {
		t.Fatalf("patch 递增不符：got=%s err=%v", got, err)
	}
	if _, err := bumpVersion("0.3.6-beta", "patch"); err == nil {
		t.Fatal("预发布版本必须禁止 --bump")
	}
}

func TestGenSysoLinksIntoRealWindowsPE(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 验证真实 PE 资源链接与 GetFileVersionInfoW 读取")
	}
	root, err := findRepoRoot()
	if err != nil {
		t.Skip(err)
	}
	icoPath := filepath.Join(root, "web", "public", "logo.ico")
	if !fileExists(icoPath) {
		t.Skip("缺少 web/public/logo.ico")
	}
	pkgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pkgDir, "go.mod"), []byte("module rsrctest\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sysoPath := filepath.Join(pkgDir, "rsrc_windows_amd64.syso")
	if err := generateSysoFile("windowhost", "0.3.12-beta", icoPath, sysoPath); err != nil {
		t.Fatalf("generateSysoFile: %v", err)
	}
	exeOut := filepath.Join(pkgDir, "Holdexar.exe")
	cmd := exec.Command("go", "build", "-o", exeOut, ".")
	cmd.Dir = pkgDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("链接 .syso 构建 EXE 失败：%v\n%s", err, string(out))
	}
	res := inspectPEFile(exeOut, pkgDir)
	if !res.ok || !res.hasVer || !res.hasIcon {
		t.Fatalf("PE 资源检测失败：%+v", res)
	}
	if errs := verifyExpectedVersionProps([]peInspectResult{res}, "0.3.12-beta"); len(errs) > 0 {
		t.Fatalf("Windows 版本属性校验失败：%v", errs)
	}
}

func TestReleaseBranchCheckAndCoreHelpers(t *testing.T) {
	if mainBranch != "main" {
		t.Fatalf("mainBranch=%q 期望 main", mainBranch)
	}
	if msg := checkReleaseBranch("main"); msg != "" {
		t.Fatalf("main 分支应通过预检：%s", msg)
	}
	if msg := checkReleaseBranch("main\n"); msg != "" {
		t.Fatalf("带换行的 main 分支应通过预检：%s", msg)
	}
	for _, bad := range []string{"go", "HEAD", ""} {
		msg := checkReleaseBranch(bad)
		if msg == "" || !strings.Contains(msg, mainBranch) {
			t.Fatalf("非主分支 %q 预检报错异常：%q", bad, msg)
		}
	}

	if got := appZipName("0.3.6-beta"); got != hostkit.AppName+"-win64-v0.3.6-beta.zip" {
		t.Fatalf("appZipName=%q", got)
	}

	fakeRoot := t.TempDir()
	cfgPath := configGoPath(fakeRoot)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	initialCfg := "package config\n\nvar AppVersion = \"0.3.6-beta\"\n"
	if err := os.WriteFile(cfgPath, []byte(initialCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	ver, err := readConfigVersion(fakeRoot)
	if err != nil || ver != "0.3.6-beta" {
		t.Fatalf("readConfigVersion=(%q, %v)", ver, err)
	}
	if err := writeConfigVersion(fakeRoot, "0.3.7"); err != nil {
		t.Fatalf("writeConfigVersion: %v", err)
	}
	if updated, err := readConfigVersion(fakeRoot); err != nil || updated != "0.3.7" {
		t.Fatalf("写回后版本号不符：(%q, %v)", updated, err)
	}

	for _, tc := range []struct {
		cur, kind, want string
	}{
		{"0.3.6", "minor", "0.4.0"},
		{"0.3.6", "major", "1.0.0"},
	} {
		got, err := bumpVersion(tc.cur, tc.kind)
		if err != nil || got != tc.want {
			t.Fatalf("bumpVersion(%s, %s)=(%q, %v) 期望 %q", tc.cur, tc.kind, got, err, tc.want)
		}
	}
	if _, err := bumpVersion("invalid", "patch"); err == nil {
		t.Fatal("非法版本号必须报错")
	}
	if _, err := bumpVersion("0.3.6", "unknown"); err == nil {
		t.Fatal("未知递增类型必须报错")
	}

	if msg := validateReleaseNotes("新增：支持离线目录\n更新：界面文案\n优化：缓存命中\n修复：偶发超时\n", "RELEASE_NOTES.md"); msg != "" {
		t.Fatalf("四段式更新说明应通过：%s", msg)
	}
	if msg := validateReleaseNotes("更新：a\n新增：b\n优化：c\n修复：d\n", "RELEASE_NOTES.md"); msg == "" {
		t.Fatal("乱序四段式必须被拒")
	}
	if msg := validateReleaseNotes("   ", "RELEASE_NOTES.md"); msg == "" {
		t.Fatal("空更新说明必须被拒")
	}

	outDir := filepath.Join(fakeRoot, "release")
	if err := publishRelease(fakeRoot, outDir, "0.3.7", "", "", false, true, false); err == nil || !strings.Contains(err.Error(), "缺少发布产物") {
		t.Fatalf("缺产物时 publishRelease 应提前失败而不触发外部命令：%v", err)
	}
}

func TestPackZipRoundTrip(t *testing.T) {
	if code := cmdPackZip([]string{"--dir", t.TempDir()}); code != 2 {
		t.Fatalf("缺少 --out 参数应返回 2，实际 %d", code)
	}
	if code := cmdPackZip([]string{"--dir", filepath.Join(t.TempDir(), "missing"), "--out", filepath.Join(t.TempDir(), "out.zip")}); code != 1 {
		t.Fatalf("不存在的目录应返回 1，实际 %d", code)
	}

	base := t.TempDir()
	stageDir := filepath.Join(base, hostkit.AppName)
	payloads := map[string]string{
		hostkit.AppName + ".exe":                  "MZ-host",
		"versions/0.3.6-beta/serverd.exe":         "MZ-serverd",
		"versions/0.3.6-beta/web/dist/index.html": "<!doctype html><html></html>",
	}
	wantHashes := make(map[string]string, len(payloads))
	for rel, body := range payloads {
		full := filepath.Join(stageDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		wantHashes[rel] = hex.EncodeToString(sum[:])
	}

	zipPath := filepath.Join(base, "out", appZipName("0.3.6-beta"))
	if code := cmdPackZip([]string{"--dir", stageDir, "--out", zipPath}); code != 0 {
		t.Fatalf("cmdPackZip 失败，退出码 %d", code)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer zr.Close()
	if len(zr.File) != len(payloads) {
		t.Fatalf("zip 文件条目数=%d 期望 %d", len(zr.File), len(payloads))
	}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "\\") || !strings.HasPrefix(f.Name, hostkit.AppName+"/") {
			t.Fatalf("zip 条目路径格式不符：%q", f.Name)
		}
	}

	gotHashes, err := zipFileHashes(zipPath)
	if err != nil {
		t.Fatalf("zipFileHashes: %v", err)
	}
	if len(gotHashes) != len(wantHashes) {
		t.Fatalf("哈希表长度=%d 期望 %d", len(gotHashes), len(wantHashes))
	}
	for rel, want := range wantHashes {
		if gotHashes[rel] != want {
			t.Fatalf("%s sha256=%s 期望 %s", rel, gotHashes[rel], want)
		}
	}
}

func TestSignPayloadDirPassesLegacyStagedTrust(t *testing.T) {
	base := t.TempDir()
	keyPath := filepath.Join(base, "k-test.pem")
	pubHex, err := generateSigningKeypair(keyPath)
	if err != nil {
		t.Fatalf("generateSigningKeypair: %v", err)
	}
	restore := hostkit.SetTrustedPubkey("rt-payload", pubHex)
	defer restore()

	stagingDir := filepath.Join(base, "update-staging")
	appDir := filepath.Join(stagingDir, hostkit.PayloadDirName)
	for rel, body := range map[string]string{
		"Holdexar.exe":                       "MZ-root",
		"updater/UpdateHost.exe":             "MZ-updater",
		"versions/0.4.1/serverd.exe":         "MZ-serverd",
		"versions/0.4.1/web/dist/index.html": "<!doctype html>",
	} {
		full := filepath.Join(appDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := signPayloadDir(appDir, "0.4.1", keyPath); err != nil {
		t.Fatalf("signPayloadDir: %v", err)
	}
	// 模拟旧下载器写出的无 release_manifest 暂存清单。
	legacyStaging := map[string]any{
		"tag":            "v0.4.1",
		"ready":          true,
		"source_version": "0.3.11-good",
		"files":          map[string]string{},
	}
	if err := hostkit.AtomicWriteJSON(filepath.Join(stagingDir, hostkit.StagingManifestName), legacyStaging); err != nil {
		t.Fatal(err)
	}
	if err := hostkit.VerifyStagedTrust(stagingDir, "0.4.1"); err != nil {
		t.Fatalf("VerifyStagedTrust failed with signPayloadDir output: %v", err)
	}
}

func TestBuildManifestBetaWritesBetaJSONAndSkipsScoop(t *testing.T) {
	dir := t.TempDir()
	ver := "0.9.1-beta.1"
	zipPath := filepath.Join(dir, appZipName(ver))
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, err := zw.Create(hostkit.AppName + "/Holdexar.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("MZ-beta")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}

	notesPath := filepath.Join(dir, "RELEASE_NOTES.md")
	if err := os.WriteFile(notesPath, []byte("## 本次更新\n### 新增\n- 测试版通道支持\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	keyPath := filepath.Join(dir, "release.pem")
	pubHex, err := generateSigningKeypair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hostkit.SetTrustedPubkey("test-beta-k", pubHex))

	signed, err := buildAndWriteManifest(dir, dir, zipPath, ver, keyPath)
	if err != nil {
		t.Fatalf("buildAndWriteManifest(beta): %v", err)
	}
	if ok, reason := hostkit.CheckManifestTrusted(signed); !ok {
		t.Fatalf("beta 清单签名校验失败：%s", reason)
	}
	if !fileExists(filepath.Join(dir, betaManifestAsset)) {
		t.Fatal("预发布版本必须写出 beta.json")
	}
	if fileExists(filepath.Join(dir, manifestAsset)) {
		t.Fatal("预发布版本不得覆盖写出 latest.json")
	}
	if fileExists(filepath.Join(dir, "scoop", hostkit.AppSlug+".json")) {
		t.Fatal("预发布版本不得写出 Scoop 清单")
	}

	// Explicit --beta flag on a non-hyphen version also targets beta.json and skips scoop.
	dir2 := t.TempDir()
	ver2 := "0.9.2"
	zip2 := filepath.Join(dir2, appZipName(ver2))
	rawZip, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zip2, rawZip, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := buildAndWriteManifestChannel(dir2, dir2, zip2, ver2, keyPath, true); err != nil {
		t.Fatalf("buildAndWriteManifestChannel(--beta): %v", err)
	}
	if !fileExists(filepath.Join(dir2, betaManifestAsset)) || fileExists(filepath.Join(dir2, manifestAsset)) || fileExists(filepath.Join(dir2, "scoop", hostkit.AppSlug+".json")) {
		t.Fatal("--beta 模式应仅写出 beta.json 且跳过 Scoop")
	}
}
