//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"holdexar/hostkit"
)

const (
	waitPIDTimeout    = 15 * time.Second
	registrationWait  = 3 * time.Second
	probePollInterval = 150 * time.Millisecond
	probeHTTPTimeout  = 2 * time.Second
	defaultServerPort = 28765
)

type options struct {
	staging         string
	target          string
	targetVersion   string
	sourceVersion   string
	attemptID       string
	startedAttempt  string
	dataDir         string
	waitPID         int
	skipHealthCheck bool
	noLaunch        bool
	recoverOnly     bool
	showProgressUI  bool
	onProgress      func(percent int, stage string, rollback bool)
}

func reportDataProtocol(argv []string) bool {
	for _, arg := range argv {
		if arg == "--update-protocol" {
			payload := []byte(`{"updateDataProtocol":1}`)
			if path := os.Getenv(envPrefix + "UPDATE_PROTOCOL_RESULT"); path != "" {
				_ = os.WriteFile(path, payload, 0o600)
			} else {
				_, _ = fmt.Fprintln(os.Stdout, string(payload))
			}
			return true
		}
	}
	return false
}

func logUpdate(root, message string) {
	line := time.Now().Format("2006-01-02 15:04:05") + " [更新宿主] " + message
	fmt.Println(line)
	logs := filepath.Join(root, "logs")
	if err := os.MkdirAll(logs, 0o755); err == nil {
		file, err := os.OpenFile(filepath.Join(logs, "update.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			_, _ = file.WriteString(line + "\n")
			_ = file.Close()
		}
	}
}

type diagnosis struct {
	AttemptID       string  `json:"attemptId"`
	TargetVersion   string  `json:"targetVersion"`
	SourceVersion   string  `json:"sourceVersion"`
	PreviousVersion string  `json:"previousVersion,omitempty"`
	CurrentVersion  string  `json:"currentVersion,omitempty"`
	Notes           string  `json:"notes,omitempty"`
	DataDir         string  `json:"dataDir"`
	StartTime       float64 `json:"startTime"`
	Stage           string  `json:"stage"`
	Success         bool    `json:"success"`
	Error           *string `json:"error"`
	EndTime         float64 `json:"endTime,omitempty"`
	Acknowledged    bool    `json:"acknowledged,omitempty"`
	DataPreserved   bool    `json:"dataPreserved,omitempty"`
}

func writeDiagnosis(root string, record diagnosis) {
	payload, err := json.MarshalIndent(record, "", "  ")
	if err == nil {
		logs := filepath.Join(root, "logs")
		if os.MkdirAll(logs, 0o755) == nil {
			_ = os.WriteFile(filepath.Join(logs, "update-diagnosis.json"), payload, 0o644)
		}
	}
}

func finishDiagnosis(root string, currentVersion string, record *diagnosis) {
	if record == nil {
		tx := readTransaction(root)
		record = &diagnosis{
			AttemptID: txString(tx, "attemptId"), TargetVersion: txString(tx, "targetVersion"),
			SourceVersion: txString(tx, "sourceVersion"), DataDir: txString(tx, "dataDir"),
		}
	}
	record.CurrentVersion = currentVersion
	record.Stage = stageCommitted
	record.Success = true
	record.EndTime = float64(time.Now().UnixNano()) / 1e9
	if currentVersion != record.TargetVersion {
		record.Stage = "accepted_failure"
		record.Success = false
		message := "已保留已接受数据，当前使用相容版本"
		record.Error = &message
	}
	writeDiagnosis(root, *record)
}

func validateRoot(root string) error {
	if strings.EqualFold(filepath.Base(filepath.Dir(root)), versionsDir) {
		if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(root)), stateDirName, currentStateFile)); err == nil {
			return errors.New("更新目标不能是版本目录内部")
		}
	}
	return nil
}

func waitProcessExit(pid int, timeout time.Duration) bool {
	if pid <= 0 {
		return true
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(handle)
	event, err := windows.WaitForSingleObject(handle, uint32(max(timeout, 0)/time.Millisecond))
	return err == nil && event == windows.WAIT_OBJECT_0
}

func resolveDefaultRoot() string {
	exe, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	dir := filepath.Dir(exe)
	if strings.EqualFold(filepath.Base(dir), "updater") {
		return filepath.Dir(dir)
	}
	return dir
}

func alert(message string) {
	messageBox(0, message, appName, 0x10)
}

func failureNotice(tx map[string]any, attempt, current string) string {
	if attempt != "" && txString(tx, "attemptId") == attempt &&
		current != "" && current == txString(tx, "sourceVersion") &&
		txString(tx, "stage") == stageRolledBack && txString(tx, "dataRecoveryPhase") == "restored" &&
		txBool(tx, "dataRollbackReleased") && !txBool(tx, "dataAccepted") {
		return "更新未完成。已恢复到 v" + current + " 和更新前的数据。\n若应用没有自动打开，请重新打开 Holdexar。"
	}
	return "更新未完成。请保留程序和数据目录，查看诊断说明后再试。"
}

func main() {
	argv := os.Args[1:]
	if reportDataProtocol(argv) {
		return
	}
	opts := &options{}
	flags := flag.NewFlagSet("UpdateHost", flag.ContinueOnError)
	flags.StringVar(&opts.staging, "staging", "", "更新载荷暂存目录")
	flags.BoolVar(&opts.recoverOnly, "recover-only", false, "恢复安装目录中断的更新事务")
	flags.StringVar(&opts.target, "target", "", "安装根目录")
	flags.StringVar(&opts.targetVersion, "target-version", "", "目标版本号")
	flags.StringVar(&opts.sourceVersion, "source-version", "", "源版本号")
	flags.StringVar(&opts.attemptID, "attempt-id", "", "更新尝试唯一 ID")
	flags.StringVar(&opts.dataDir, "data-dir", "", "用户数据目录")
	flags.IntVar(&opts.waitPID, "wait-pid", 0, "等待退出的进程 PID")
	flags.BoolVar(&opts.skipHealthCheck, "skip-health-check", false, "跳过健康检查")
	flags.BoolVar(&opts.noLaunch, "no-launch", false, "完成后不自动拉起")
	flags.BoolVar(&opts.showProgressUI, "show-progress-ui", false, "显式开启原生换装进度窗")
	if err := flags.Parse(argv); err != nil {
		os.Exit(1)
	}
	root := opts.target
	if root == "" {
		if env := strings.TrimSpace(os.Getenv(envPrefix + "INSTALL_ROOT")); env != "" {
			root = env
		} else {
			root = resolveDefaultRoot()
		}
	}
	root = hostkit.CanonicalPath(root)
	if opts.recoverOnly {
		if err := validateRoot(root); err != nil {
			fmt.Fprintf(os.Stderr, "更新恢复未完成，数据保护已保留：%v\n", err)
			os.Exit(1)
		}
		release, err := acquireSwapMutex()
		if err != nil {
			fmt.Fprintf(os.Stderr, "更新恢复未完成，数据保护已保留：%v\n", err)
			os.Exit(1)
		}
		err = recoverInterruptedUpdate(root)
		release()
		if err != nil {
			fmt.Fprintf(os.Stderr, "更新恢复未完成，数据保护已保留：%v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if opts.staging == "" {
		fmt.Fprintln(os.Stderr, "必须提供 --staging 或 --recover-only")
		os.Exit(1)
	}
	opts.staging = hostkit.CanonicalPath(opts.staging)
	if opts.dataDir != "" {
		opts.dataDir = hostkit.CanonicalPath(opts.dataDir)
	}

	release, err := acquireSwapMutex()
	if err != nil {
		logUpdate(root, "更新未开始："+err.Error())
		alert("[更新] 本次更新未完成。已有更新正在进行。\n\n详情见 " + filepath.Join(root, "logs", "update-diagnosis.json"))
		os.Exit(1)
	}
	var progressUI *swapProgressUI
	wantUI := opts.showProgressUI || (!opts.noLaunch && os.Getenv("CI") != "1" && os.Getenv(envPrefix+"NO_DIALOG") != "1")
	if wantUI {
		progressUI = startSwapProgressUI(opts.sourceVersion, opts.targetVersion)
		opts.onProgress = func(percent int, stage string, rollback bool) {
			progressUI.Update(percent, stage, rollback)
		}
	}
	ok := executeUpdate(root, opts)
	progressUI.Close()
	if !ok {
		notice := failureNotice(readTransaction(root), opts.startedAttempt, currentVersionOf(root))
		release()
		alert(notice + "\n\n诊断说明\n" + filepath.Join(root, "logs", "update-diagnosis.json"))
		os.Exit(1)
	}
	release()
	os.Exit(0)
}
