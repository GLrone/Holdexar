//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmAppProgressRefresh = 0x8000 + 21
	wmAppProgressClose   = 0x8000 + 22
	progressTimerID      = 1

	wsPopup          = 0x80000000
	wsExTopmost      = 0x00000008
	wsExToolWindow   = 0x00000080
	wsExLayered      = 0x00080000
	lwaAlpha         = 0x00000002
	swShowNoActivate = 4

	wmPrintClient = 0x0318
	wmPaint       = 0x000F
	wmEraseBg     = 0x0014
	wmTimer       = 0x0113
	wmClose       = 0x0010
	wmDestroy     = 0x0002

	smCxScreen = 0
	smCyScreen = 1

	dtLeft        = 0x00000000
	dtRight       = 0x00000002
	dtSingleLine  = 0x00000020
	dtVCenter     = 0x00000004
	dtEndEllipsis = 0x00008000

	transparentBkMode = 1
	nullPenStock      = 8
)

var (
	modGdi32UH    = windows.NewLazySystemDLL("gdi32.dll")
	modDwmapiUH   = windows.NewLazySystemDLL("dwmapi.dll")
	modKernel32UH = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleWUH = modKernel32UH.NewProc("GetModuleHandleW")
	procRegisterClassExWUH = modUser32UH.NewProc("RegisterClassExW")
	procCreateWindowExWUH  = modUser32UH.NewProc("CreateWindowExW")
	procShowWindowUH       = modUser32UH.NewProc("ShowWindow")
	procSetLayeredAlphaUH  = modUser32UH.NewProc("SetLayeredWindowAttributes")
	procDestroyWindowUH    = modUser32UH.NewProc("DestroyWindow")
	procDefWindowProcWUH   = modUser32UH.NewProc("DefWindowProcW")
	procGetMessageWUH      = modUser32UH.NewProc("GetMessageW")
	procTranslateMessageUH = modUser32UH.NewProc("TranslateMessage")
	procDispatchMessageWUH = modUser32UH.NewProc("DispatchMessageW")
	procPostMessageWUH     = modUser32UH.NewProc("PostMessageW")
	procPostQuitMessageUH  = modUser32UH.NewProc("PostQuitMessage")
	procInvalidateRectUH   = modUser32UH.NewProc("InvalidateRect")
	procUpdateWindowUH     = modUser32UH.NewProc("UpdateWindow")
	procBeginPaintUH       = modUser32UH.NewProc("BeginPaint")
	procEndPaintUH         = modUser32UH.NewProc("EndPaint")
	procGetClientRectUH    = modUser32UH.NewProc("GetClientRect")
	procFillRectUH         = modUser32UH.NewProc("FillRect")
	procDrawTextWUH        = modUser32UH.NewProc("DrawTextW")
	procGetSystemMetricsUH = modUser32UH.NewProc("GetSystemMetrics")
	procSetWindowPosUH     = modUser32UH.NewProc("SetWindowPos")
	procSetTimerUH         = modUser32UH.NewProc("SetTimer")
	procKillTimerUH        = modUser32UH.NewProc("KillTimer")
	procSetProcessDpiCtxUH = modUser32UH.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForWindowUH  = modUser32UH.NewProc("GetDpiForWindow")
	procDwmSetWindowAttrUH = modDwmapiUH.NewProc("DwmSetWindowAttribute")
	procCreateSolidBrushUH = modGdi32UH.NewProc("CreateSolidBrush")
	procCreatePenUH        = modGdi32UH.NewProc("CreatePen")
	procCreateFontWUH      = modGdi32UH.NewProc("CreateFontW")
	procCreateCompatDCUH   = modGdi32UH.NewProc("CreateCompatibleDC")
	procCreateCompatBmpUH  = modGdi32UH.NewProc("CreateCompatibleBitmap")
	procBitBltUH           = modGdi32UH.NewProc("BitBlt")
	procSelectObjectUH     = modGdi32UH.NewProc("SelectObject")
	procDeleteObjectUH     = modGdi32UH.NewProc("DeleteObject")
	procDeleteDCUH         = modGdi32UH.NewProc("DeleteDC")
	procRoundRectUH        = modGdi32UH.NewProc("RoundRect")
	procGetStockObjectUH   = modGdi32UH.NewProc("GetStockObject")
	procSetBkModeUH        = modGdi32UH.NewProc("SetBkMode")
	procSetTextColorUH     = modGdi32UH.NewProc("SetTextColor")
)

type uhWndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSmall  uintptr
}

type uhRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type uhPaintStruct struct {
	HDC         uintptr
	Erase       int32
	RcPaint     uhRect
	Restore     int32
	IncUpdate   int32
	RGBReserved [32]byte
}

type uhMsg struct {
	HWND    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

func uhRGB(r, g, b byte) uintptr {
	return uintptr(uint32(r) | uint32(g)<<8 | uint32(b)<<16)
}

// swapProgressUI 换装原生进度窗：独立 UI 线程消息泵渲染当前阶段、百分比与耗时，不阻塞换装事务线程。
type swapProgressUI struct {
	hwnd      atomic.Uintptr
	startedAt time.Time
	fromVer   string
	toVer     string

	mu       sync.RWMutex
	percent  int
	stage    string
	rollback bool

	closed atomic.Bool
	done   chan struct{}
}

var activeProgressUI atomic.Pointer[swapProgressUI]

func startSwapProgressUI(fromVer, toVer string) *swapProgressUI {
	ui := &swapProgressUI{
		startedAt: time.Now(),
		fromVer:   strings.TrimPrefix(strings.TrimSpace(fromVer), "v"),
		toVer:     strings.TrimPrefix(strings.TrimSpace(toVer), "v"),
		percent:   5,
		stage:     "正在准备升级环境…",
		done:      make(chan struct{}),
	}
	go ui.runLoop()
	return ui
}

func (u *swapProgressUI) Update(percent int, stage string, rollback bool) {
	if u == nil || u.closed.Load() {
		return
	}
	if percent < 0 {
		percent = 0
	} else if percent > 100 {
		percent = 100
	}
	u.mu.Lock()
	if u.percent == percent && (stage == "" || u.stage == stage) && u.rollback == rollback {
		u.mu.Unlock()
		return
	}
	u.percent = percent
	if stage != "" {
		u.stage = stage
	}
	u.rollback = rollback
	u.mu.Unlock()
	if hwnd := u.hwnd.Load(); hwnd != 0 {
		callUH(procPostMessageWUH, hwnd, wmAppProgressRefresh, 0, 0)
	}
}

func (u *swapProgressUI) Close() {
	if u == nil {
		return
	}
	if !u.closed.CompareAndSwap(false, true) {
		return
	}
	hwnd := u.hwnd.Load()
	if hwnd == 0 {
		return
	}
	callUH(procPostMessageWUH, hwnd, wmAppProgressClose, 0, 0)
	select {
	case <-u.done:
	case <-time.After(2 * time.Second):
	}
}

func (u *swapProgressUI) runLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(u.done)
	if u.closed.Load() {
		return
	}

	// Per-Monitor V2 DPI 感知（静默忽略低版本系统不支持）
	if procSetProcessDpiCtxUH.Find() == nil {
		const dpiCtxPerMonitorAwareV2 = ^uintptr(3) // -4
		_, _, _ = procSetProcessDpiCtxUH.Call(dpiCtxPerMonitorAwareV2)
	}

	activeProgressUI.Store(u)
	defer activeProgressUI.Store(nil)

	hInst := callUH(procGetModuleHandleWUH, 0)
	className, err := syscall.UTF16PtrFromString("HoldexarSwapProgressWindow")
	if err != nil {
		return
	}
	wc := uhWndClassEx{
		Size:      uint32(unsafe.Sizeof(uhWndClassEx{})),
		WndProc:   syscall.NewCallback(progressWndProc),
		Instance:  hInst,
		ClassName: className,
	}
	callUH(procRegisterClassExWUH, uintptr(unsafe.Pointer(&wc)))

	baseW, baseH := int32(440), int32(168)
	screenW := int32(callUH(procGetSystemMetricsUH, smCxScreen))
	screenH := int32(callUH(procGetSystemMetricsUH, smCyScreen))
	x := (screenW - baseW) / 2
	y := (screenH - baseH) / 2

	titlePtr, _ := syscall.UTF16PtrFromString("Holdexar 正在升级")
	hwnd := callUH(procCreateWindowExWUH,
		wsExTopmost|wsExToolWindow|wsExLayered,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsPopup,
		uintptr(x), uintptr(y), uintptr(baseW), uintptr(baseH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return
	}
	if dpi := u.dpiScale(hwnd); dpi > 96 {
		scaledW := scalePx(baseW, dpi)
		scaledH := scalePx(baseH, dpi)
		sx := (screenW - scaledW) / 2
		sy := (screenH - scaledH) / 2
		const swpNoZOrder = 0x0004
		const swpNoActivate = 0x0010
		callUH(procSetWindowPosUH, hwnd, 0, uintptr(sx), uintptr(sy), uintptr(scaledW), uintptr(scaledH), swpNoZOrder|swpNoActivate)
	}

	// Win11 原生圆角与深色窗口属性（旧系统自动忽略）
	if procDwmSetWindowAttrUH.Find() == nil {
		var dark int32 = 1
		var corner int32 = 2 // DWMWCP_ROUND
		_, _, _ = procDwmSetWindowAttrUH.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
		_, _, _ = procDwmSetWindowAttrUH.Call(hwnd, 33, uintptr(unsafe.Pointer(&corner)), unsafe.Sizeof(corner))
	}

	u.hwnd.Store(hwnd)
	defer u.hwnd.Store(0)
	if u.closed.Load() {
		callUH(procDestroyWindowUH, hwnd)
		return
	}
	// 完成首帧绘制后再显现，避免系统合成尚未填充的窗口。
	callUH(procSetLayeredAlphaUH, hwnd, 0, 0, lwaAlpha)
	callUH(procShowWindowUH, hwnd, swShowNoActivate)
	callUH(procUpdateWindowUH, hwnd)
	callUH(procSetLayeredAlphaUH, hwnd, 0, 255, lwaAlpha)
	callUH(procSetTimerUH, hwnd, progressTimerID, 1000, 0)

	var m uhMsg
	for {
		r, _, _ := procGetMessageWUH.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		callUH(procTranslateMessageUH, uintptr(unsafe.Pointer(&m)))
		callUH(procDispatchMessageWUH, uintptr(unsafe.Pointer(&m)))
	}
}

func progressWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmEraseBg:
		return 1
	case wmTimer, wmAppProgressRefresh:
		callUH(procInvalidateRectUH, hwnd, 0, 0)
		if msg == wmAppProgressRefresh {
			callUH(procUpdateWindowUH, hwnd)
		}
		return 0
	case wmAppProgressClose:
		callUH(procKillTimerUH, hwnd, progressTimerID)
		callUH(procDestroyWindowUH, hwnd)
		return 0
	case wmClose:
		// 换装事务进行中禁止手动关闭窗口，防止中断观测
		return 0
	case wmDestroy:
		callUH(procPostQuitMessageUH, 0)
		return 0
	case wmPrintClient:
		if ui := activeProgressUI.Load(); ui != nil && wParam != 0 {
			ui.draw(hwnd, wParam)
			return 0
		}
	case wmPaint:
		if ui := activeProgressUI.Load(); ui != nil {
			ui.paint(hwnd)
			return 0
		}
	}
	return callUH(procDefWindowProcWUH, hwnd, msg, wParam, lParam)
}

func (u *swapProgressUI) dpiScale(hwnd uintptr) int32 {
	if procGetDpiForWindowUH.Find() == nil {
		if dpi := callUH(procGetDpiForWindowUH, hwnd); dpi >= 96 {
			return int32(dpi)
		}
	}
	return 96
}

func scalePx(px, dpi int32) int32 {
	return (px*dpi + 48) / 96
}

func createUIFont(height int32, weight int32) uintptr {
	face, _ := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	return callUH(procCreateFontWUH,
		uintptr(uint32(-height)), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)),
	)
}

func drawTextLine(hdc uintptr, text string, r *uhRect, color uintptr, flags uintptr) {
	ptr, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	callUH(procSetTextColorUH, hdc, color)
	callUH(procDrawTextWUH, hdc, uintptr(unsafe.Pointer(ptr)), ^uintptr(0), uintptr(unsafe.Pointer(r)), flags)
}

func (u *swapProgressUI) captions(pct int, rollback bool) (title, version, hint string) {
	title = "Holdexar 正在更新"
	hint = "请保持电脑运行，更新完成后会自动打开应用。"
	if rollback {
		title = "Holdexar 正在恢复"
		hint = "更新未完成，请等待原版本恢复。"
		if u.fromVer != "" {
			version = "恢复到 v" + u.fromVer
		}
	} else if u.toVer != "" {
		version = "v" + u.toVer
		if u.fromVer != "" {
			version = "v" + u.fromVer + " → " + version
		}
	}
	if pct == 100 && !rollback {
		title = "Holdexar 更新完成"
		hint = "可以继续使用应用。"
	}
	return
}

func (u *swapProgressUI) paint(hwnd uintptr) {
	var ps uhPaintStruct
	hdc := callUH(procBeginPaintUH, hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer callUH(procEndPaintUH, hwnd, uintptr(unsafe.Pointer(&ps)))
	u.draw(hwnd, hdc)
}

func (u *swapProgressUI) draw(hwnd, hdc uintptr) {
	var rc uhRect
	callUH(procGetClientRectUH, hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
	if w <= 0 || h <= 0 {
		return
	}

	memDC := callUH(procCreateCompatDCUH, hdc)
	memBmp := callUH(procCreateCompatBmpUH, hdc, uintptr(w), uintptr(h))
	oldBmp := callUH(procSelectObjectUH, memDC, memBmp)
	defer func() {
		callUH(procSelectObjectUH, memDC, oldBmp)
		callUH(procDeleteObjectUH, memBmp)
		callUH(procDeleteDCUH, memDC)
	}()

	u.mu.RLock()
	pct := u.percent
	stage := u.stage
	rollback := u.rollback
	u.mu.RUnlock()

	dpi := u.dpiScale(hwnd)
	pad := scalePx(24, dpi)

	// 深色主背景 + 外框细边
	bgBrush := callUH(procCreateSolidBrushUH, uhRGB(0x16, 0x20, 0x2D))
	callUH(procFillRectUH, memDC, uintptr(unsafe.Pointer(&rc)), bgBrush)
	callUH(procDeleteObjectUH, bgBrush)

	accentColor := uhRGB(0x66, 0xC0, 0xF4)
	if rollback {
		accentColor = uhRGB(0xE5, 0xA9, 0x3C)
	}
	topStripe := uhRect{Left: 0, Top: 0, Right: w, Bottom: scalePx(3, dpi)}
	stripeBrush := callUH(procCreateSolidBrushUH, accentColor)
	callUH(procFillRectUH, memDC, uintptr(unsafe.Pointer(&topStripe)), stripeBrush)
	callUH(procDeleteObjectUH, stripeBrush)

	borderPen := callUH(procCreatePenUH, 0, 1, uhRGB(0x2A, 0x47, 0x5E))
	oldPen := callUH(procSelectObjectUH, memDC, borderPen)
	nullBrush := callUH(procGetStockObjectUH, 5) // HOLLOW_BRUSH
	oldBrush := callUH(procSelectObjectUH, memDC, nullBrush)
	callUH(procRoundRectUH, memDC, 0, 0, uintptr(w), uintptr(h), 0, 0)
	callUH(procSelectObjectUH, memDC, oldBrush)
	callUH(procSelectObjectUH, memDC, oldPen)
	callUH(procDeleteObjectUH, borderPen)

	callUH(procSetBkModeUH, memDC, transparentBkMode)

	title, version, hint := u.captions(pct, rollback)
	titleFont := createUIFont(scalePx(16, dpi), 700)
	oldFont := callUH(procSelectObjectUH, memDC, titleFont)
	titleRect := uhRect{Left: pad, Top: scalePx(14, dpi), Right: w - pad - scalePx(100, dpi), Bottom: scalePx(40, dpi)}
	drawTextLine(memDC, title, &titleRect, uhRGB(0xF0, 0xF6, 0xFC), dtLeft|dtSingleLine|dtVCenter)

	verFont := createUIFont(scalePx(12, dpi), 500)
	callUH(procSelectObjectUH, memDC, verFont)
	muted := uhRGB(0xA1, 0xB8, 0xCE)
	elapsed := int(time.Since(u.startedAt) / time.Second)
	timeRect := uhRect{Left: titleRect.Right, Top: titleRect.Top, Right: w - pad, Bottom: titleRect.Bottom}
	drawTextLine(memDC, fmt.Sprintf("已用 %02d:%02d", elapsed/60, elapsed%60), &timeRect, muted, dtRight|dtSingleLine|dtVCenter)
	if version != "" {
		verRect := uhRect{Left: pad, Top: scalePx(40, dpi), Right: w - pad, Bottom: scalePx(60, dpi)}
		drawTextLine(memDC, version, &verRect, muted, dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis)
	}

	stageFont := createUIFont(scalePx(13, dpi), 400)
	callUH(procSelectObjectUH, memDC, stageFont)
	stageRect := uhRect{Left: pad, Top: scalePx(70, dpi), Right: w - pad - scalePx(56, dpi), Bottom: scalePx(92, dpi)}
	drawTextLine(memDC, stage, &stageRect, uhRGB(0xC7, 0xD5, 0xE0), dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis)

	statText := fmt.Sprintf("%d%%", pct)
	if rollback {
		statText = "恢复中"
	}
	statRect := uhRect{Left: stageRect.Right, Top: stageRect.Top, Right: w - pad, Bottom: stageRect.Bottom}
	drawTextLine(memDC, statText, &statRect, accentColor, dtRight|dtSingleLine|dtVCenter)

	// 进度条轨道与前景
	barTop := scalePx(100, dpi)
	barH := scalePx(10, dpi)
	barW := w - pad*2
	radius := scalePx(5, dpi)
	nullPen := callUH(procGetStockObjectUH, nullPenStock)
	prevPen := callUH(procSelectObjectUH, memDC, nullPen)
	trackBrush := callUH(procCreateSolidBrushUH, uhRGB(0x24, 0x34, 0x47))
	prevBrush := callUH(procSelectObjectUH, memDC, trackBrush)
	callUH(procRoundRectUH, memDC, uintptr(pad), uintptr(barTop), uintptr(pad+barW), uintptr(barTop+barH), uintptr(radius), uintptr(radius))
	callUH(procSelectObjectUH, memDC, prevBrush)
	callUH(procDeleteObjectUH, trackBrush)

	if pct > 0 {
		fillW := (barW * int32(pct)) / 100
		if fillW < barH {
			fillW = barH
		}
		if fillW > barW {
			fillW = barW
		}
		fillBrush := callUH(procCreateSolidBrushUH, accentColor)
		callUH(procSelectObjectUH, memDC, fillBrush)
		callUH(procRoundRectUH, memDC, uintptr(pad), uintptr(barTop), uintptr(pad+fillW), uintptr(barTop+barH), uintptr(radius), uintptr(radius))
		callUH(procSelectObjectUH, memDC, prevBrush)
		callUH(procDeleteObjectUH, fillBrush)
	}
	callUH(procSelectObjectUH, memDC, prevPen)

	// 底部提示
	callUH(procSelectObjectUH, memDC, verFont)
	hintRect := uhRect{Left: pad, Top: scalePx(122, dpi), Right: w - pad, Bottom: scalePx(148, dpi)}
	drawTextLine(memDC, hint, &hintRect, muted, dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis)

	callUH(procSelectObjectUH, memDC, oldFont)
	callUH(procDeleteObjectUH, titleFont)
	callUH(procDeleteObjectUH, verFont)
	callUH(procDeleteObjectUH, stageFont)

	const srcCopy = 0x00CC0020
	callUH(procBitBltUH, hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}
