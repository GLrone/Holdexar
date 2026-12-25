//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"holdexar/hostkit"
)

func updateMutexName() string { return "Holdexar-update-swap" }

func stagingPayloadDir(staging string) string {
	payload := filepath.Join(staging, appName)
	if directoryExists(payload) {
		return payload
	}
	return staging
}

func readManifest(staging string) map[string]any {
	file, err := os.Open(filepath.Join(staging, "manifest.json"))
	if err != nil {
		return nil
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	var manifest map[string]any
	if decoder.Decode(&manifest) != nil {
		return nil
	}
	return manifest
}

func reportProgress(opts *options, percent int, stage string, rollback bool) {
	if opts != nil && opts.onProgress != nil {
		opts.onProgress(percent, stage, rollback)
	}
}

// signedReleaseFiles 提取 release_manifest 内应用载荷的签名校验表。
func signedReleaseFiles(manifest map[string]any) (map[string]string, bool) {
	release, ok := manifest["release_manifest"].(map[string]any)
	if !ok {
		return nil, false
	}
	assets, ok := release["assets"].([]any)
	if !ok {
		return nil, false
	}
	for _, item := range assets {
		asset, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := asset["role"].(string); role != "app" {
			continue
		}
		return hostkit.ValidPayloadFiles(asset["files"])
	}
	return nil, false
}

// verifyStagingPayload 逐文件哈希核验（fail-closed：清单缺 files 表时明确拒绝；已由 VerifyStagedTrust 落盘复核的签名清单直接比对校验表，免二次扫盘）。
func verifyStagingPayload(staging string, manifest map[string]any) string {
	expected, ok := manifest["files"].(map[string]any)
	if !ok || len(expected) == 0 {
		return "暂存清单缺少文件校验表，拒绝执行"
	}
	payload := stagingPayloadDir(staging)
	if !directoryExists(payload) {
		return "暂存包载荷缺失"
	}
	if signedFiles, hasSigned := signedReleaseFiles(manifest); hasSigned {
		if len(signedFiles) != len(expected) {
			return "暂存清单文件列表与签名发布清单不一致"
		}
		keys := make([]string, 0, len(expected))
		for name := range expected {
			keys = append(keys, name)
		}
		slices.Sort(keys)
		for _, name := range keys {
			signedDigest, exists := signedFiles[name]
			if !exists {
				return "暂存包载荷缺失：" + name
			}
			if !strings.EqualFold(signedDigest, fmt.Sprintf("%v", expected[name])) {
				return "暂存包载荷校验不符：" + name
			}
		}
		return ""
	}

	names := make([]string, 0, len(expected))
	for name := range expected {
		names = append(names, name)
	}
	slices.Sort(names)

	results := make([]string, len(names))
	workers := min(max(runtime.NumCPU(), 1), 8)
	if len(names) < workers {
		workers = max(len(names), 1)
	}
	jobs := make(chan int, len(names))
	for i := range names {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				name := names[idx]
				path := filepath.Join(payload, filepath.FromSlash(name))
				if !fileExists(path) {
					results[idx] = "暂存包载荷缺失：" + name
					continue
				}
				digest, err := fileSHA256Sum(path)
				if err != nil || !strings.EqualFold(digest, fmt.Sprintf("%v", expected[name])) {
					results[idx] = "暂存包载荷校验不符：" + name
				}
			}
		}()
	}
	wg.Wait()
	for _, msg := range results {
		if msg != "" {
			return msg
		}
	}
	return ""
}

func manifestString(manifest map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := manifest[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

// executeUpdate 换装事务主流程（调用方须已持换装互斥体）。
func executeUpdate(root string, opts *options) bool {
	defer func() {
		if recovered := recover(); recovered != nil {
			logUpdate(root, fmt.Sprintf("更新未完成，保留数据等待恢复：%v", recovered))
		}
	}()
	result := executeUpdateLocked(root, opts)
	tx := readTransaction(root)
	if !result && txBool(tx, "relaunchPrevious") {
		_ = updateTransaction(root, txString(tx, "stage"), map[string]any{"relaunchPrevious": false})
		relaunchPrevious(root, txString(tx, "sourceVersion"))
	}
	return result
}

func executeUpdateLocked(root string, opts *options) bool {
	logUpdate(root, fmt.Sprintf("开始换装：staging=%s root=%s", opts.staging, root))
	reportProgress(opts, 8, "等待旧版本安全退出…", false)
	if opts.waitPID > 0 {
		logUpdate(root, fmt.Sprintf("等待旧实例（PID %d）退出...", opts.waitPID))
		if !waitProcessExit(opts.waitPID, waitPIDTimeout) {
			logUpdate(root, "原程序尚未退出，停止更新以保护数据")
			return false
		}
	}
	manifest := readManifest(opts.staging)
	if manifest == nil {
		logUpdate(root, "暂存清单缺失或不可读，拒绝换装")
		return false
	}
	dataDir := opts.dataDir
	if dataDir == "" {
		dataDir = filepath.Join(root, "data")
	}
	stopResidualInstallProcesses(root, dataDir, func(msg string) { logUpdate(root, msg) })
	tag := manifestString(manifest, "tag")
	targetVersion := opts.targetVersion
	if targetVersion == "" {
		targetVersion = hostkit.VersionFromTag(tag)
	}
	if targetVersion == "" {
		targetVersion = tag
	}
	reportProgress(opts, 20, "正在校验更新包签名与文件完整性…", false)
	if err := hostkit.VerifyStagedTrust(opts.staging, targetVersion); err != nil {
		logUpdate(root, "暂存包信任锚复核未通过："+err.Error()+"，拒绝换装并保留现装")
		return false
	}
	if payloadError := verifyStagingPayload(opts.staging, manifest); payloadError != "" {
		logUpdate(root, "暂存包完整性核验未通过："+payloadError+"，拒绝换装并保留现装")
		return false
	}
	attemptID := opts.attemptID
	if attemptID == "" {
		attemptID = manifestString(manifest, "attempt_id")
	}
	if attemptID == "" {
		attemptID = randomHex(16)
	}
	if targetVersion == "" || !hostkit.IsManagedVersionName(targetVersion) {
		logUpdate(root, fmt.Sprintf("错误：无法识别目标版本：%q", targetVersion))
		return false
	}
	previousTx := readTransaction(root)
	if previousTx != nil && txString(previousTx, "dataDir") != "" {
		if err := recoverInterruptedUpdate(root); err != nil {
			logUpdate(root, "恢复上次中断事务失败："+err.Error())
			return false
		}
		// 裁决只认恢复后的最新事务：恢复已收尾（含清场）即放行
		currentTx := readTransaction(root)
		if currentTx != nil && txString(currentTx, "dataDir") != "" &&
			!txBool(currentTx, "dataAccepted") && !txBool(currentTx, "dataRollbackReleased") {
			stage := txString(currentTx, "stage")
			if stage == "" {
				stage = stageRolledBack
			}
			_ = updateTransaction(root, stage, map[string]any{"relaunchPrevious": true})
			return false
		}
	}
	state, _ := readCurrentState(root)
	sourceVersion := opts.sourceVersion
	if sourceVersion == "" {
		sourceVersion = manifestString(manifest, "source_version", "previousVersion")
	}
	if sourceVersion == "" {
		sourceVersion = stateString(state, "version")
	}
	if sourceVersion == "" {
		sourceVersion = stateString(state, "lastKnownGood")
	}
	if sourceVersion == "" {
		logUpdate(root, "错误：无法识别当前源版本，拒绝换装")
		return false
	}
	if !hostkit.VersionGT(targetVersion, sourceVersion) {
		logUpdate(root, fmt.Sprintf("更新方向不符：目标 %s 不新于来源 %s，拒绝降级换装", targetVersion, sourceVersion))
		return false
	}

	activeVersion := stateString(state, "version")
	pendingSelf := stateString(state, "pendingVersion")
	// 仅暂存载荷已消失时才沿用已落盘文件，防止暂存包在位时用旧安装产物参与验收
	recovering := pendingSelf == targetVersion && hostkit.IsVersionValid(root, targetVersion) &&
		!directoryExists(stagingPayloadDir(opts.staging))
	if activeVersion != "" && (strings.EqualFold(getVersionDir(root, targetVersion), getVersionDir(root, activeVersion)) ||
		sourceVersion != activeVersion) {
		logUpdate(root, "更新请求与当前程序版本不一致或目标已安装，保留现有程序与数据")
		return false
	}

	if err := startTransaction(root, targetVersion, sourceVersion, attemptID); err != nil {
		logUpdate(root, "事务创建失败："+err.Error())
		return false
	}
	opts.startedAttempt = attemptID
	diagnosis := diagnosis{
		AttemptID: attemptID, TargetVersion: targetVersion, SourceVersion: sourceVersion,
		PreviousVersion: sourceVersion, CurrentVersion: sourceVersion,
		Notes: manifestString(manifest, "notes"), DataDir: dataDir,
		StartTime: float64(time.Now().UnixNano()) / 1e9,
		Stage:     stageSwitching,
	}
	writeDiagnosis(root, diagnosis)
	_ = updateTransaction(root, stageSwitching, map[string]any{"dataDir": dataDir})

	reportProgress(opts, 42, "正在安装新版本程序文件…", false)
	if recovering {
		logUpdate(root, fmt.Sprintf("检测到未完成的换装（版本 %s），直接沿用已落盘文件重新验收", targetVersion))
	} else if err := installVersionPayload(root, opts.staging, targetVersion); err != nil {
		reportProgress(opts, 42, "安装失败，正在保留原版本…", true)
		return failPath(root, &diagnosis, "暂存包载荷安装失败："+err.Error(), "")
	}

	dbExists := fileExists(dbPathOf(dataDir))
	if opts.skipHealthCheck && dbExists {
		return failPath(root, &diagnosis, "已有用户数据时不能跳过安全验收", "")
	}
	if !opts.skipHealthCheck {
		reportProgress(opts, 62, "正在创建用户数据安全快照…", false)
		if err := prepareData(root, dataDir, attemptID); err != nil {
			reportProgress(opts, 62, "数据快照准备失败，正在还原…", true)
			return failPath(root, &diagnosis, "无法准备升级恢复点："+err.Error(), "")
		}
	}
	reportProgress(opts, 70, "正在切换到新版本…", false)
	if err := writeCurrentState(root, targetVersion, sourceVersion, map[string]any{
		"previousVersion": sourceVersion, "pendingVersion": targetVersion, "attemptId": attemptID,
	}); err != nil {
		reportProgress(opts, 70, "状态写入失败，正在回滚…", true)
		return failPath(root, &diagnosis, "程序指向写入失败："+err.Error(), "")
	}
	_ = updateTransaction(root, stageVerifying, nil)

	if opts.skipHealthCheck {
		_ = confirmVersion(root, targetVersion)
		return commit(root, opts, targetVersion, &diagnosis, !opts.noLaunch)
	}

	// 交互式换装（!noLaunch）直接通过一次窗口验收并保持运行，避免二次冷启动；无头模式（noLaunch）保留独立服务探针。
	if opts.noLaunch {
		reportProgress(opts, 76, "正在启动并校验新版本服务…", false)
		healthy, reason := probeVersionHealth(root, targetVersion, attemptID, dataDir, probeOptions{})
		if !healthy {
			reportProgress(opts, 76, "健康校验未通过，正在回滚旧版本…", true)
			return failPath(root, &diagnosis, "健康检查失败："+reason, targetVersion)
		}
	}
	return commit(root, opts, targetVersion, &diagnosis, !opts.noLaunch)
}

func commit(root string, opts *options, targetVersion string, diagnosis *diagnosis, launchOnFinish bool) bool {
	staging := ""
	if opts != nil {
		staging = opts.staging
	}
	tx := readTransaction(root)
	protected := txBool(tx, "dataPrepared")
	launched := !protected
	if protected {
		reportProgress(opts, 82, "正在启动新版应用…", false)
		healthy, reason := probeVersionHealth(root, targetVersion, diagnosis.AttemptID, diagnosis.DataDir,
			probeOptions{requireWindow: true, keepRunning: launchOnFinish, progress: opts})
		if !healthy {
			reportProgress(opts, 82, "新版未能正常启动，正在恢复旧版…", true)
			return failPath(root, diagnosis, "页面验收失败："+reason, targetVersion)
		}
		launched = true
		if !launchOnFinish {
			reportProgress(opts, 90, "正在确认升级后的数据…", false)
			if err := acceptData(root); err != nil {
				reportProgress(opts, 88, "数据提交失败，正在自动回滚…", true)
				return failPath(root, diagnosis, "数据验收提交失败："+err.Error(), targetVersion)
			}
		}
	}
	reportProgress(opts, 94, "正在完成版本切换与清理…", false)
	if err := refreshRootArtifacts(root, staging); err != nil {
		reportProgress(opts, 94, "切换收尾失败，正在回滚…", true)
		return failPath(root, diagnosis, "刷新根目录组件失败："+err.Error(), targetVersion)
	}
	if !protected && launchOnFinish {
		logUpdate(root, "健康验收通过，拉起正式界面")
		launched = launchGUI(root)
	}
	if !launched {
		reportProgress(opts, 94, "新版未能打开，正在恢复旧版…", true)
		return failPath(root, diagnosis, "拉起新版本失败：新版未能拉起", targetVersion)
	}
	_ = confirmVersion(root, targetVersion)
	if staging != "" && isInside(staging, selfExePath()) {
		_ = os.Remove(filepath.Join(staging, "manifest.json"))
	} else if staging != "" {
		_ = os.RemoveAll(staging)
	}
	cleanupOldExecutables(filepath.Join(root, "updater"))
	cleanupOldExecutables(root)
	_ = updateTransaction(root, stageCommitted, map[string]any{"currentVersion": targetVersion})
	pruned := confirmablePrune(root, 2)
	logUpdate(root, fmt.Sprintf("换装成功！清理历史版本：%v", pruned))
	finishDiagnosis(root, targetVersion, diagnosis)
	// 提交即终态：指针与相容记录已落 current.json，事务档案使命结束
	clearTransaction(root)
	reportProgress(opts, 100, "新版本已就绪", false)
	return true
}

func isInside(parent, child string) bool {
	return hostkit.IsUnderPath(child, parent)
}

func selfExePath() string {
	exe, _ := os.Executable()
	return exe
}

func launchGUI(root string) bool {
	candidates := []string{}
	state, _ := readCurrentState(root)
	if version := stateString(state, "version"); version != "" {
		candidates = append(candidates, getVersionDir(root, version))
	}
	candidates = append(candidates, root)
	for _, dir := range candidates {
		exe := filepath.Join(dir, appName+".exe")
		if !fileExists(exe) {
			continue
		}
		spawnDetached(exe, nil, root)
		return true
	}
	return false
}

func spawnDetached(exe string, args []string, root string) {
	cmd := newDetachedCommand(exe, args, root)
	_ = cmd.Start()
}

func relaunchPrevious(root, version string) {
	logUpdate(root, "尝试拉起旧版本")
	candidates := []string{}
	if version != "" {
		candidates = append(candidates, getVersionDir(root, version))
	}
	state, _ := readCurrentState(root)
	if previous := stateString(state, "previousVersion"); previous != "" {
		candidates = append(candidates, getVersionDir(root, previous))
	}
	for _, dir := range candidates {
		exe := filepath.Join(dir, appName+".exe")
		if !fileExists(exe) {
			continue
		}
		spawnDetached(exe, nil, root)
		return
	}
}

func failPath(root string, diagnosis *diagnosis, errorText string, launchedVersion string) bool {
	logUpdate(root, "换装故障："+errorText+"，执行回滚...")
	tx := readTransaction(root)
	if txBool(tx, "dataAccepted") {
		diagnosis.Success = false
		diagnosis.DataPreserved = true
		diagnosis.Stage = "accepted_failure"
		message := errorText
		diagnosis.Error = &message
		writeDiagnosis(root, *diagnosis)
		return false
	}
	if txBool(tx, "dataPrepared") {
		if err := rollbackData(root, true); err != nil {
			errorText = fmt.Sprintf("%s；数据恢复未完成，已保留现场：%v", errorText, err)
			_ = updateTransaction(root, stageRecoveryRequired, map[string]any{"error": errorText})
			diagnosis.Success = false
			diagnosis.DataPreserved = true
			diagnosis.Stage = stageRecoveryRequired
			message := errorText
			diagnosis.Error = &message
			writeDiagnosis(root, *diagnosis)
			return false
		}
	} else if txString(tx, "dataDir") != "" {
		if err := abortPreparation(root, txString(tx, "dataDir")); err != nil {
			_ = updateTransaction(root, stageRecoveryRequired, map[string]any{
				"error": fmt.Sprintf("恢复点准备未结束：%v", err)})
			return false
		}
	}
	targetVersion := diagnosis.TargetVersion
	pointer := launchedVersion
	if pointer == "" {
		pointer = currentVersionOf(root)
	}
	if targetVersion != "" && pointer == targetVersion {
		if abortVersion(root, targetVersion) {
			logUpdate(root, fmt.Sprintf("已撤下未通过验收的版本 %s，指针交还上一有效版本", targetVersion))
		} else {
			logUpdate(root, fmt.Sprintf("未能交还版本指针（目标 %s 无可用回退版本）", targetVersion))
		}
	}
	_ = updateTransaction(root, stageRolledBack, map[string]any{"error": errorText, "relaunchPrevious": true})
	// 换装失败登记：交出 .swap-failed，直到新暂存包出现前不再自动换装
	_ = os.WriteFile(filepath.Join(txDataDir(root), ".swap-failed"),
		[]byte(fmt.Sprintf("更新未完成 target=%s\n", targetVersion)), 0o644)
	if txBool(tx, "dataPrepared") {
		if err := finishRollback(root); err != nil {
			errorText = fmt.Sprintf("%s；程序与数据恢复尚未完成：%v", errorText, err)
			_ = updateTransaction(root, stageRecoveryRequired, map[string]any{
				"error": errorText, "relaunchPrevious": false})
			diagnosis.Success = false
			diagnosis.DataPreserved = true
			diagnosis.Stage = stageRecoveryRequired
			message := errorText
			diagnosis.Error = &message
			writeDiagnosis(root, *diagnosis)
			return false
		}
	}
	message := errorText
	diagnosis.Success = false
	diagnosis.Error = &message
	diagnosis.Stage = stageRolledBack
	diagnosis.EndTime = float64(time.Now().UnixNano()) / 1e9
	writeDiagnosis(root, *diagnosis)
	return false
}

func txDataDir(root string) string {
	tx := readTransaction(root)
	if dir := txString(tx, "dataDir"); dir != "" {
		return dir
	}
	return filepath.Join(root, dataDirName)
}

func recoverInterruptedUpdate(root string) error {
	tx := readTransaction(root)
	if tx == nil {
		return nil
	}
	if txString(tx, "attemptId") == "" {
		return errors.New("更新事务缺少有效标识")
	}
	switch {
	case txBool(tx, "dataRollbackReleased"):
		// 已释放=数据已还原且保护解除，事务完结；指针归启动链相容性校验管
		if phase := txString(tx, "dataRecoveryPhase"); phase != "" && phase != "restored" {
			return errors.New("更新恢复相位无法证明完成，已停止启动并保留数据")
		}
		if err := finishRollback(root); err != nil {
			return err
		}
		clearTransaction(root)
		return nil
	case txBool(tx, "dataAccepted"):
		if err := acceptData(root); err != nil {
			return err
		}
		compatible := findCompatibleVersion(root)
		if compatible == "" {
			return errors.New("缺少与当前数据相容的程序，数据已保留；请重新解压已验收版本")
		}
		if err := confirmVersion(root, compatible); err != nil {
			return err
		}
		_ = updateTransaction(root, stageCommitted, map[string]any{"currentVersion": compatible})
		finishDiagnosis(root, compatible, nil)
		clearTransaction(root)
		return nil
	case txBool(tx, "dataPrepared"):
		if txBool(tx, "launchPending") {
			children := txChildren(tx)
			for _, child := range children {
				entry, _ := child.(map[string]any)
				pid, _ := entry["pid"].(float64)
				if pid > 0 && pidAlive(int(pid)) {
					return errors.New("验收进程仍在运行，保留更新数据保护")
				}
			}
			_ = updateTransaction(root, txString(tx, "stage"), map[string]any{"launchPending": false})
		}
		seed := &diagnosis{
			AttemptID: txString(tx, "attemptId"), TargetVersion: txString(tx, "targetVersion"),
			SourceVersion: txString(tx, "sourceVersion"), DataDir: txString(tx, "dataDir"),
		}
		failPath(root, seed, "上次更新中断，恢复原程序与数据", "")
		current := readTransaction(root)
		if !txBool(current, "dataRollbackReleased") || txString(current, "stage") != stageRolledBack ||
			currentVersionOf(root) != txString(current, "sourceVersion") ||
			fileExists(markerPath(txString(current, "dataDir"))) {
			return errors.New("更新恢复尚未完成，原始快照与故障数据均已保留，请查看更新诊断")
		}
		clearTransaction(root)
		return nil
	case txString(tx, "dataDir") != "":
		dataDir := txString(tx, "dataDir")
		marker, err := readMarker(dataDir)
		if err != nil {
			return err
		}
		if marker == nil {
			// 无准备标记=数据从未进入保护，事务只是残壳；指针归属由启动链相容校验管
			clearTransaction(root)
			return nil
		}
		if err := abortPreparation(root, dataDir); err != nil {
			return err
		}
		clearTransaction(root)
		return nil
	}
	return nil
}

func findCompatibleVersion(root string) string {
	compatibility, err := readDataCompatibility(root)
	if err != nil || compatibility == nil {
		return ""
	}
	dataDir, _ := compatibility["dataDir"].(string)
	schemaValue, schemaOK := compatibility["schemaVersion"].(float64)
	if !schemaOK || dataDir == "" {
		return ""
	}
	allowed := map[string]bool{}
	if versions, ok := compatibility["versions"].([]any); ok {
		for _, item := range versions {
			if text, ok := item.(string); ok {
				allowed[text] = true
			}
		}
	}
	dbPath := dbPathOf(dataDir)
	if !fileExists(dbPath) {
		return ""
	}
	if version, err := hostkit.ReadSQLiteUserVersion(dbPath); err != nil || int64(version) != int64(schemaValue) {
		return "" // 数据结构已变化：拒绝选择未经相容验收的程序
	}
	state, _ := readCurrentState(root)
	for _, candidate := range []string{stateString(state, "version"), stateString(state, "lastKnownGood"),
		stateString(state, "previousVersion")} {
		if candidate != "" && hostkit.IsVersionValid(root, candidate) && allowed[candidate] {
			return candidate
		}
	}
	installed := []string{}
	for _, version := range hostkit.ListInstalledVersions(root) {
		if allowed[version] {
			installed = append(installed, version)
		}
	}
	if len(installed) == 0 {
		return ""
	}
	best, bestTime := "", time.Time{}
	for _, version := range installed {
		if info, err := os.Stat(getVersionDir(root, version)); err == nil && info.ModTime().After(bestTime) {
			best, bestTime = version, info.ModTime()
		}
	}
	return best
}

var _ = sha256.Sum256
var _ = hex.EncodeToString
var _ = json.Marshal
var _ = io.Discard
