//go:build windows

package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStartupWindowBounds(t *testing.T) {
	for _, tt := range []struct {
		name string
		work rect
		dpi  uint32
		want rect
	}{
		{"1080p", rect{0, 0, 1920, 1040}, 96, rect{240, 90, 1680, 950}},
		{"125%", rect{0, 0, 1920, 1040}, 120, rect{160, 30, 1760, 1010}},
		{"150%", rect{0, 0, 2560, 1528}, 144, rect{320, 119, 2240, 1409}},
		{"175%", rect{0, 0, 2560, 1528}, 168, rect{160, 42, 2400, 1486}},
		{"portrait top", rect{0, -1920, 1080, 0}, 96, rect{24, -1560, 1056, -360}},
		{"secondary left", rect{-2560, 72, 0, 1600}, 144, rect{-2240, 191, -320, 1481}},
		{"taskbar left", rect{72, 0, 1920, 1080}, 96, rect{303, 110, 1689, 970}},
		{"720p", rect{0, 40, 1280, 720}, 96, rect{24, 61, 1256, 699}},
		{"small high DPI", rect{-1024, 72, 0, 600}, 192, rect{-992, 88, -32, 583}},
		{"4K", rect{0, 0, 3840, 2120}, 96, rect{960, 460, 2880, 1660}},
		{"4K 200%", rect{0, 0, 3840, 2120}, 192, rect{480, 200, 3360, 1920}},
		{"4K 250%", rect{0, 0, 3840, 2120}, 240, rect{320, 60, 3520, 2060}},
		{"ultrawide", rect{0, 0, 5120, 1400}, 96, rect{1600, 175, 3520, 1225}},
		{"300%", rect{0, 0, 3840, 2120}, 288, rect{72, 66, 3768, 2054}},
		{"no DPI", rect{0, 0, 1920, 1040}, 0, rect{240, 90, 1680, 950}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := startupWindowBounds(tt.work, tt.dpi); got != tt.want {
				t.Fatalf("startupWindowBounds = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestWindowTrackMinimumFitsStartupWindow(t *testing.T) {
	for _, tt := range []struct {
		name          string
		work          rect
		dpi           uint32
		width, height int32
	}{
		{"large", rect{0, 0, 2560, 1528}, 144, 960, 600},
		{"short", rect{0, 72, 1024, 600}, 192, 960, 495},
		{"narrow", rect{-800, 0, 0, 1080}, 96, 752, 600},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if width, height := windowTrackMinimum(tt.work, tt.dpi); width != tt.width || height != tt.height {
				t.Fatalf("windowTrackMinimum = %dx%d, want %dx%d", width, height, tt.width, tt.height)
			}
		})
	}
}

func TestPortFreeAndNegotiate(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	taken := listener.Addr().(*net.TCPAddr).Port
	if portFree(taken) {
		t.Fatalf("端口 %d 已被占用却判为空闲", taken)
	}
	free := taken + 1
	for !portFree(free) {
		free++
	}
	if !portFree(free) {
		t.Fatalf("端口 %d 空闲却判为占用", free)
	}
}

func TestNegotiatePortsSkipsForeignPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	taken := listener.Addr().(*net.TCPAddr).Port
	cfg := &options{
		appName:    "Holdexar",
		serverPort: taken,
		lockPort:   taken + 100,
		portFree:   portFree,
	}
	log := &hostLog{}
	negotiatePorts(cfg, log)
	if cfg.serverPort == taken {
		t.Fatal("外来占用端口未避让")
	}
	if !cfg.portFree(cfg.serverPort) {
		t.Fatalf("协商端口 %d 仍被占用", cfg.serverPort)
	}
}

func TestHealthIdentityRequiresDataDir(t *testing.T) {
	dir := t.TempDir()
	cfg := &options{appName: "Holdexar", dataDir: dir, portFree: portFree}
	payload := &healthSnapshot{Status: "ok", App: "Holdexar", PID: 1, DataDir: dir}
	if !identityMatches(payload, cfg) {
		t.Fatal("同应用同目录应判为本应用")
	}
	payload.DataDir = filepath.Join(dir, "other")
	if identityMatches(payload, cfg) {
		t.Fatal("不同数据目录不得判为本应用")
	}
	payload.DataDir = dir
	payload.App = "Other"
	if identityMatches(payload, cfg) {
		t.Fatal("异名应用不得判为本应用")
	}
}

func TestBuildEntryURLRedactsNonceAndGuardsNext(t *testing.T) {
	entry := buildEntryURL("http://127.0.0.1:28765", "abc123", "")
	if entry != "http://127.0.0.1:28765/api/v1/session/bootstrap?nonce=abc123" {
		t.Fatalf("首登入口不合预期：%s", entry)
	}
	withNext := buildEntryURL("http://127.0.0.1:28765", "n", "/games/220?tab=price")
	if !contains(withNext, "next=%2Fgames%2F220") {
		t.Fatalf("回跳路径未正确编码：%s", withNext)
	}
	if buildEntryURL("http://127.0.0.1:1", "n", "//evil.com") != "http://127.0.0.1:1/api/v1/session/bootstrap?nonce=n" {
		t.Fatal("协议相对 next 必须被拒")
	}
	if buildEntryURL("http://127.0.0.1:1", "n", "https://evil.com") != "http://127.0.0.1:1/api/v1/session/bootstrap?nonce=n" {
		t.Fatal("绝对 next 必须被拒")
	}
	for path, want := range map[string]string{"/unlock?next=%2Fcrawl": "/crawl", "/unlock": "", "/unlock?next=%2F%2Fevil.example": "", "/unlock?next=%2Funlock": "", "/api/v1/session/bootstrap?nonce=old": "", "/unlock?next=%2F%5Cexternal": "", "/games/42?tab=price": "/games/42?tab=price"} {
		got := buildEntryURL("http://127.0.0.1:28765", "abc123", path)
		if got != buildEntryURL("http://127.0.0.1:28765", "abc123", want) {
			t.Errorf("unexpected desktop return for %s", path)
		}
	}
	redacted := urlRedacted("http://127.0.0.1:1/api/v1/session/bootstrap?nonce=secret")
	if contains(redacted, "secret") {
		t.Fatalf("票据 nonce 不得进日志：%s", redacted)
	}
}

func TestNavigationPolicyAllowsOnlyExactOrigin(t *testing.T) {
	dir := t.TempDir()
	cfg := &options{appName: "Holdexar", dataDir: dir, portFree: portFree}
	log := openLog(dir)
	defer log.close()
	a := newApp(cfg, log, nil)
	var opened []string
	a.openExternal = func(uri string) { opened = append(opened, uri) }
	a.setAppURL("http://127.0.0.1:28765")
	cases := []struct {
		uri   string
		allow bool
	}{
		{"data:text/html,hi", true},
		{"about:blank", true},
		{"http://127.0.0.1:28765/api/v1/session/bootstrap?nonce=x", true},
		{"http://127.0.0.1:28765/api/v1/export/html/download/holdexar-report-20261219-214404.html?preview=1", true},
		{"http://127.0.0.1:28765/games/220", true},
		{"http://localhost:28765/games/220", false},
		{"http://127.0.0.1:28766/games/220", false},
		{"https://store.steampowered.com/app/220", false},
		{"file:///C:/Windows/System32/calc.exe", false},
	}
	for _, c := range cases {
		if got := a.onNavigationStarting(c.uri); got != c.allow {
			t.Fatalf("%s 允许=%v，期望 %v", c.uri, got, c.allow)
		}
	}
	if len(opened) != 3 {
		t.Fatalf("外链应全部转交系统浏览器（%d）：%v", len(opened), opened)
	}
	if !contains(opened[2], "steampowered") {
		t.Fatalf("Steam 外链未转交：%v", opened)
	}
}

func TestBridgeProtocolRoundTrip(t *testing.T) {
	payload, ok := parseJSONMap(`{"jsonrpc":"2.0","id":"c1","method":"restart_app","params":[]}`)
	if !ok || payload["method"] != "restart_app" {
		t.Fatal("桥请求解析失败")
	}
	result := bridgeResult("c1", map[string]any{"ok": true})
	decoded, ok := parseJSONMap(result)
	if !ok || decoded["id"] != "c1" {
		t.Fatal("桥应答序列化失败")
	}
	errBody := bridgeError("c2", -32601, "未知桌面能力：x")
	decoded, ok = parseJSONMap(errBody)
	if !ok {
		t.Fatal("桥错误应答序列化失败")
	}
	errObj, _ := decoded["error"].(map[string]any)
	if errObj["code"] != float64(-32601) {
		t.Fatal("错误码不合预期")
	}
}

func TestReadTicketOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server-bootstrap.ticket")
	if nonce, err := readTicketOnce(path); err == nil || nonce != "" {
		t.Fatal("缺失票据应报错且为空")
	}
	if err := os.WriteFile(path, []byte(" nonce-1 \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nonce, err := readTicketOnce(path)
	if err != nil || nonce != "nonce-1" {
		t.Fatalf("票据读取失败：%q %v", nonce, err)
	}
	if got := readTicket(path, 50*time.Millisecond); got != "nonce-1" {
		t.Fatalf("轮询读取失败：%q", got)
	}
	if got := readTicket(filepath.Join(dir, "absent"), 50*time.Millisecond); got != "" {
		t.Fatalf("缺失票据超时后应为空：%q", got)
	}
}

func TestResolveDataDirPrecedence(t *testing.T) {
	explicitDir := filepath.Join(t.TempDir(), "explicit")
	t.Setenv("HOLDEXAR_DATA_DIR", explicitDir)
	if !sameDirPath(resolveDataDir(""), explicitDir) {
		t.Fatalf("显式数据目录优先：%q != %q", resolveDataDir(""), explicitDir)
	}
	t.Setenv("HOLDEXAR_DATA_DIR", "")
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "localappdata"))
	root := t.TempDir()
	if !sameDirPath(resolveDataDir(root), filepath.Join(root, "holdexar-dev")) {
		t.Fatalf("可写根应取开发候选：%q", resolveDataDir(root))
	}
	pointed := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "holdexar-dev-home.txt"), []byte(pointed+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !sameDirPath(resolveDataDir(root), pointed) {
		t.Fatalf("开发指针未生效：%q", resolveDataDir(root))
	}
	if err := os.WriteFile(filepath.Join(root, "portable.flag"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if !sameDirPath(resolveDataDir(root), filepath.Join(root, "data")) {
		t.Fatalf("便携标记优先于开发指针：%q", resolveDataDir(root))
	}
	root2 := t.TempDir()
	pointed2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(root2, "holdexar-dev-home.txt"), []byte(pointed2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root2, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root2, "data", dbName), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if !sameDirPath(resolveDataDir(root2), filepath.Join(root2, "data")) {
		t.Fatalf("既有库目录优先于开发指针：%q", resolveDataDir(root2))
	}
}

func TestSameDirPathCaseInsensitive(t *testing.T) {
	dir := t.TempDir()
	if !sameDirPath(dir, dir) {
		t.Fatal("同目录应相等")
	}
	if !sameDirPath(filepath.Dir(dir)+`\`+filepath.Base(dir), dir) {
		t.Fatal("大小写不敏感比较失败")
	}
	if sameDirPath(dir, dir+`-x`) {
		t.Fatal("不同目录不得判等")
	}
}

func TestServerExecutableResolution(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "serverd.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &options{serverExe: exe, installRoot: dir}
	got, err := serverExecutable(cfg)
	if err != nil || got != exe {
		t.Fatalf("显式服务程序解析失败：%q %v", got, err)
	}
	cfg = &options{serverExe: filepath.Join(dir, "missing.exe"), installRoot: dir}
	if _, err := serverExecutable(cfg); err == nil {
		t.Fatal("显式缺失服务程序必须报错")
	}
	cfg = &options{installRoot: dir}
	got, err = serverExecutable(cfg)
	if err != nil || got != exe {
		t.Fatalf("相邻服务程序解析失败：%q %v", got, err)
	}

	verDir := t.TempDir()
	unlisted := filepath.Join(verDir, "_internal", "serverd.exe")
	if err := os.MkdirAll(filepath.Dir(unlisted), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unlisted, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := serverExecutable(&options{versionDir: verDir}); err == nil {
		t.Fatalf("非扁平 _internal/serverd.exe 不应被解析：%q", got)
	}
	flat := filepath.Join(verDir, "serverd.exe")
	if err := os.WriteFile(flat, []byte("MZ-flat"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = serverExecutable(&options{versionDir: verDir})
	if err != nil || !sameDirPath(got, flat) {
		t.Fatalf("扁平 serverd.exe 解析失败：%q %v", got, err)
	}
}

func TestURLPathWithQueryAndOrigin(t *testing.T) {
	if got := urlPathWithQuery("http://127.0.0.1:1/games/220?tab=price#sec"); got != "/games/220?tab=price#sec" {
		t.Fatalf("回跳目标不符：%q", got)
	}
	if got := urlOrigin("http://LocalHost:5173/x"); got != "http://localhost:5173" {
		t.Fatalf("源归一失败：%q", got)
	}
}

func contains(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}

func TestWatchLauncherOrphanGuard(t *testing.T) {
	dir := t.TempDir()
	log := openLog(dir)
	defer log.close()
	cfg := &options{appName: "Holdexar", dataDir: dir, portFree: portFree}

	origOpen, origWait := openLauncherHandle, waitLauncherExit
	t.Cleanup(func() { openLauncherHandle, waitLauncherExit = origOpen, origWait })

	t.Setenv("HOLDEXAR_LAUNCHER_PID", "4321")
	died := make(chan struct{})
	triggered := make(chan struct{})
	openLauncherHandle = func(int) uintptr { return 0xCAFE }
	waitLauncherExit = func(uintptr) { close(died) }
	watchLauncher(cfg, log, func() { close(triggered) })
	select {
	case <-died:
	case <-time.After(time.Second):
		t.Fatal("未进入启动器退出等待")
	}
	select {
	case <-triggered:
	case <-time.After(time.Second):
		t.Fatal("启动器死亡未触发本实例退出")
	}

	app := newApp(cfg, log, nil)
	activeApp.Store(app)
	defer activeApp.Store(nil)
	app.background.Store(true)
	backgroundGone := make(chan struct{})
	waitLauncherExit = func(uintptr) { close(backgroundGone) }
	opened := false
	openLauncherHandle = func(int) uintptr { opened = true; return 0xBEEF }
	watchLauncher(cfg, log, func() { t.Error("后台实例不得随启动器退出") })
	if !opened {
		t.Fatal("非后台旗标应照常监视启动器")
	}
	<-backgroundGone
	time.Sleep(100 * time.Millisecond) // 豁免判定在等待返回后进行；误触发会走 t.Error
	app.background.Store(false)

	backgroundCfg := &options{appName: "Holdexar", dataDir: dir, background: true, portFree: portFree}
	openLauncherHandle = func(int) uintptr { t.Fatal("后台模式不得监视启动器"); return 0 }
	watchLauncher(backgroundCfg, log, func() { t.Error("后台实例不得随启动器退出") })

	t.Setenv("HOLDEXAR_LAUNCHER_PID", "not-a-pid")
	openLauncherHandle = func(int) uintptr { t.Fatal("无效 PID 不得打开句柄"); return 0 }
	watchLauncher(cfg, log, func() { t.Error("无效 PID 不得触发退出") })
	t.Setenv("HOLDEXAR_LAUNCHER_PID", strconv.Itoa(os.Getpid()))
	watchLauncher(cfg, log, func() { t.Error("自身 PID 不得触发退出") })

	t.Setenv("HOLDEXAR_LAUNCHER_PID", "4321")
	openLauncherHandle = func(int) uintptr { return 0 }
	watchLauncher(cfg, log, func() { t.Error("句柄打不开不得触发退出") })
}

func TestCloseGuardRevealsHiddenWindow(t *testing.T) {
	dir := t.TempDir()
	log := openLog(dir)
	defer log.close()
	a := newApp(&options{appName: "Holdexar", dataDir: dir, portFree: portFree}, log, nil)
	a.hwnd = 0x1234
	orig := windowVisible
	t.Cleanup(func() { windowVisible = orig })

	windowVisible = func(uintptr) bool { return true }
	if a.closeGuardNeedsReveal() {
		t.Fatal("可见窗口不得重亮（可见态点 X 行为不变）")
	}
	windowVisible = func(uintptr) bool { return false }
	if !a.closeGuardNeedsReveal() {
		t.Fatal("隐形窗口须先亮再问（托盘态杂散关闭不得弹孤儿确认框）")
	}
	a.background.Store(true)
	if a.closeGuardNeedsReveal() {
		t.Fatal("后台模式走隐藏分支，不经询问也不重亮")
	}
	a.background.Store(false)
	a.hwnd = 0
	if a.closeGuardNeedsReveal() {
		t.Fatal("无窗口句柄不重亮")
	}
}

func TestBrowserFallbackKeepsServiceAlive(t *testing.T) {
	t.Setenv("HOLDEXAR_NO_DIALOG", "1")
	dir := t.TempDir()
	log := openLog(dir)
	defer log.close()
	cfg := &options{appName: "Holdexar", dataDir: dir, serverPort: 28765, portFree: portFree}
	a := newApp(cfg, log, nil)
	var opened []string
	a.openExternal = func(uri string) { opened = append(opened, uri) }

	a.enterBrowserFallback("渲染组件（WebView2 Runtime）缺失")
	if !a.browserMode.Load() {
		t.Fatal("兜底后宿主必须转入无窗口服务模式（服务保活）")
	}
	if len(opened) != 1 || opened[0] != "http://127.0.0.1:28765" {
		t.Fatalf("系统浏览器应打开本地服务 URL：%v", opened)
	}
	a.enterBrowserFallback("重复失败")
	if len(opened) != 1 {
		t.Fatalf("兜底重复进入不得重复打开浏览器：%v", opened)
	}
}

func TestLocalServiceHostsShape(t *testing.T) {
	hosts := localServiceHosts(28765)
	if len(hosts) == 0 || hosts[0] != "http://127.0.0.1:28765" {
		t.Fatalf("回环首地址缺失或端口未拼入：%v", hosts)
	}
	for _, h := range hosts {
		if strings.HasPrefix(h, "http://169.254.") {
			t.Fatalf("链路本地段不得进入展示集：%s", h)
		}
		if strings.Contains(h, "[[") || strings.Contains(h, "]]") {
			t.Fatalf("IPv6 括号重复：%s", h)
		}
	}
}

func TestHelpFlagExitsZero(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		if code := run([]string{arg}); code != 0 {
			t.Fatalf("run(%q) = %d, want 0", arg, code)
		}
	}
}

func TestSingleInstanceMutexAndPortFileNeverTouchesForeignListener(t *testing.T) {
	dataDir := t.TempDir()
	foreign, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	foreignPort := foreign.Addr().(*net.TCPAddr).Port
	foreignTouched := make(chan struct{}, 1)
	go func() {
		conn, aerr := foreign.Accept()
		if aerr == nil {
			_ = conn.Close()
			select {
			case foreignTouched <- struct{}{}:
			default:
			}
		}
	}()

	held, release, err := acquireInstanceMutex(dataDir)
	if err != nil || !held {
		t.Fatalf("首次获取实例互斥失败：held=%v err=%v", held, err)
	}
	defer release()

	held2, release2, err2 := acquireInstanceMutex(dataDir)
	if err2 != nil || held2 {
		if release2 != nil {
			release2()
		}
		t.Fatalf("同数据目录第二次获取实例互斥必须返回未持有：held=%v err=%v", held2, err2)
	}

	log := &hostLog{}
	cfg := &options{appName: "Holdexar", dataDir: dataDir, serverPort: foreignPort + 50, lockPort: foreignPort}
	listener, boundPort, err := bindActivationListener(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if boundPort == foreignPort {
		t.Fatal("外来端口已被占用，不得绑定同一端口")
	}
	if err := writeActivationPort(dataDir, boundPort); err != nil {
		t.Fatal(err)
	}
	defer removeActivationPort(dataDir)

	commands := make(chan string, 2)
	go listenActivation(listener, commands)

	code := activateExistingInstance(&options{
		appName:     "Holdexar",
		windowTitle: "NonExistentHoldexarTestTitle",
		dataDir:     dataDir,
		serverPort:  foreignPort + 50,
		lockPort:    foreignPort,
	}, log)
	if code != 0 {
		t.Fatalf("activateExistingInstance = %d, want 0", code)
	}
	select {
	case cmd := <-commands:
		if cmd != "show" {
			t.Fatalf("唤醒命令 = %q, want show", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("主实例未收到 show 唤醒命令")
	}
	select {
	case <-foreignTouched:
		t.Fatal("唤醒逻辑向占用 lockPort 的无关程序发送了连接")
	default:
	}
}

func TestUTF16DrawParamsCountsSurrogatePairs(t *testing.T) {
	// 非 BMP 字符占 1 个 rune，但 UTF-16 需 2 个 uint16 码元；若按 rune 计数会截断末尾文字
	text := "关闭 🚀 Holdexar"
	ptr, n := utf16DrawParams(text)
	if ptr == 0 {
		t.Fatal("utf16DrawParams returned null pointer")
	}
	if got, runes := int(n), len([]rune(text)); got != runes+1 {
		t.Fatalf("utf16 length = %d, want %d (runes=%d)", got, runes+1, runes)
	}
}

func TestQuitWhileEmbedding(t *testing.T) {
	log := openLog(t.TempDir())
	defer log.close()
	a := newApp(&options{}, log, nil)
	a.embedding = true
	a.performQuit()
	if !a.quitAfterEmbed || a.quitting.Load() {
		t.Fatal("quit must wait for the nested message loop")
	}
	activeApp.Store(a)
	defer activeApp.Store(nil)
	a.setWebVisibility = func(visible bool) {
		if visible {
			t.Fatal("queued startup show reopened a closing window")
		}
	}
	windowProc(0, wmAppShow, 0, nil)
	a.embedding = false
	a.performQuit()
	if !a.quitting.Load() || a.waitHealthyIdentified() != nil {
		t.Fatal("quit did not stop the startup probe")
	}
}

func TestWindowProcWebviewVisibility(t *testing.T) {
	dir := t.TempDir()
	log := openLog(dir)
	defer log.close()

	var events []bool
	a := newApp(&options{appName: "Holdexar", dataDir: dir, portFree: portFree}, log, nil)
	a.setWebVisibility = func(visible bool) { events = append(events, visible) }
	activeApp.Store(a)
	defer activeApp.Store(nil)

	origVisible, origIconic := windowVisible, windowIconic
	t.Cleanup(func() {
		windowVisible = origVisible
		windowIconic = origIconic
	})

	visible := true
	iconic := false
	windowVisible = func(uintptr) bool { return visible }
	windowIconic = func(uintptr) bool { return iconic }

	// 最小化立即隐藏 WebView2 控制器，阻止后台 60fps 合成空转
	iconic = true
	windowProc(0x1234, wmSize, sizeMinimized, nil)
	if len(events) != 1 || events[0] {
		t.Fatalf("minimize should hide webview: events=%v", events)
	}

	// 最小化态即使收到非最小化尺寸消息也不得提前点亮
	windowProc(0x1234, wmSize, sizeRestored, nil)
	if len(events) != 1 {
		t.Fatalf("iconic window must stay hidden: events=%v", events)
	}

	// 恢复窗口后恢复 WebView2 可见性
	iconic = false
	windowProc(0x1234, wmSize, sizeRestored, nil)
	if len(events) != 2 || !events[1] {
		t.Fatalf("restore should show webview: events=%v", events)
	}

	// 隐藏窗口到托盘时收起可见性；再次显窗恢复
	visible = false
	windowProc(0x1234, wmShowWindow, 0, nil)
	if len(events) != 3 || events[2] {
		t.Fatalf("SW_HIDE should hide webview: events=%v", events)
	}
	visible = true
	windowProc(0x1234, wmShowWindow, 1, nil)
	if len(events) != 4 || !events[3] {
		t.Fatalf("SW_SHOW should show webview: events=%v", events)
	}
}
