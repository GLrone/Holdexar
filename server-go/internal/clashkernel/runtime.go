package clashkernel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"holdexar/hostkit"
	"holdexar/server-go/internal/clashcfg"
)

type Status struct {
	Running         bool
	Port            int
	EntryReady      bool
	ConfigPath      string
	ControllerURL   string
	SubscriptionURL string
}

type Runtime struct {
	mu              sync.Mutex
	Process         *KernelProcess
	Port            int
	ConfigPath      string
	ControllerURL   string
	Secret          string
	SubscriptionURL string
	ProbeLanes      []clashcfg.ProbeLane
	startupText     string
	EntryReady      bool
}

func (r *Runtime) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statusLocked()
}

func (r *Runtime) statusLocked() Status {
	running := r.Process != nil && r.Process.Running()
	return Status{
		Running:         running,
		Port:            r.portIf(running),
		EntryReady:      running && r.EntryReady && r.entryListeningLocked(),
		ConfigPath:      r.ConfigPath,
		ControllerURL:   r.controllerIf(running),
		SubscriptionURL: r.subscriptionIf(running),
	}
}

func (r *Runtime) portIf(running bool) int {
	if !running {
		return 0
	}
	return r.Port
}

func (r *Runtime) controllerIf(running bool) string {
	if !running {
		return ""
	}
	return r.ControllerURL
}

func (r *Runtime) subscriptionIf(running bool) string {
	if !running {
		return ""
	}
	return r.SubscriptionURL
}

func (r *Runtime) EntryListening() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entryListeningLocked()
}

func (r *Runtime) entryListeningLocked() bool {
	return r.Process.Running() && r.Port > 0 && mixedPortReady(r.Process, r.Port)
}

func mixedPortReady(proc *KernelProcess, port int) bool {
	return PortOwnedByProcess(port, uint32(proc.Pid())) && PortListening(port)
}

func (r *Runtime) WaitMixedPort(timeout time.Duration) bool {
	r.mu.Lock()
	proc := r.Process
	port := r.Port
	r.mu.Unlock()
	return waitMixedPortFor(proc, port, timeout)
}

func waitMixedPortFor(proc *KernelProcess, port int, timeout time.Duration) bool {
	if port <= 0 {
		return false
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for proc.Running() && time.Now().Before(deadline) {
		if mixedPortReady(proc, port) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

type StartOptions struct {
	RestartIfChanged  bool
	ForceRestart      bool
	InjectLanes       bool
	SubscriptionURL   string
	MixedPort         int
	AllocateMixedPort bool
	BundledDir        string
}

func readConfigFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func writeConfigFile(path, text string) error {
	if err := hostkit.AtomicWriteFile(path, []byte(text), 0o644); err != nil {
		return fmt.Errorf("运行配置落盘失败：%w", err)
	}
	return nil
}

func rotateKernelLog(logPath string, maxBytes int64) {
	if logPath == "" || maxBytes <= 0 {
		return
	}
	info, err := os.Stat(logPath)
	if err != nil || info.Size() < maxBytes {
		return
	}
	backup := logPath + ".1"
	_ = os.Remove(backup)
	_ = os.Rename(logPath, backup)
}

// Start 预检通过后才落盘拉起，混合口必须由新进程持有（动态端口自动重试）。
func (r *Runtime) Start(exePath, configPath string, opts StartOptions) (Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.startLocked(exePath, configPath, opts, 0)
}

func (r *Runtime) startLocked(exePath, configPath string, opts StartOptions, retry int) (Status, error) {
	running := r.statusLocked().Running
	if running && !opts.ForceRestart {
		diskText := readConfigFile(configPath)
		if err := clashcfg.ValidateExecutionConfigText(diskText); err != nil {
			return Status{}, err
		}
		if !opts.RestartIfChanged {
			target := strings.TrimSpace(opts.SubscriptionURL)
			if target == "" || r.SubscriptionURL == target {
				return r.statusLocked(), nil
			}
		} else {
			if r.ConfigPath == configPath &&
				clashcfg.ConfigUnchanged(r.startupText, diskText) &&
				(opts.MixedPort == 0 || r.Port == opts.MixedPort) &&
				!opts.AllocateMixedPort {
				return r.statusLocked(), nil
			}
		}
	}
	configText := readConfigFile(configPath)
	selectedPort := 0
	if opts.AllocateMixedPort {
		port, err := clashcfg.FreeLocalPort()
		if err != nil {
			return Status{}, err
		}
		selectedPort = port
	} else {
		selectedPort = opts.MixedPort
	}
	if selectedPort > 0 {
		configText = clashcfg.PinMixedPort(configText, selectedPort)
	}
	configText = clashcfg.StripTunSection(configText)
	if opts.InjectLanes {
		configText = clashcfg.InjectProbeLanes(configText, clashcfg.ProbeLaneOptions{})
	}
	controllerURL, controllerSecret := clashcfg.ResolveController(configText)
	text := clashcfg.WithControllerSecret(configText, controllerSecret)
	workDir := filepath.Dir(configPath)
	if err := ValidateConfigText(exePath, text, workDir); err != nil {
		return Status{}, err
	}
	if opts.BundledDir != "" {
		EnsureKernelFiles(workDir, opts.BundledDir)
	}
	if running || r.Process != nil {
		r.stopLocked()
	}
	_, _ = KillOrphanKernelsExclude(KernelFilename(), configPath, uint32(r.processPidLocked()))
	if err := writeConfigFile(configPath, text); err != nil {
		return Status{}, err
	}
	if err := ConfirmConfigText(configPath, text); err != nil {
		return Status{}, err
	}

	r.Port = clashcfg.ParseMixedPort(text)
	// 控制器经命令行参数下发：优先级高于配置文件，文件与命令行用同一密钥。
	r.ControllerURL, r.Secret = controllerURL, controllerSecret
	controllerAddr := strings.TrimPrefix(controllerURL, "http://")
	r.ProbeLanes, _ = clashcfg.ParseProbeLanes(text)
	r.ConfigPath = configPath
	r.SubscriptionURL = strings.TrimSpace(opts.SubscriptionURL)
	r.startupText = text
	const maxKernelLogBytes int64 = 5 << 20
	logPath := filepath.Join(workDir, "kernel.log")
	rotateKernelLog(logPath, maxKernelLogBytes)
	proc, err := Spawn(exePath, []string{
		"-f", configPath, "-d", workDir,
		"-ext-ctl", controllerAddr, "-secret", r.Secret,
	}, logPath)
	if err != nil {
		r.stopLocked()
		return Status{}, err
	}
	r.Process = proc
	r.EntryReady = waitMixedPortFor(proc, r.Port, 0)
	if !r.EntryReady {
		failedPort := r.Port
		r.stopLocked()
		if opts.AllocateMixedPort && retry < 3 {
			return r.startLocked(exePath, configPath, opts, retry+1)
		}
		return Status{}, fmt.Errorf("代理入口未由内核进程监听：%d", failedPort)
	}
	return r.statusLocked(), nil
}

func (r *Runtime) ProcessPid() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.processPidLocked()
}

func (r *Runtime) processPidLocked() int {
	if r.Process == nil {
		return 0
	}
	return r.Process.Pid()
}

func (r *Runtime) RunningSubscriptionIs(subURL string) bool {
	target := strings.TrimSpace(subURL)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statusLocked().Running && r.SubscriptionURL != "" && target != "" &&
		r.SubscriptionURL == target
}

func (r *Runtime) Stop() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopLocked()
}

func (r *Runtime) stopLocked() Status {
	if r.Process != nil {
		r.Process.Stop()
	}
	r.Process = nil
	r.ControllerURL = ""
	r.Secret = ""
	r.SubscriptionURL = ""
	r.ProbeLanes = nil
	r.startupText = ""
	r.Port = 0
	r.EntryReady = false
	return r.statusLocked()
}

func poolProbePortsLocked(doc map[string]any, existing []clashcfg.ProbeLane) []int {
	const lo = clashcfg.PoolProbeLanePortBase
	const hi = clashcfg.PoolProbeLanePortBase + clashcfg.PoolProbeLanePortSpan
	var ports []int
	if listeners, ok := doc["listeners"].([]any); ok {
		for _, entry := range listeners {
			em, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			name, _ := em["name"].(string)
			proxy, _ := em["proxy"].(string)
			if !strings.HasPrefix(name, clashcfg.ProbeLaneGroupPrefix) || !strings.HasPrefix(proxy, clashcfg.ProbeLaneGroupPrefix) {
				continue
			}
			var port int
			switch v := em["port"].(type) {
			case int:
				port = v
			case int64:
				port = int(v)
			}
			if port >= lo && port < hi {
				ports = append(ports, port)
			}
		}
	}
	if len(ports) > 0 {
		return ports
	}
	for _, lane := range existing {
		if lane.Port >= lo && lane.Port < hi {
			ports = append(ports, lane.Port)
		}
	}
	return ports
}

// runningKernelText 预检热重载配置并返回写盘前原文件内容供拒载回滚。
func (r *Runtime) runningKernelText(configPath string, mixedPort int, exePath string) (string, string, error) {
	prevFileText := ""
	if raw, err := os.ReadFile(configPath); err == nil {
		prevFileText = string(raw)
	}
	text := prevFileText
	doc, err := clashcfg.LoadYAML(text)
	if err != nil {
		return "", "", &ReloadRejectedError{Detail: fmt.Sprintf("新配置不是合法 YAML：%s", err)}
	}
	if !clashcfg.Truthy(doc["proxies"]) && !clashcfg.Truthy(doc["proxy-providers"]) {
		return "", "", &ReloadRejectedError{Detail: "新配置没有 proxies / proxy-providers 段"}
	}
	probeOpts := clashcfg.ProbeLaneOptions{}
	if poolPorts := poolProbePortsLocked(doc, r.ProbeLanes); len(poolPorts) > 0 {
		probeOpts = clashcfg.ProbeLaneOptions{
			PortBase: clashcfg.PoolProbeLanePortBase,
			PortSpan: clashcfg.PoolProbeLanePortSpan,
			PinPorts: poolPorts,
		}
	}
	text = clashcfg.InjectProbeLanes(text, probeOpts)
	if mixedPort > 0 {
		text = clashcfg.PinMixedPort(text, mixedPort)
	}
	text = clashcfg.StripTunSection(text)
	if r.Secret != "" {
		text = clashcfg.WithControllerSecret(text, r.Secret)
	}
	if exePath != "" {
		if err := ValidateConfigText(exePath, text, filepath.Dir(configPath)); err != nil {
			return "", "", &ReloadRejectedError{Detail: err.Error()}
		}
	} else {
		if err := clashcfg.ValidateExecutionConfigText(text); err != nil {
			return "", "", &ReloadRejectedError{Detail: err.Error()}
		}
	}
	if err := writeConfigFile(configPath, text); err != nil {
		return "", "", err
	}
	return text, prevFileText, nil
}

type EnsureRunningOptions struct {
	SubscriptionURL   string
	MixedPort         int
	AllocateMixedPort bool
	ForceRestart      bool
	InjectLanes       bool
}

type EnsureRunResult struct {
	Status   Status
	Started  bool
	Reloaded bool
}

// EnsureRunning 在跑时走热重载，被拒回滚磁盘并保留运行态，通路/校验故障才重启。
func (r *Runtime) EnsureRunning(exePath, configPath string, opts EnsureRunningOptions) (EnsureRunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ensureRunningLocked(exePath, configPath, opts)
}

func (r *Runtime) ensureRunningLocked(exePath, configPath string, opts EnsureRunningOptions) (EnsureRunResult, error) {
	subURL := strings.TrimSpace(opts.SubscriptionURL)
	running := r.Process != nil && r.Process.Running()
	if running && opts.AllocateMixedPort {
		if r.entryListeningLocked() {
			opts.MixedPort = r.Port
			opts.AllocateMixedPort = false
		} else {
			status, err := r.startLocked(exePath, configPath, StartOptions{
				SubscriptionURL: subURL, AllocateMixedPort: true, ForceRestart: true, InjectLanes: opts.InjectLanes,
			}, 0)
			return EnsureRunResult{Status: status, Started: err == nil}, err
		}
	}
	if !running {
		status, err := r.startLocked(exePath, configPath, StartOptions{
			SubscriptionURL: subURL, MixedPort: opts.MixedPort,
			AllocateMixedPort: opts.AllocateMixedPort, InjectLanes: opts.InjectLanes,
		}, 0)
		return EnsureRunResult{Status: status, Started: err == nil}, err
	}
	if opts.ForceRestart {
		status, err := r.startLocked(exePath, configPath, StartOptions{
			SubscriptionURL: subURL, MixedPort: opts.MixedPort,
			AllocateMixedPort: opts.AllocateMixedPort, ForceRestart: true, InjectLanes: opts.InjectLanes,
		}, 0)
		return EnsureRunResult{Status: status, Started: err == nil}, err
	}

	candidateText := readConfigFile(configPath)
	if err := clashcfg.ValidateExecutionConfigText(candidateText); err != nil {
		return EnsureRunResult{}, err
	}
	sameSub := subURL != "" && r.SubscriptionURL == subURL
	if sameSub && r.ConfigPath == configPath &&
		(opts.MixedPort == 0 || r.Port == opts.MixedPort) &&
		r.entryListeningLocked() &&
		clashcfg.ConfigUnchanged(r.startupText, candidateText) {
		return EnsureRunResult{Status: r.statusLocked()}, nil
	}

	prevFileText := ""
	wrote := false
	injected, prevFileText, prepErr := r.runningKernelText(configPath, opts.MixedPort, exePath)
	if prepErr != nil {
		return EnsureRunResult{}, prepErr
	}
	wrote = true
	if err := ConfirmConfigText(configPath, injected); err != nil {
		r.rollbackConfig(configPath, prevFileText, wrote)
		return EnsureRunResult{}, fmt.Errorf("%w", &ReloadRejectedError{Detail: err.Error()})
	}
	controller := NewController(r.ControllerURL, r.Secret)
	if err := controller.PutConfigsForce(configPath); err != nil {
		if _, isRejected := err.(*ReloadRejectedError); isRejected {
			r.rollbackConfig(configPath, prevFileText, wrote)
			return EnsureRunResult{}, err
		}
		r.stopLocked()
		status, startErr := r.startLocked(exePath, configPath, StartOptions{
			SubscriptionURL: subURL, MixedPort: opts.MixedPort,
			AllocateMixedPort: opts.AllocateMixedPort, InjectLanes: opts.InjectLanes,
		}, 0)
		return EnsureRunResult{Status: status, Started: startErr == nil}, startErr
	}
	if err := VerifyReloaded(controller, injected, r.Process.Pid()); err != nil {
		r.stopLocked()
		status, startErr := r.startLocked(exePath, configPath, StartOptions{
			SubscriptionURL: subURL, MixedPort: opts.MixedPort,
			AllocateMixedPort: opts.AllocateMixedPort, InjectLanes: opts.InjectLanes,
		}, 0)
		return EnsureRunResult{Status: status, Started: startErr == nil}, startErr
	}

	r.ConfigPath = configPath
	r.startupText = injected
	r.Port = clashcfg.ParseMixedPort(injected)
	r.ProbeLanes, _ = clashcfg.ParseProbeLanes(injected)
	if subURL != "" {
		r.SubscriptionURL = subURL
	}
	r.EntryReady = true
	return EnsureRunResult{Status: r.statusLocked(), Reloaded: true}, nil
}

// rollbackConfig 恢复写入前原配置（新建则删除），保持运行中内核不变。
func (r *Runtime) rollbackConfig(configPath, prevFileText string, wrote bool) {
	if !wrote {
		return
	}
	if prevFileText != "" {
		_ = os.WriteFile(configPath, []byte(prevFileText), 0o644)
	} else {
		_ = os.Remove(configPath)
	}
}
