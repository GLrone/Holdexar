package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"holdexar/hostkit"
)

const (
	githubRepo        = "GLrone/Holdexar"
	manifestTag       = "updater"
	manifestAsset     = "latest.json"
	betaManifestAsset = "beta.json"
	appSubtitle       = "Steam 多区价格监控终端"
	mainBranch        = "main"
)

func isPrereleaseVersion(version string) bool {
	return strings.Contains(hostkit.VersionFromTag(version), "-")
}

func manifestAssetFor(beta bool) string {
	if beta {
		return betaManifestAsset
	}
	return manifestAsset
}

var (
	goVersionAssignRE = regexp.MustCompile(`(?m)^(var\s+AppVersion\s*=\s*)"([^"]+)"`)
	goVersionSearchRE = regexp.MustCompile(`AppVersion\s*=\s*"([^"]+)"`)
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var code int
	switch cmd {
	case "check-pe":
		code = cmdCheckPE(args)
	case "gen-syso":
		code = cmdGenSyso(args)
	case "pack-zip":
		code = cmdPackZip(args)
	case "sign-payload":
		code = cmdSignPayload(args)
	case "build-manifest":
		code = cmdBuildManifest(args)
	case "publish":
		code = cmdPublish(args)
	case "release":
		code = cmdRelease(args)
	case "-h", "--help", "help":
		printUsage()
		code = 0
	default:
		fmt.Fprintf(os.Stderr, "[工具] 未知子命令：%s\n", cmd)
		printUsage()
		code = 2
	}
	if code != 0 {
		os.Exit(code)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `Holdexar 工程与发布工具（单一 Go 入口）

用法：
  releasetool check-pe [--dir <目录>] [--version <版本>] [--all-sections]
  releasetool gen-syso --role <windowhost|serverd|updatehost> --version <版本> --ico <图标> --out <输出.syso>
  releasetool pack-zip --dir <staging目录> --out <输出zip>
  releasetool sign-payload --dir <应用目录> --version <版本> [--key <私钥>]
  releasetool build-manifest [--zip <路径>] [--delta-from <旧包路径>] [--version <版本>] [--beta] [--key <私钥>] [--out-dir <目录>] [--generate-key <私钥>]
  releasetool publish [--version <版本>] [--notes-file <说明>] [--out-dir <目录>] [--prerelease] [--dry-run] [--skip-manifest] [--scoop-dir <目录>]
  releasetool release [--version <版本> | --bump <patch|minor|major>] [--check] [--dry-run] [--yes] [--allow-dirty] [--allow-republish]`)
}

// findRepoRoot 从当前工作目录向上查找仓库根目录（含 go.work 与 server-go/internal/config/config.go）。
func findRepoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for {
		if fileExists(filepath.Join(dir, "go.work")) &&
			fileExists(filepath.Join(dir, "server-go", "internal", "config", "config.go")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("未找到仓库根目录（从 %s 向上未命中 go.work）", cwd)
		}
		dir = parent
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func configGoPath(root string) string {
	return filepath.Join(root, "server-go", "internal", "config", "config.go")
}

func readConfigVersion(root string) (string, error) {
	raw, err := os.ReadFile(configGoPath(root))
	if err != nil {
		return "", err
	}
	m := goVersionSearchRE.FindSubmatch(raw)
	if len(m) < 2 {
		return "", fmt.Errorf("未在 %s 中找到 AppVersion 定义", configGoPath(root))
	}
	return string(m[1]), nil
}

func writeConfigVersion(root, version string) error {
	p := configGoPath(root)
	raw, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	text := string(raw)
	if !goVersionAssignRE.MatchString(text) {
		return fmt.Errorf("在 %s 中找不到 var AppVersion = \"...\"", p)
	}
	replaced := goVersionAssignRE.ReplaceAllString(text, `${1}"`+version+`"`)
	return os.WriteFile(p, []byte(replaced), 0o644)
}

func runGit(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s 失败：%s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func runGitStdout(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git %s 失败：%s", strings.Join(args, " "), strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	return out, nil
}

func appZipName(version string) string {
	return fmt.Sprintf("%s-win64-v%s.zip", hostkit.AppName, version)
}
