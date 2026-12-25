//go:build windows

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"holdexar/hostkit"
)

// 窗口内部消息：跨 goroutine 的动作全部编组到 UI 线程执行。
const (
	wmAppTray          = 0x8000 + 1
	wmAppNavigate      = 0x8000 + 2
	wmAppShow          = 0x8000 + 3
	wmAppServerDied    = 0x8000 + 4
	wmAppQuit          = 0x8000 + 5
	wmAppWebFailed     = 0x8000 + 6
	wmAppServerRestart = 0x8000 + 7
	wmAppBridgeReply   = 0x8000 + 8

	trayCmdShow = 1
	trayCmdQuit = 2

	defaultWindowWidth  = 1280
	defaultWindowHeight = 860
	minWindowWidth      = 960
	minWindowHeight     = 600
)

var activeApp atomic.Pointer[app]

type app struct {
	cfg      *options
	log      *hostLog
	srv      *serverProcess
	hwnd     uintptr
	instance syscall.Handle
	exitCode int
	chromium *edge.Chromium
	webview  *edge.ICoreWebView2

	navHandlers    *navEventHandlers
	embedding      bool
	quitAfterEmbed bool

	trayMu    sync.Mutex
	trayAdded bool
	trayIcon  uintptr

	quitting         atomic.Bool
	restartPending   atomic.Bool
	recovering       atomic.Bool
	background       atomic.Bool
	webDead          atomic.Bool
	browserMode      atomic.Bool
	webVisible       atomic.Bool
	webVisibleSet    atomic.Bool
	setWebVisibility func(bool)

	openExternal func(string)

	theme atomic.Value // "dark" / "light"

	navMu      sync.Mutex
	navOrigin  string
	appURL     string
	pendingNav string

	replyMu        sync.Mutex
	pendingReplies []string
}

func newApp(cfg *options, log *hostLog, srv *serverProcess) *app {
	a := &app{cfg: cfg, log: log, srv: srv, openExternal: shellOpen}
	a.theme.Store("dark")
	return a
}

func setBackgroundMode(on bool) {
	if a := activeApp.Load(); a != nil {
		a.background.Store(on)
	}
}

func requestForeground() {
	if a := activeApp.Load(); a != nil && a.hwnd != 0 {
		call(procPostMessageW, a.hwnd, wmAppShow, 0, 0)
	}
}

func (a *app) run() int {
	runtime.LockOSThread() // Win32 消息队列与 WebView2 STA 必须绑定同一 OS 线程
	defer runtime.UnlockOSThread()

	activeApp.Store(a)
	defer activeApp.Store(nil)

	if !a.createWindow() {
		return 1
	}
	// 渲染组件初始化会运行嵌套消息循环，导航须等控制器就绪。
	srv := a.srv
	health := make(chan *healthSnapshot, 1)
	a.embedding = true
	go func() { health <- a.waitHealthyIdentified() }()
	// 让控制器初始化的消息循环处理首次显示，避免前台激活阻塞渲染进程启动。
	if !a.cfg.background && call(procPostMessageW, a.hwnd, wmAppShow, 0, 0) == 0 {
		a.showMainWindow()
	}
	a.setupWebview()
	a.embedding = false
	if a.quitAfterEmbed {
		a.performQuit()
		return a.exitCode
	}
	a.webVisibleSet.Store(false)
	if a.browserMode.Load() || (a.cfg.background && !windowVisible(a.hwnd)) {
		a.hideMainWindow()
	} else {
		a.syncWebviewVisibility(windowVisible(a.hwnd) && !windowIconic(a.hwnd))
	}
	a.addTray()

	select {
	case payload := <-health:
		go a.bootstrapSession(srv, payload)
	default:
		if a.webview != nil {
			a.chromium.NavigateToString(splashHTML(a.cfg.appName))
		}
		go func() { a.bootstrapSession(srv, <-health) }()
	}
	go a.watchServerProcess(srv)

	var m msg
	for {
		r, _, _ := call3(procGetMessageW, uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if r == 0 {
			break
		}
		call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
		call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
	}
	return a.exitCode
}

func (a *app) paintStartup() {
	var ps paintStruct
	dc := call(procBeginPaint, a.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer call(procEndPaint, a.hwnd, uintptr(unsafe.Pointer(&ps)))
	var area rect
	call(procGetClientRect, a.hwnd, uintptr(unsafe.Pointer(&area)))
	font := makeFont(int(max(96, windowDPI(a.hwnd)))*16/96, false)
	previous := call(procSelectObject, dc, font)
	call(procSetBkMode, dc, 1)
	call(procSetTextColor, dc, uintptr(rgb(0xc7, 0xd5, 0xe0)))
	drawText(dc, a.cfg.appName+" 正在启动…", 0, 0, area.Right, area.Bottom, dtSingleLine|dtCenter|dtVCenter|dtNoprefix)
	call(procSelectObject, dc, previous)
	call(procDeleteObject, font)
}

func (a *app) createWindow() bool {
	kernelGetModuleHandle := modKernel32.NewProc("GetModuleHandleW")
	a.instance = syscall.Handle(call(kernelGetModuleHandle, 0))
	wc := wndClassEx{
		Size:       uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:    syscall.NewCallback(windowProc),
		Instance:   a.instance,
		Background: call(procCreateSolidBrush, uintptr(rgb(0x1b, 0x28, 0x38))),
		ClassName:  utf16Ptr(windowClassName),
	}
	if icon := a.loadAppIcon(); icon != 0 {
		wc.Icon = icon
		wc.IconSmall = icon
	}
	if call(procRegisterClassExW, uintptr(unsafe.Pointer(&wc))) == 0 {
		a.log.write("窗口类注册失败")
		fatalMessage("窗口初始化失败：窗口类注册被拒绝。")
		return false
	}
	const cwUseDefault = 0x80000000
	x, y := uintptr(cwUseDefault), uintptr(cwUseDefault)
	width, height := uintptr(defaultWindowWidth), uintptr(defaultWindowHeight)
	if work, ok := monitorWorkArea(a.cfg.launchMonitor); ok {
		x, y = uintptr(work.Left), uintptr(work.Top)
		width = min(width, uintptr(work.Right-work.Left))
		height = min(height, uintptr(work.Bottom-work.Top))
	}
	a.hwnd = call(procCreateWindowExW, 0, utf16Ptr(windowClassName), utf16Ptr(a.cfg.windowTitle),
		wsOverlappedWindow|wsMinimizeBox, x, y, width, height,
		0, 0, uintptr(a.instance), 0)
	if a.hwnd == 0 {
		a.log.write("主窗创建失败")
		fatalMessage("窗口初始化失败：主窗创建被拒绝。")
		return false
	}
	positionStartupWindow(a.hwnd)
	return true
}

func monitorAtLaunch() uintptr {
	var cursor point
	if call(procGetCursorPos, uintptr(unsafe.Pointer(&cursor))) != 0 {
		location := rect{Left: cursor.X, Top: cursor.Y, Right: cursor.X + 1, Bottom: cursor.Y + 1}
		return call(procMonitorFromRect, uintptr(unsafe.Pointer(&location)), monitorDefaultToNearest)
	}
	if foreground := call(procGetForegroundWindow); foreground != 0 {
		return call(procMonitorFromWindow, foreground, monitorDefaultToNearest)
	}
	return 0
}

func monitorWorkArea(monitor uintptr) (rect, bool) {
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if monitor == 0 || call(procGetMonitorInfoW, monitor, uintptr(unsafe.Pointer(&info))) == 0 {
		return rect{}, false
	}
	work := info.Work
	return work, work.Left < work.Right && work.Top < work.Bottom
}

func windowDPI(hwnd uintptr) uint32 {
	if procGetDpiForWindow.Find() == nil {
		return uint32(call(procGetDpiForWindow, hwnd))
	}
	return 0
}

func positionStartupWindow(hwnd uintptr) {
	work, ok := monitorWorkArea(call(procMonitorFromWindow, hwnd, monitorDefaultToNearest))
	if !ok {
		return
	}
	bounds := startupWindowBounds(work, windowDPI(hwnd))
	call(procSetWindowPos, hwnd, 0, uintptr(bounds.Left), uintptr(bounds.Top),
		uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top), swpNoZOrder|swpNoActivate)
}

func startupWindowBounds(work rect, dpi uint32) rect {
	const baseDPI = 96
	if dpi == 0 {
		dpi = baseDPI
	}
	scale := func(size int32) int32 { return int32((uint32(size)*dpi + baseDPI/2) / baseDPI) }
	fit := func(available, preferred, limit int32) int32 {
		margin := min(scale(48), available/16)
		return min(max(scale(preferred), available*3/4), scale(limit), available-margin)
	}
	width := fit(work.Right-work.Left, defaultWindowWidth, 1920)
	height := fit(work.Bottom-work.Top, defaultWindowHeight, 1200)
	x, y := centeredInRect(work, width, height)
	return rect{Left: x, Top: y, Right: x + width, Bottom: y + height}
}

func windowTrackMinimum(work rect, dpi uint32) (int32, int32) {
	bounds := startupWindowBounds(work, dpi)
	return min(minWindowWidth, bounds.Right-bounds.Left), min(minWindowHeight, bounds.Bottom-bounds.Top)
}

func (a *app) loadAppIcon() uintptr {
	if icon := call(procLoadImageW, uintptr(a.instance), 1, imageIcon, 0, 0, lrDefaultSize); icon != 0 {
		return icon
	}
	if a.cfg.installRoot != "" {
		path := filePath(a.cfg.installRoot, "web", "public", "logo.ico")
		if icon := call(procLoadImageW, 0, utf16Ptr(path), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize); icon != 0 {
			return icon
		}
	}
	var iconIndex uint16
	icon, _, _ := call3(procExtractAssociatedIconW, 0, utf16Ptr(exePath()), uintptr(unsafe.Pointer(&iconIndex)))
	return icon
}

func filePath(parts ...string) string {
	return strings.Join(parts, `\`)
}

func (a *app) setupWebview() {
	chromium := edge.NewChromium()
	chromium.SetErrorCallback(func(err error) {
		a.log.write("WebView2 组件错误：" + err.Error())
	})
	chromium.DataPath = webviewUserDataDir(a.cfg)
	chromium.AdditionalBrowserArgs = []string{"--disable-component-update", "--disable-background-networking"}
	chromium.MessageCallback = a.onWebMessage
	chromium.ProcessFailedCallback = a.onProcessFailed
	embedded := chromium.Embed(a.hwnd)
	if a.quitAfterEmbed {
		return
	}
	if !embedded {
		a.log.write("WebView2 嵌入失败")
		a.enterBrowserFallback("渲染组件（WebView2 Runtime）缺失或初始化失败。\n请安装微软 WebView2 Runtime 后重新启动：\nhttps://go.microsoft.com/fwlink/p/?LinkId=2124703")
		return
	}
	a.chromium = chromium
	chromium.SetBackgroundColour(0x1b, 0x28, 0x38, 0xff)
	chromium.Resize() // 窗口建好后无 WM_SIZE：控制器边界须显式铺满客户区
	if controller := chromium.GetController(); controller != nil {
		if webview, err := controller.GetCoreWebView2(); err == nil {
			a.webview = webview
		}
	}
	chromium.Init(bridgeBootstrapScript)
	if a.webview == nil {
		a.log.write("WebView2 控制器创建失败")
		a.enterBrowserFallback("渲染组件初始化失败，请重新启动应用。")
		return
	}
	a.navHandlers = newNavEventHandlers(a, a.webview)
}

func webviewUserDataDir(cfg *options) string {
	if custom := strings.TrimSpace(os.Getenv("WEBVIEW2_USER_DATA_FOLDER")); custom != "" {
		return custom
	}
	return filePath(cfg.dataDir, "cache", "webview")
}

func (a *app) serviceURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", a.cfg.serverPort)
}

func fallbackAlert(message string) {
	fmt.Fprintln(os.Stderr, message)
	if os.Getenv("HOLDEXAR_NO_DIALOG") == "1" || os.Getenv("CI") == "1" {
		return
	}
	call(procMessageBoxW, 0, utf16Ptr(message), utf16Ptr(appBrandName()), mbIconError)
}

// enterBrowserFallback 渲染层不可用时转无窗口服务模式并拉起系统浏览器。
func (a *app) enterBrowserFallback(reason string) {
	if a.browserMode.Swap(true) {
		return
	}
	a.log.write(fmt.Sprintf("%s：改用系统浏览器打开本地服务，宿主转入无窗口服务模式", strings.ReplaceAll(reason, "\n", " ")))
	fallbackAlert(reason + "\n\n将改用系统浏览器打开本地服务。托盘「退出」可结束程序；托盘不可用时结束本进程即退出服务。")
	a.openExternal(a.serviceURL())
}

func (a *app) onWebMessage(message string, _ *edge.ICoreWebView2, _ *edge.ICoreWebView2WebMessageReceivedEventArgs) {
	decoded, ok := parseJSONMap(message)
	if !ok {
		return
	}
	if method, ok := decoded["method"].(string); ok && method != "" {
		a.dispatchBridgeCall(method, decoded)
		return
	}
	if theme, ok := decoded["theme"].(string); ok {
		if theme == "dark" || theme == "light" {
			a.theme.Store(theme)
		}
	}
}

func (a *app) dispatchBridgeCall(method string, payload map[string]any) {
	id, _ := payload["id"].(string)
	response := func(body string) {
		a.queueBridgeReply(body)
	}
	switch method {
	case "restore_session":
		if a.webview == nil || a.browserMode.Load() {
			return
		}
		source, err := a.webview.GetSource()
		if err != nil || !a.trustedPage(source) || a.recovering.Swap(true) {
			return
		}
		go a.restoreSession(a.srv)
	case "restart_app":
		response(bridgeResult(id, map[string]any{"ok": true}))
		go a.performRestart()
	case "lan_hosts":
		// 不可在 COM UI 线程同步做 DNS/UDP 探测，否则冻结界面。
		go func() {
			response(bridgeResult(id, map[string]any{"hosts": localServiceHosts(a.cfg.serverPort)}))
		}()
	default:
		response(bridgeError(id, -32601, "未知桌面能力："+method))
	}
}

// PostWebMessageAsString 仅限 UI 线程调用，后台经消息泵唤醒发送。
func (a *app) queueBridgeReply(body string) {
	a.replyMu.Lock()
	a.pendingReplies = append(a.pendingReplies, body)
	a.replyMu.Unlock()
	if a.hwnd != 0 {
		call(procPostMessageW, a.hwnd, wmAppBridgeReply, 0, 0)
	}
}

func (a *app) flushBridgeReplies() {
	a.replyMu.Lock()
	replies := a.pendingReplies
	a.pendingReplies = nil
	a.replyMu.Unlock()
	if a.webview == nil || len(replies) == 0 {
		return
	}
	for _, body := range replies {
		_ = a.webview.PostWebMessageAsString(body)
	}
}

func localServiceHosts(port int) []string {
	return hostkit.LocalServiceURLs(port)
}

func (a *app) performRestart() {
	if a.restartPending.Swap(true) {
		return
	}
	self := exePath()
	if a.srv != nil {
		a.srv.stop(a.log)
	}
	pid, err := execDetached(self, append(os.Environ(),
		envPrefix+"UPDATE_RESTART=1",
		envPrefix+"PREV_PID="+strconv.Itoa(os.Getpid()),
	))
	if err != nil {
		a.log.write("重启进程拉起失败：" + err.Error())
	} else {
		a.log.write(fmt.Sprintf("重启已交接：新进程 PID %d", pid))
	}
	if a.hwnd != 0 {
		call(procPostMessageW, a.hwnd, wmAppQuit, 0, 0)
	}
}

func execDetached(exe string, env []string) (int, error) {
	cmd := exec.Command(exe)
	cmd.Env = env
	cmd.Dir = exeDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Process.Release() }()
	return pid, nil
}

func (a *app) onProcessFailed(_ *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs) {
	kind := (&ProcessFailedArgs{raw: unsafe.Pointer(args)}).ProcessFailedKind()
	if kind != 0 /* 浏览器进程退出 */ && kind != 2 /* 主帧渲染无响应 */ {
		return // 其余失败类型由 WebView2 自动恢复，不提示
	}
	call(procPostMessageW, a.hwnd, wmAppWebFailed, uintptr(kind), 0)
}

func (a *app) handleWebFailed(kind uintptr) {
	if a.webDead.Swap(true) {
		return
	}
	a.chromium.Eval("window.__hlxCloseCurtain && window.__hlxCloseCurtain(true)")
	choice := call(procMessageBoxW, a.hwnd,
		utf16Ptr("页面组件异常退出。重试会重新加载当前页面；取消将退出程序。"),
		utf16Ptr(a.cfg.appName), mbRetryCancel|mbIconError)
	a.chromium.Eval("window.__hlxCloseCurtain && window.__hlxCloseCurtain(false)")
	a.webDead.Store(false)
	if choice == idRetry {
		a.chromium.Navigate(a.currentAppURL())
		return
	}
	a.performQuit()
}

func (a *app) bootstrapSession(srv *serverProcess, payload *healthSnapshot) {
	if a.quitting.Load() || !srv.alive() {
		return
	}
	if payload == nil {
		a.log.write("健康检查超时（90s）")
		hint := ""
		if probeHealth(a.cfg.serverPort, time.Second) == nil && !portFree(a.cfg.serverPort) {
			hint = "\n\n[常见原因] 后台服务已启动，但本地连接（127.0.0.1）疑似被加速器或代理软件拦截。请先关闭加速器的系统代理 / TUN 模式后重试。"
		}
		infoMessage(0, fmt.Sprintf("服务启动超时（90s 内未能完成本地连接）。%s\n\n详细日志位于程序 data\\logs 目录。", hint))
		if a.hwnd != 0 {
			call(procPostMessageW, a.hwnd, wmAppQuit, 0, 0)
		} else {
			a.performQuit()
		}
		return
	}
	a.log.write(fmt.Sprintf("本地服务就绪 │ PID=%d，数据目录=%s，端口=%d", payload.PID, payload.DataDir, a.cfg.serverPort))
	nonce := readTicket(ticketPath(a.cfg), 3*time.Second)
	if a.quitting.Load() || !srv.alive() {
		return
	}
	if nonce == "" {
		a.log.write("引导票据未就绪，无法进入应用")
		if !a.browserMode.Load() {
			infoMessage(0, "无法连接本地服务，请重新打开应用。")
			call(procPostMessageW, a.hwnd, wmAppQuit, 0, 0)
		}
		return
	}
	a.setAppURL(buildAppURL(a.cfg))
	a.postNav(nonce)
	if a.cfg.devWatch {
		go a.watchServerReload(nonce)
	}
}

func (a *app) waitHealthyIdentified() *healthSnapshot {
	started := time.Now()
	for !a.quitting.Load() && time.Since(started) < healthTimeout {
		timeout, pause := 1500*time.Millisecond, 250*time.Millisecond
		if time.Since(started) < time.Second {
			timeout, pause = 180*time.Millisecond, 50*time.Millisecond
		}
		if payload := healthIsOurs(a.cfg.serverPort, a.cfg, timeout); payload != nil {
			return payload
		}
		time.Sleep(pause)
	}
	return nil
}

func (a *app) setAppURL(url string) {
	a.navMu.Lock()
	a.appURL = url
	a.navOrigin = urlOrigin(url)
	a.navMu.Unlock()
}

func (a *app) currentAppURL() string {
	a.navMu.Lock()
	defer a.navMu.Unlock()
	return a.appURL
}

func (a *app) watchServerProcess(srv *serverProcess) {
	code, ok := srv.waitExit()
	if !ok || a.quitting.Load() || a.restartPending.Load() {
		return
	}
	if code == restartExitCode {
		call(procPostMessageW, a.hwnd, wmAppServerRestart, 0, 0)
		return
	}
	call(procPostMessageW, a.hwnd, wmAppServerDied, uintptr(code), 0)
}

// handleServerRestart 重启后会话失效，须待健康就绪重取引导票据重载。
func (a *app) handleServerRestart() {
	a.log.write("本地服务请求重启（数据库恢复），正在重启")
	next, err := a.srv.restart(a.log)
	if err != nil {
		a.log.write("本地服务重启失败：" + err.Error())
		a.handleServerDied(0)
		return
	}
	a.srv = next
	go a.watchServerProcess(next)
	go a.rebindSession()
}

func (a *app) rebindSession() {
	payload := a.waitHealthyIdentified()
	if payload == nil {
		a.log.write("重启后健康检查超时")
		infoMessage(0, "本地服务重启后未就绪（90s 内健康检查未通过）。详细错误见数据目录 logs 日志。")
		return
	}
	a.log.write(fmt.Sprintf("本地服务重启就绪 │ PID=%d，数据目录=%s，端口=%d", payload.PID, payload.DataDir, a.cfg.serverPort))
	nonce := readTicket(ticketPath(a.cfg), 3*time.Second)
	if nonce == "" {
		a.log.write("重启后引导票据未就绪")
		return
	}
	a.postNav(nonce)
}

func (a *app) handleServerDied(code uintptr) {
	a.log.write(fmt.Sprintf("本地服务进程已退出（exit=%d），应用即将关闭", code))
	fatalMessage(fmt.Sprintf("本地服务进程已退出（exit=%d），应用即将关闭。\n详细错误见数据目录 logs 日志。", code))
	a.performQuit()
}

func (a *app) trustedPage(source string) bool {
	origin := urlOrigin(a.currentAppURL())
	return origin != "" && urlOrigin(source) == origin
}

func (a *app) restoreSession(srv *serverProcess) {
	defer a.recovering.Store(false)
	if srv == nil || a.quitting.Load() || a.waitHealthyIdentified() == nil {
		return
	}
	if nonce, _ := readTicketOnce(ticketPath(a.cfg)); nonce == "" {
		srv.mu.Lock()
		input := srv.stdin
		srv.mu.Unlock()
		if input == nil {
			return
		}
		if _, err := input.Write([]byte{'B'}); err != nil {
			a.log.write("无法请求新的桌面引导票据")
			return
		}
	}
	if !a.cfg.devWatch {
		a.rebindSession()
	}
}

func (a *app) watchServerReload(seenNonce string) {
	ticket := ticketPath(a.cfg)
	for a.srv.alive() && !a.quitting.Load() {
		time.Sleep(300 * time.Millisecond)
		nonce, err := readTicketOnce(ticket)
		if err != nil || nonce == "" || nonce == seenNonce {
			continue
		}
		if healthIsOurs(a.cfg.serverPort, a.cfg, 2*time.Second) == nil {
			continue
		}
		a.log.write("收到新的桌面引导票据，重新载入应用")
		a.postNav(nonce)
		seenNonce = nonce
	}
}

func (a *app) reloadNextPath() string {
	if a.webview == nil {
		return ""
	}
	source, err := a.webview.GetSource()
	if err != nil || !a.trustedPage(source) {
		return ""
	}
	path := urlPathWithQuery(source)
	if path == "" || path == "/" {
		return ""
	}
	return path
}

func (a *app) postNav(nonce string) {
	a.navMu.Lock()
	a.pendingNav = nonce
	a.navMu.Unlock()
	// 票据消费后文件即被移除，未消费时再唤醒窗口。
	for attempt := 0; attempt < 3 && !a.quitting.Load(); attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
			if current, _ := readTicketOnce(ticketPath(a.cfg)); current != nonce {
				return
			}
			a.navMu.Lock()
			a.pendingNav = nonce
			a.navMu.Unlock()
		}
		call(procPostMessageW, a.hwnd, wmAppNavigate, 0, 0)
	}
}

func (a *app) takePendingNav() string {
	a.navMu.Lock()
	defer a.navMu.Unlock()
	url := a.pendingNav
	a.pendingNav = ""
	return url
}

func (a *app) navigateTo(url string) {
	if url == "" || a.chromium == nil {
		return
	}
	a.log.write("窗口导航：" + urlRedacted(url))
	a.chromium.Navigate(url)
}

func (a *app) addTray() {
	a.trayMu.Lock()
	defer a.trayMu.Unlock()
	if a.trayAdded {
		return
	}
	icon := a.loadAppIcon()
	if icon == 0 {
		a.log.write("托盘图标不可用，托盘未创建")
		return
	}
	data := notifyIconData{
		Size:      uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:      a.hwnd,
		UID:       1,
		UFlags:    nifMessage | nifIcon | nifTip,
		UCallback: wmAppTray,
		HIcon:     icon,
	}
	copyUTF16(data.Tip[:], a.cfg.appName)
	if call(procShellNotifyIconW, nimAdd, uintptr(unsafe.Pointer(&data))) == 0 {
		a.log.write("托盘创建失败")
		return
	}
	a.trayAdded = true
	a.trayIcon = icon
}

func (a *app) removeTray() {
	a.trayMu.Lock()
	defer a.trayMu.Unlock()
	if !a.trayAdded {
		return
	}
	data := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: a.hwnd, UID: 1}
	call(procShellNotifyIconW, nimDelete, uintptr(unsafe.Pointer(&data)))
	if a.trayIcon != 0 {
		call(procDeleteObject, a.trayIcon)
		a.trayIcon = 0
	}
	a.trayAdded = false
}

func (a *app) trayMenu() int {
	call(procSetForegroundWindow, a.hwnd)
	menu := call(procCreatePopupMenu)
	if menu == 0 {
		return 0
	}
	defer call(procDestroyMenu, menu)
	call(procAppendMenuW, menu, 0, trayCmdShow, utf16Ptr("显示主窗口"))
	call(procAppendMenuW, menu, 0x800, 0, 0) // MF_SEPARATOR
	call(procAppendMenuW, menu, 0, trayCmdQuit, utf16Ptr("退出"))
	var cursor point
	call(procGetCursorPos, uintptr(unsafe.Pointer(&cursor)))
	cmd := call(procTrackPopupMenuEx, menu, tpmRightButton|tpmReturnCmd, uintptr(cursor.X), uintptr(cursor.Y), a.hwnd, 0)
	return int(cmd)
}

func (a *app) hasTray() bool {
	a.trayMu.Lock()
	defer a.trayMu.Unlock()
	return a.trayAdded
}

func (a *app) performQuit() {
	// Embed 的嵌套消息循环结束前不能销毁父窗口。
	if a.embedding {
		a.quitAfterEmbed = true
		a.hideMainWindow()
		return
	}
	if a.quitting.Swap(true) {
		return
	}
	a.log.write("开始退出：回收本地服务")
	if a.hwnd != 0 {
		a.hideMainWindow()
	}
	a.removeTray()
	if !a.restartPending.Load() && a.srv != nil {
		a.srv.stop(a.log)
		if waitPortFree(a.cfg.serverPort, 5*time.Second) {
			a.log.write("本地服务已退出，端口已释放")
		} else {
			a.log.write("本地服务退出但端口尚未释放")
		}
	}
	a.log.write("退出完成")
	if a.hwnd != 0 {
		call(procDestroyWindow, a.hwnd)
	}
}

func waitPortFree(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond)
		if err != nil {
			return true
		}
		_ = conn.Close()
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// 同步 WebView2 控制器可见性：最小化或隐藏时置 false 停掉后台合成空转。
func (a *app) syncWebviewVisibility(visible bool) {
	if a.webVisibleSet.Load() && a.webVisible.Load() == visible {
		return
	}
	a.webVisible.Store(visible)
	a.webVisibleSet.Store(true)
	if a.setWebVisibility != nil {
		a.setWebVisibility(visible)
		return
	}
	if a.chromium == nil || a.chromium.GetController() == nil {
		return
	}
	if visible {
		_ = a.chromium.Show()
	} else {
		_ = a.chromium.Hide()
	}
}

func (a *app) hideMainWindow() {
	a.syncWebviewVisibility(false)
	if a.hwnd != 0 {
		call(procShowWindow, a.hwnd, swHide)
	}
}

func (a *app) minimizeMainWindow() {
	a.syncWebviewVisibility(false)
	if a.hwnd != 0 {
		call(procShowWindow, a.hwnd, swMinimize)
	}
}

func (a *app) showMainWindow() {
	if a.hwnd != 0 {
		focusHwnd(a.hwnd)
	}
	a.syncWebviewVisibility(true)
	if a.chromium != nil && a.chromium.GetController() != nil {
		a.chromium.Resize()
	}
}

// 非后台且主窗不可见时收到关闭请求须先亮窗再询问，防弹出孤儿框或静默放行。
func (a *app) closeGuardNeedsReveal() bool {
	return !a.background.Load() && a.hwnd != 0 && !windowVisible(a.hwnd)
}

func (a *app) revealBeforeCloseIntent() {
	call(procShowWindow, a.hwnd, swShow)
	a.syncWebviewVisibility(true) // 隐藏期间控制器可见性被收走：显式点亮
	focusHwnd(a.hwnd)
}

func (a *app) handleClose() {
	if a.quitting.Load() {
		call(procDestroyWindow, a.hwnd)
		return
	}
	if a.background.Load() {
		a.hideMainWindow()
		return
	}
	if activeDialog.Load() != nil {
		return
	}
	if a.closeGuardNeedsReveal() {
		a.revealBeforeCloseIntent()
	}
	intent := askCloseIntent(a)
	switch intent {
	case "quit":
		a.hideMainWindow()
		a.performQuit()
	case "stay":
	default:
		if !a.hasTray() {
			// 托盘不可用时不能隐藏：任务栏仍要点得回来
			a.minimizeMainWindow()
			return
		}
		a.hideMainWindow()
	}
}

// windowProc 主窗过程；lParam 以裸指针形参承载（系统消息既有指针也有整型，
// Windows 用户态地址与 Go 堆区间互斥，按指针槽扫描无碰撞）。
func windowProc(hwnd uintptr, message uint32, wParam uintptr, lParam unsafe.Pointer) uintptr {
	switch message {
	case wmGetMinMaxInfo:
		info := (*minMaxInfo)(lParam)
		info.MinTrackX, info.MinTrackY = minWindowWidth, minWindowHeight
		if work, ok := monitorWorkArea(call(procMonitorFromWindow, hwnd, monitorDefaultToNearest)); ok {
			info.MinTrackX, info.MinTrackY = windowTrackMinimum(work, windowDPI(hwnd))
		}
		return 0
	}
	a := activeApp.Load()
	if a == nil {
		return call(procDefWindowProcW, hwnd, uintptr(message), wParam, uintptr(lParam))
	}
	switch message {
	case wmAppTray:
		switch uintptr(lParam) & 0xFFFF {
		case 0x0203, 0x0205: // 左双击 / 右键抬起
			if cmd := a.trayMenu(); cmd == trayCmdShow {
				a.showMainWindow()
			} else if cmd == trayCmdQuit {
				a.performQuit()
			}
		}
		return 0
	case wmAppNavigate:
		if nonce := a.takePendingNav(); nonce != "" {
			a.navigateTo(buildEntryURL(a.currentAppURL(), nonce, a.reloadNextPath()))
		}
		return 0
	case wmAppShow:
		if a.quitAfterEmbed || a.quitting.Load() {
			return 0
		}
		if a.browserMode.Load() {
			// 无窗口服务模式：唤醒即再开系统浏览器（窗口不亮，避免空壳窗）
			a.openExternal(a.serviceURL())
			return 0
		}
		a.showMainWindow()
		return 0
	case wmAppServerDied:
		a.handleServerDied(wParam)
		return 0
	case wmAppServerRestart:
		a.handleServerRestart()
		return 0
	case wmAppQuit:
		a.performQuit()
		return 0
	case wmAppWebFailed:
		a.handleWebFailed(wParam)
		return 0
	case wmAppBridgeReply:
		a.flushBridgeReplies()
		return 0
	case wmClose:
		a.handleClose()
		return 0
	case wmDestroy:
		a.removeTray()
		call(procPostQuitMessage, 0)
		return 0
	case wmShowWindow:
		if wParam == 0 {
			a.syncWebviewVisibility(false)
		} else if !windowIconic(hwnd) {
			a.syncWebviewVisibility(true)
		}
	case wmSize:
		if wParam == sizeMinimized {
			a.syncWebviewVisibility(false)
			return 0
		}
		if windowVisible(hwnd) && !windowIconic(hwnd) {
			a.syncWebviewVisibility(true)
		}
		if a.chromium != nil && a.chromium.GetController() != nil {
			a.chromium.Resize()
		}
		return 0
	case wmPaint:
		if a.chromium == nil && a.hwnd == hwnd && !a.browserMode.Load() {
			a.paintStartup()
			return 0
		}
	case wmEraseBkgnd:
		if a.chromium != nil {
			return 1
		}
	}
	return call(procDefWindowProcW, hwnd, uintptr(message), wParam, uintptr(lParam))
}
