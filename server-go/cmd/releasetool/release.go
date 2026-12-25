package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"holdexar/hostkit"
)

const (
	notesPlaceholder        = "在此写本次更新内容"
	notesBracketPlaceholder = "写完删掉本括号"
)

var (
	semverRE               = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)
	notesSections          = []string{"新增：", "更新：", "优化：", "修复："}
	standardSectionRegexes = []*regexp.Regexp{
		regexp.MustCompile(`(?im)^#{2,4}\s*(?:新增功能|新增特性|新增|New Features?)`),
		regexp.MustCompile(`(?im)^#{2,4}\s*(?:问题修复|缺陷修复|修复|Bug Fixes?)`),
		regexp.MustCompile(`(?im)^#{2,4}\s*(?:体验优化|优化|改进|Improvements?)`),
		regexp.MustCompile(`(?im)^#{2,4}\s*(?:更新内容|本次更新|更新|Changes?|Changelog)`),
	}
	markdownH2RE = regexp.MustCompile(`\n##\s+`)
)

func validateReleaseNotes(body, filename string) string {
	text := strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if text == "" {
		return filename + " 是空文件"
	}
	if strings.Contains(text, notesPlaceholder) || strings.Contains(text, notesBracketPlaceholder) {
		return filename + " 还是模板占位文案，请先写本次更新内容并删除说明括号"
	}
	isStandard := strings.Contains(text, "## 本次更新")
	if !isStandard {
		for _, re := range standardSectionRegexes {
			if re.MatchString(text) {
				isStandard = true
				break
			}
		}
	}
	if isStandard {
		hasUpdateHeader := strings.Contains(text, "## 本次更新")
		inUpdate := !hasUpdateHeader
		total := 0
		for _, line := range strings.Split(text, "\n") {
			s := strings.TrimSpace(line)
			if s == "" {
				continue
			}
			if strings.HasPrefix(s, "## 本次更新") {
				inUpdate = true
				continue
			}
			if strings.HasPrefix(s, "## ") && inUpdate && hasUpdateHeader {
				inUpdate = false
				continue
			}
			if !inUpdate {
				continue
			}
			isSecHeader := false
			for _, re := range standardSectionRegexes {
				if re.MatchString(s) {
					isSecHeader = true
					break
				}
			}
			if isSecHeader || strings.HasPrefix(s, "#") {
				continue
			}
			if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") ||
				strings.HasPrefix(s, "1. ") || strings.HasPrefix(s, "2. ") ||
				strings.HasPrefix(s, "3. ") || strings.HasPrefix(s, "4. ") || strings.HasPrefix(s, "5. ") {
				total++
			} else if len([]rune(s)) > 2 && !strings.HasPrefix(s, ">") && !strings.HasPrefix(s, "|") {
				total++
			}
		}
		if total == 0 {
			return filename + " 各段均无有效更新条目，正文至少需有一条有效更新内容"
		}
		return ""
	}

	var missing []string
	indices := make([]int, len(notesSections))
	for i, s := range notesSections {
		idx := strings.Index(text, s)
		if idx < 0 {
			missing = append(missing, s)
		}
		indices[i] = idx
	}
	if len(missing) > 0 {
		return fmt.Sprintf("%s 缺少四段式标题（%s）", filename, strings.Join(missing, "、"))
	}
	if !(indices[0] < indices[1] && indices[1] < indices[2] && indices[2] < indices[3]) {
		return filename + " 四段式标题顺序错误，必须严格按「新增：更新：优化：修复：」顺序排列"
	}
	endPos := len(text)
	if loc := markdownH2RE.FindStringIndex(text[indices[3]:]); loc != nil {
		endPos = indices[3] + loc[0]
	}
	slices := []string{
		text[indices[0]:indices[1]],
		text[indices[1]:indices[2]],
		text[indices[2]:indices[3]],
		text[indices[3]:endPos],
	}
	total := 0
	for i, sec := range slices {
		header := notesSections[i]
		for _, raw := range strings.Split(sec, "\n") {
			s := strings.TrimSpace(raw)
			if s == "" || s == header {
				continue
			}
			if strings.HasPrefix(s, header) {
				if strings.TrimSpace(s[len(header):]) != "" {
					total++
				}
			} else if !strings.HasPrefix(s, "#") {
				total++
			}
		}
	}
	if total == 0 {
		return filename + " 各段均无有效更新条目，正文至少需有一条有效更新内容"
	}
	return ""
}

func bumpVersion(current, kind string) (string, error) {
	m := semverRE.FindStringSubmatch(current)
	if m == nil {
		return "", fmt.Errorf("当前版本号 %q 格式非法，无法自动递增；请用 --version 指定", current)
	}
	if m[4] != "" {
		return "", fmt.Errorf("当前版本号 %q 为预发布版本，无法使用 --bump 自动递增；请显式使用 --version 指定", current)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	switch kind {
	case "major":
		major, minor, patch = major+1, 0, 0
	case "minor":
		minor, patch = minor+1, 0
	case "patch":
		patch++
	default:
		return "", fmt.Errorf("未知递增类型 %q（支持 patch/minor/major）", kind)
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, patch), nil
}

func runExternal(dir string, dry bool, label string, name string, args ...string) error {
	parts := append([]string{name}, args...)
	for i, p := range parts {
		if strings.Contains(p, " ") {
			parts[i] = `"` + p + `"`
		}
	}
	if label != "" {
		fmt.Printf("[%s] %s\n", label, strings.Join(parts, " "))
	} else {
		fmt.Printf("[执行] %s\n", strings.Join(parts, " "))
	}
	if dry {
		fmt.Println("[dry-run] 未执行")
		return nil
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func ghAvailable() bool {
	return exec.Command("gh", "--version").Run() == nil
}

func ghReady() bool {
	if !ghAvailable() {
		return false
	}
	return exec.Command("gh", "auth", "status").Run() == nil
}

func ghReleaseExists(tag string) bool {
	return exec.Command("gh", "release", "view", tag, "--repo", githubRepo).Run() == nil
}

func ghReleaseIsDraft(tag string) bool {
	out, err := exec.Command("gh", "release", "view", tag, "--repo", githubRepo, "--json", "isDraft").Output()
	if err != nil {
		return false
	}
	var parsed struct {
		IsDraft bool `json:"isDraft"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return false
	}
	return parsed.IsDraft
}

func findAppAsset(manifest map[string]any) map[string]any {
	assets, _ := manifest["assets"].([]any)
	for _, a := range assets {
		if m, ok := a.(map[string]any); ok && m["role"] == "app" {
			return m
		}
	}
	return nil
}

func jsonInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		val, err := n.Int64()
		return val, err == nil
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

func publishRelease(root, outDir, version, notesPath, scoopDir string, prerelease, dry, skipManifest bool) error {
	if version == "" {
		var err error
		version, err = readConfigVersion(root)
		if err != nil {
			return err
		}
	}
	if outDir == "" {
		outDir = filepath.Join(root, "release")
	}
	if notesPath == "" {
		notesPath = filepath.Join(outDir, "RELEASE_NOTES.md")
	}
	isBeta := prerelease || isPrereleaseVersion(version)
	if isBeta {
		prerelease = true
	}
	assetName := manifestAssetFor(isBeta)
	appZip := filepath.Join(outDir, appZipName(version))
	manifestPath := filepath.Join(outDir, assetName)
	scoopPath := filepath.Join(outDir, "scoop", hostkit.AppSlug+".json")

	var missing []string
	for _, p := range []string{appZip, manifestPath, notesPath} {
		if !fileExists(p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("缺少发布产物：%s（请先执行构建与清单生成）", strings.Join(missing, "，"))
	}
	notesRaw, err := os.ReadFile(notesPath)
	if err != nil {
		return err
	}
	notesBody := strings.TrimSpace(string(notesRaw))
	if msg := validateReleaseNotes(notesBody, filepath.Base(notesPath)); msg != "" {
		return fmt.Errorf("发布说明未就绪：%s", msg)
	}
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	manifestData, err := decodeJSONUseNumber(manifestRaw)
	if err != nil {
		return fmt.Errorf("%s 解析失败：%w", assetName, err)
	}
	if ok, reason := hostkit.CheckManifestTrusted(manifestData); !ok {
		return fmt.Errorf("%s 签名校验未通过：%s", assetName, reason)
	}
	if fmt.Sprint(manifestData["version"]) != version {
		return fmt.Errorf("%s 版本 (%v) 与目标版本 (%s) 不一致", assetName, manifestData["version"], version)
	}
	if fmt.Sprint(manifestData["notes"]) != notesBody {
		return fmt.Errorf("%s 中的 notes 与 %s 内容不一致", assetName, filepath.Base(notesPath))
	}
	appAsset := findAppAsset(manifestData)
	if appAsset == nil {
		return fmt.Errorf("%s 缺少 role='app' 资产声明", assetName)
	}
	artifacts, err := transferArtifacts(outDir, version, manifestData, appAsset)
	if err != nil {
		return err
	}
	artifacts = append(artifacts, manifestPath)
	if !isBeta && fileExists(scoopPath) {
		artifacts = append(artifacts, scoopPath)
	}

	fmt.Printf("[发布] 仓库 %s  版本 v%s\n", githubRepo, version)
	for _, a := range artifacts {
		if st, err := os.Stat(a); err == nil {
			fmt.Printf("       资产 %s（%.1f MB）\n", filepath.Base(a), float64(st.Size())/1048576.0)
		}
	}

	if !ghAvailable() {
		if !dry {
			fmt.Printf("\n[手工发布] 本机未检测到 gh，请在 https://github.com/%s/releases/new 手工创建 v%s 与 %s Release。\n", githubRepo, version, manifestTag)
			return fmt.Errorf("未检测到 gh CLI")
		}
		fmt.Println("[提示] 未检测到 gh：以下命令仅作参考")
	}

	tag := "v" + version
	title := fmt.Sprintf("%s v%s", hostkit.AppName, version)
	if ghReleaseExists(tag) {
		uploadArgs := append([]string{"release", "upload", tag}, artifacts...)
		uploadArgs = append(uploadArgs, "--repo", githubRepo, "--clobber")
		if err := runExternal(root, dry, "发布", "gh", uploadArgs...); err != nil {
			return err
		}
		editArgs := []string{"release", "edit", tag, "--repo", githubRepo, "--title", title, "--notes-file", notesPath}
		if ghReleaseIsDraft(tag) {
			if prerelease {
				editArgs = append(editArgs, "--draft=false", "--prerelease")
			} else {
				editArgs = append(editArgs, "--draft=false", "--latest")
			}
		}
		if err := runExternal(root, dry, "发布", "gh", editArgs...); err != nil {
			return err
		}
	} else {
		createArgs := append([]string{"release", "create", tag}, artifacts...)
		createArgs = append(createArgs, "--repo", githubRepo, "--title", title, "--notes-file", notesPath)
		if prerelease {
			createArgs = append(createArgs, "--prerelease")
		} else {
			createArgs = append(createArgs, "--latest")
		}
		if err := runExternal(root, dry, "发布", "gh", createArgs...); err != nil {
			return err
		}
	}

	if !skipManifest {
		if ghReleaseExists(manifestTag) {
			if err := runExternal(root, dry, "清单", "gh", "release", "upload", manifestTag, manifestPath, "--repo", githubRepo, "--clobber"); err != nil {
				return err
			}
		} else {
			manifestNotes := "本页是 Holdexar 应用内「检查更新」读取的数据：最新版本号、安装包下载地址与文件校验值。\n\n它不是版本发布页，请勿删除。"
			if err := runExternal(root, dry, "清单", "gh", "release", "create", manifestTag, manifestPath,
				"--repo", githubRepo, "--title", hostkit.AppName+" 更新清单",
				"--notes", manifestNotes, "--prerelease", "--latest=false"); err != nil {
				return err
			}
		}
	}

	if !isBeta && scoopDir != "" {
		if !fileExists(scoopPath) {
			return fmt.Errorf("缺少 %s，无法同步 Scoop bucket", scoopPath)
		}
		dest := filepath.Join(scoopDir, "bucket", filepath.Base(scoopPath))
		if dry {
			fmt.Printf("[dry-run] 复制 %s → %s\n", scoopPath, dest)
		} else {
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			data, err := os.ReadFile(scoopPath)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dest, data, 0o644); err != nil {
				return err
			}
			fmt.Printf("[Scoop] 清单已写入 %s\n", dest)
		}
	}
	return nil
}

func cmdPublish(args []string) int {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	version := fs.String("version", "", "覆盖版本号")
	notesFile := fs.String("notes-file", "", "Release 说明 Markdown 路径")
	outDir := fs.String("out-dir", "", "构建输出目录（默认 release）")
	prerelease := fs.Bool("prerelease", false, "标记为预发布版")
	dryRun := fs.Bool("dry-run", false, "仅打印命令不执行")
	skipManifest := fs.Bool("skip-manifest", false, "不刷新 updater 清单 Release")
	scoopDir := fs.String("scoop-dir", "", "Scoop bucket 本地目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[发布] %v\n", err)
		return 1
	}
	if err := publishRelease(root, *outDir, *version, *notesFile, *scoopDir, *prerelease, *dryRun, *skipManifest); err != nil {
		fmt.Fprintf(os.Stderr, "[发布] %v\n", err)
		return 1
	}
	return 0
}

func verifyRemoteManifest(root, outDir, version string, dry bool) error {
	url := manifestPublicURL("")
	if dry {
		fmt.Printf("[dry-run] 将拉取 %s 并与本地 %s 比对\n", url, manifestAsset)
		return nil
	}
	localRaw, err := os.ReadFile(filepath.Join(outDir, manifestAsset))
	if err != nil {
		return err
	}
	local, err := decodeJSONUseNumber(localRaw)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", hostkit.AppName+"-release")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("拉取线上清单失败：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	remote, err := decodeJSONUseNumber(body)
	if err != nil {
		return fmt.Errorf("解析线上清单失败：%w", err)
	}
	if ok, reason := hostkit.CheckManifestTrusted(remote); !ok {
		return fmt.Errorf("线上清单签名校验失败：%s", reason)
	}
	if fmt.Sprint(remote["version"]) != version {
		return fmt.Errorf("线上清单版本不符：期望 %s 实际 %v", version, remote["version"])
	}
	want := findAppAsset(local)
	got := findAppAsset(remote)
	if want != nil && (got == nil || fmt.Sprint(got["name"]) != fmt.Sprint(want["name"]) || fmt.Sprint(got["sha256"]) != fmt.Sprint(want["sha256"])) {
		return fmt.Errorf("线上 app 资产与本地清单不一致")
	}
	fmt.Println("[复验] 线上清单与本次产物一致")
	return nil
}

func checkReleaseBranch(branch string) string {
	trimmed := strings.TrimSpace(branch)
	if trimmed == "" {
		return fmt.Sprintf("未能识别当前分支；发布必须从 %s 分支出", mainBranch)
	}
	if trimmed != mainBranch {
		return fmt.Sprintf("当前在 %s 分支；发布必须从 %s 分支出", trimmed, mainBranch)
	}
	return ""
}

func cmdRelease(args []string) int {
	fs := flag.NewFlagSet("release", flag.ContinueOnError)
	versionFlag := fs.String("version", "", "目标版本号")
	bumpFlag := fs.String("bump", "", "自动递增版本号：patch / minor / major")
	checkOnly := fs.Bool("check", false, "只跑预检，不改任何文件")
	dryRun := fs.Bool("dry-run", false, "演练模式，不推送不出网")
	yes := fs.Bool("yes", false, "跳过交互确认")
	allowDirty := fs.Bool("allow-dirty", false, "允许脏工作树发版")
	allowRepublish := fs.Bool("allow-republish", false, "允许覆盖已存在的远端 tag")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *versionFlag != "" && *bumpFlag != "" {
		fmt.Fprintln(os.Stderr, "[中止] --version 与 --bump 只能二选一")
		return 2
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}
	currentVer, err := readConfigVersion(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}
	targetVer := currentVer
	if *versionFlag != "" {
		targetVer = *versionFlag
	} else if *bumpFlag != "" {
		targetVer, err = bumpVersion(currentVer, *bumpFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
			return 1
		}
	}
	if !semverRE.MatchString(targetVer) {
		fmt.Fprintf(os.Stderr, "[中止] 版本号 %q 格式非法\n", targetVer)
		return 1
	}

	outDir := filepath.Join(root, "release")
	notesPath := filepath.Join(outDir, "RELEASE_NOTES.md")

	// 1. 预检
	fmt.Printf("[预检] 仓库 %s  当前 %s → 目标 v%s\n", githubRepo, currentVer, targetVer)
	var preErrs []string
	branchOut, err := runGit(root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		preErrs = append(preErrs, "读取当前分支失败："+err.Error())
	} else {
		branch := strings.TrimSpace(branchOut)
		fmt.Printf("[预检] 分支 %s\n", branch)
		if msg := checkReleaseBranch(branch); msg != "" {
			preErrs = append(preErrs, msg)
		}
	}
	if statusOut, err := runGit(root, "status", "--porcelain"); err == nil && strings.TrimSpace(statusOut) != "" {
		if !*allowDirty {
			preErrs = append(preErrs, "工作树存在未提交改动（确需放行请传 --allow-dirty）")
		} else {
			fmt.Println("[预检] 警告：工作树存在未提交改动（--allow-dirty 已放行）")
		}
	}
	if !ghReady() {
		preErrs = append(preErrs, "gh CLI 不可用或未登录")
	}
	if !fileExists(notesPath) {
		preErrs = append(preErrs, "缺少 release/RELEASE_NOTES.md")
	} else if raw, err := os.ReadFile(notesPath); err == nil {
		if msg := validateReleaseNotes(string(raw), filepath.Base(notesPath)); msg != "" {
			preErrs = append(preErrs, "更新说明未就绪："+msg)
		}
	}
	if !*dryRun {
		if tagOut, err := runGit(root, "ls-remote", "--tags", "origin", "refs/tags/v"+targetVer); err != nil {
			preErrs = append(preErrs, "读取远端 tag 失败："+err.Error())
		} else if strings.TrimSpace(tagOut) != "" && !*allowRepublish {
			preErrs = append(preErrs, fmt.Sprintf("远端已有 tag v%s（覆盖请传 --allow-republish）", targetVer))
		}
	}
	if len(preErrs) > 0 {
		for _, e := range preErrs {
			fmt.Fprintf(os.Stderr, "  ✗ %s\n", e)
		}
		return 1
	}
	fmt.Println("[预检] 通过")
	if *checkOnly {
		return 0
	}

	// 3. 写版本号
	if targetVer != currentVer {
		if *dryRun {
			fmt.Printf("[dry-run] 将把 config.AppVersion 写为 %s\n", targetVer)
		} else if err := writeConfigVersion(root, targetVer); err != nil {
			fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
			return 1
		}
	}

	// 4. 提交并推送版本号变更
	cfgRel := filepath.ToSlash(filepath.Join("server-go", "internal", "config", "config.go"))
	if diffOut, err := runGit(root, "status", "--porcelain", cfgRel); err == nil && strings.TrimSpace(diffOut) != "" {
		if err := runExternal(root, *dryRun, "提交", "git", "add", cfgRel); err != nil {
			return 1
		}
		if err := runExternal(root, *dryRun, "提交", "git", "commit", "-m", "chore(release): v"+targetVer); err != nil {
			return 1
		}
	}
	if !*yes && !*dryRun {
		fmt.Printf("推送到 origin/%s 并继续发布 v%s？[y/N] ", mainBranch, targetVer)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(os.Stderr, "[中止] 已取消推送")
			return 1
		}
	}
	if err := runExternal(root, *dryRun, "推送", "git", "push", "origin", mainBranch); err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}

	// 5. 构建与生成清单
	ps1 := filepath.Join(root, "scripts", "build_release_go.ps1")
	if err := runExternal(root, *dryRun, "构建", "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ps1, "-Version", targetVer, "-OutDir", outDir); err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}
	if *dryRun {
		fmt.Printf("[dry-run] 将执行 build-manifest --version %s --out-dir %s\n", targetVer, outDir)
	} else if _, err := buildAndWriteManifest(root, outDir, "", targetVer, ""); err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}

	// 6. 发布与远端复验
	if err := publishRelease(root, outDir, targetVer, notesPath, "", false, *dryRun, false); err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}
	if err := verifyRemoteManifest(root, outDir, targetVer, *dryRun); err != nil {
		fmt.Fprintf(os.Stderr, "[中止] %v\n", err)
		return 1
	}
	fmt.Printf("\n[完成] 版本 Release：https://github.com/%s/releases/tag/v%s\n", githubRepo, targetVer)
	fmt.Printf("       更新清单：%s\n", manifestPublicURL(""))
	return 0
}
