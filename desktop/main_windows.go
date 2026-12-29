//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	windowClassName = "CollieDesktopWindow"
	windowTitle     = "Collie"
	mutexName       = "Local\\CollieDesktopSingleton"

	// Win32 messages
	wmNull           = 0x0000
	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmClose          = 0x0010
	wmCopyData       = 0x004a
	wmEndSession     = 0x0016
	wmSettingChange  = 0x001A
	wmContextMenu    = 0x007B
	wmSetIcon        = 0x0080
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmExitSizeMove   = 0x0232
	wmDPIChanged     = 0x02E0
	wmApp            = 0x8000
	wmTray           = wmApp + 1
	wmActivateWindow = wmApp + 2
	wmNavTarget      = wmApp + 3
	wmShowWaiting    = wmApp + 4

	// Window styles and commands
	wsOverlappedWindow = 0x00CF0000
	swHide             = 0
	swShowNormal       = 1
	swShowMaximized    = 3
	swShow             = 5
	swRestore          = 9

	sizeRestored  = 0
	sizeMinimized = 1
	sizeMaximized = 2

	iconSmall = 0
	iconBig   = 1

	smCxIcon   = 11
	smCxSmIcon = 49

	idcArrow  = 32512
	mbIconErr = 0x00000010
	mbOK      = 0x00000000

	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010

	dwmUseImmersiveDarkMode = 20
	monitorInfoPrimary      = 0x00000001
	wpfLength               = 44
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")

	procRegisterClassExW           = user32.NewProc("RegisterClassExW")
	procCreateWindowExW            = user32.NewProc("CreateWindowExW")
	procDefWindowProcW             = user32.NewProc("DefWindowProcW")
	procDestroyWindow              = user32.NewProc("DestroyWindow")
	procShowWindow                 = user32.NewProc("ShowWindow")
	procUpdateWindow               = user32.NewProc("UpdateWindow")
	procGetMessageW                = user32.NewProc("GetMessageW")
	procTranslateMessage           = user32.NewProc("TranslateMessage")
	procDispatchMessageW           = user32.NewProc("DispatchMessageW")
	procPostQuitMessage            = user32.NewProc("PostQuitMessage")
	procPostMessageW               = user32.NewProc("PostMessageW")
	procSendMessageW               = user32.NewProc("SendMessageW")
	procFindWindowW                = user32.NewProc("FindWindowW")
	procSetForegroundWindow        = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop           = user32.NewProc("BringWindowToTop")
	procIsIconic                   = user32.NewProc("IsIconic")
	procIsZoomed                   = user32.NewProc("IsZoomed")
	procIsWindowVisible            = user32.NewProc("IsWindowVisible")
	procGetWindowRect              = user32.NewProc("GetWindowRect")
	procGetWindowPlacement         = user32.NewProc("GetWindowPlacement")
	procSetWindowPos               = user32.NewProc("SetWindowPos")
	procSetClassLongPtrW           = user32.NewProc("SetClassLongPtrW")
	procInvalidateRect             = user32.NewProc("InvalidateRect")
	procLoadCursorW                = user32.NewProc("LoadCursorW")
	procDestroyIcon                = user32.NewProc("DestroyIcon")
	procCreateIconFromResourceEx   = user32.NewProc("CreateIconFromResourceEx")
	procGetSystemMetrics           = user32.NewProc("GetSystemMetrics")
	procGetSystemMetricsForDpi     = user32.NewProc("GetSystemMetricsForDpi")
	procGetDpiForWindow            = user32.NewProc("GetDpiForWindow")
	procSetProcessDpiAwarenessCtx  = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware         = user32.NewProc("SetProcessDPIAware")
	procEnumDisplayMonitors        = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW            = user32.NewProc("GetMonitorInfoW")
	procRegisterWindowMessageW     = user32.NewProc("RegisterWindowMessageW")
	procGetCursorPos               = user32.NewProc("GetCursorPos")
	procCreatePopupMenu            = user32.NewProc("CreatePopupMenu")
	procAppendMenuW                = user32.NewProc("AppendMenuW")
	procTrackPopupMenu             = user32.NewProc("TrackPopupMenu")
	procDestroyMenu                = user32.NewProc("DestroyMenu")
	procMessageBoxW                = user32.NewProc("MessageBoxW")
	procGetModuleHandleW           = kernel32.NewProc("GetModuleHandleW")
	procLstrcmpiW                  = kernel32.NewProc("lstrcmpiW")
	procRtlMoveMemory              = kernel32.NewProc("RtlMoveMemory")
	procShellNotifyIconW           = shell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW              = shell32.NewProc("ShellExecuteW")
	procDwmSetWindowAttribute      = dwmapi.NewProc("DwmSetWindowAttribute")
	procCreateSolidBrush           = gdi32.NewProc("CreateSolidBrush")
	procDeleteObject               = gdi32.NewProc("DeleteObject")
)

type point struct {
	X int32
	Y int32
}

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type msg struct {
	HWnd    uintptr
	Message uint32
	_       uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	_       uint32
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    point
	PtMaxPosition    point
	RcNormalPosition rect
}

type desktopApp struct {
	hwnd              uintptr
	configPath        string
	configURL         string // persisted URL in config.json (unaffected by temporary -url override)
	targetURL         string
	dataPath          string
	chromium          *edge.Chromium
	nwHandler         *newWindowRequestedHandler
	tray              *trayIcon
	notifyToken       string
	pendingHash       string
	icons             iconSet
	bgBrush           uintptr
	darkMode          bool
	lastMaximized     bool
	ready             bool
	hasNormalRect     bool
	normalRect        rect
	showingWaiting    bool
	taskbarCreatedMsg uint32

	probeMu     sync.Mutex
	probeCancel context.CancelFunc
	shutting    bool
	savedOnExit bool
}

var (
	currentApp      *desktopApp
	monitorCollect  []WorkArea
	enumMonitorProc = windows.NewCallback(enumMonitorCallback)
)

func init() {
	runtime.LockOSThread()
}

func main() {
	runtime.LockOSThread()

	urlFlag := flag.String("url", "", "override Collie web URL (http:// or https://)")
	flag.Parse()

	enableDPIAwareness()

	classPtr, err := windows.UTF16PtrFromString(windowClassName)
	if err != nil {
		showErrorBox("Collie", err.Error())
		os.Exit(1)
	}
	mutexPtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		showErrorBox("Collie", err.Error())
		os.Exit(1)
	}
	hMutex, mutexErr := windows.CreateMutex(nil, false, mutexPtr)
	if hMutex != 0 {
		defer windows.CloseHandle(hMutex)
	}
	if mutexErr == windows.ERROR_ALREADY_EXISTS {
		existing, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(classPtr)), 0)
		if existing != 0 {
			procSetForegroundWindow.Call(existing)
			procPostMessageW.Call(existing, wmActivateWindow, 0, 0)
		}
		return
	}

	cfgPath, err := ConfigPath()
	if err != nil {
		showErrorBox("Collie", "无法确定配置目录："+err.Error())
		os.Exit(1)
	}
	cfg, cfgErr := LoadConfig(cfgPath)
	if cfgErr != nil {
		cfg = DefaultConfig()
	}

	configURL := cfg.URL
	targetURL := cfg.URL
	if strings.TrimSpace(*urlFlag) != "" {
		validated, vErr := ValidateURL(*urlFlag)
		if vErr != nil {
			showErrorBox("Collie", "无效的 -url 参数："+vErr.Error())
			os.Exit(1)
		}
		targetURL = validated
	} else {
		validated, vErr := ValidateURL(targetURL)
		if vErr != nil {
			targetURL = defaultURL
			configURL = defaultURL
		} else {
			targetURL = validated
			configURL = validated
		}
	}

	dataPath, err := WebViewDataPath()
	if err != nil {
		showErrorBox("Collie", "无法确定 WebView2 数据目录："+err.Error())
		os.Exit(1)
	}
	if err := os.MkdirAll(dataPath, 0o755); err != nil {
		showErrorBox("Collie", "无法创建 WebView2 数据目录："+err.Error())
		os.Exit(1)
	}

	// Start a quick initial reachability check while WebView2 initializes.
	initialProbe := make(chan bool, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), quickTimeout)
		defer cancel()
		initialProbe <- ProbeURL(ctx, targetURL, NewProbeClient(quickTimeout))
	}()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	dark := isDarkTheme()
	bgBrush := createBgBrush(dark)
	icons := loadAppIcons(96)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	app := &desktopApp{
		configPath:    cfgPath,
		configURL:     configURL,
		targetURL:     targetURL,
		dataPath:      dataPath,
		icons:         icons,
		bgBrush:       bgBrush,
		darkMode:      dark,
		lastMaximized: cfg.Maximized,
	}
	currentApp = app

	if tbName, tbErr := windows.UTF16PtrFromString("TaskbarCreated"); tbErr == nil {
		r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbName)))
		app.taskbarCreatedMsg = uint32(r)
	}

	wcx := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   windows.NewCallback(wndProc),
		HInstance:     hInstance,
		HIcon:         icons.big,
		HCursor:       cursor,
		HbrBackground: bgBrush,
		LpszClassName: classPtr,
		HIconSm:       icons.small,
	}
	if atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcx))); atom == 0 {
		icons.destroy()
		deleteBrush(bgBrush)
		showErrorBox("Collie", "注册窗口类失败："+regErr.Error())
		os.Exit(1)
	}

	monitors := listMonitorWorkAreas()
	x, y, w, h, _ := ResolveWindowBounds(cfg, monitors)
	titlePtr, _ := windows.UTF16PtrFromString(windowTitle)

	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsOverlappedWindow,
		uintptr(x),
		uintptr(y),
		uintptr(w),
		uintptr(h),
		0,
		0,
		hInstance,
		0,
	)
	if hwnd == 0 {
		icons.destroy()
		deleteBrush(bgBrush)
		showErrorBox("Collie", "创建窗口失败："+createErr.Error())
		os.Exit(1)
	}
	app.hwnd = hwnd

	applyDarkTitleBar(hwnd, dark)
	if dpi := windowDPI(hwnd); dpi > 0 && dpi != 96 {
		app.reloadIcons(dpi)
	} else {
		applyWindowIcons(hwnd, app.icons)
	}

	showCmd := swShowNormal
	if cfg.Maximized {
		showCmd = swShowMaximized
	}
	procShowWindow.Call(hwnd, uintptr(showCmd))
	procUpdateWindow.Call(hwnd)
	if cfg.Maximized {
		app.normalRect = rect{Left: x, Top: y, Right: x + w, Bottom: y + h}
		app.hasNormalRect = true
	} else {
		app.captureNormalRect()
	}
	app.ready = true

	app.tray = newTrayIcon(hwnd, app.icons.tray, wmTray, windowTitle)
	app.tray.add()
	app.notifyToken = rand.Text()

	chromium := edge.NewChromium()
	chromium.DataPath = dataPath
	chromium.SetErrorCallback(func(err error) {
		showErrorBox("Collie WebView2 错误", err.Error())
	})
	chromium.NavigationCompletedCallback = app.onNavigationCompleted
	app.chromium = chromium

	if ok := chromium.Embed(hwnd); !ok {
		showErrorBox("Collie", "初始化 WebView2 失败，请确认系统已安装 Microsoft Edge WebView2 运行时。")
		procDestroyWindow.Call(hwnd)
		os.Exit(1)
	}

	applyWebViewBackground(chromium, dark)
	chromium.Init(notificationScript(targetURL, app.notifyToken))
	configureWebViewSettings(chromium)
	if h, err := attachNewWindowHandler(chromium); err == nil {
		app.nwHandler = h
	}
	chromium.Resize()

	reachable := <-initialProbe
	if reachable {
		app.showingWaiting = false
		chromium.Navigate(targetURL)
	} else {
		app.showWaitingPage("正在等待 Collie 本地服务就绪…")
		app.ensureProbeLoop()
	}

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	runtime.KeepAlive(app.nwHandler)
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	app := currentApp
	if app != nil && app.taskbarCreatedMsg != 0 && message == app.taskbarCreatedMsg {
		if app.tray != nil {
			app.tray.reAdd()
		}
		return 0
	}

	switch message {
	case wmClose:
		if app != nil {
			app.saveWindowState()
		}
		procShowWindow.Call(hwnd, swHide)
		return 0

	case wmSize:
		prevMax := false
		if app != nil {
			prevMax = app.lastMaximized
		}
		switch wParam {
		case sizeMaximized:
			if app != nil {
				app.lastMaximized = true
			}
		case sizeRestored:
			if app != nil {
				app.lastMaximized = false
			}
		}
		if app != nil && app.ready && prevMax != app.lastMaximized {
			if wParam == sizeRestored {
				app.captureNormalRect()
			}
			app.saveWindowState()
		}
		if app != nil && wParam != sizeMinimized && app.chromium != nil {
			app.chromium.Resize()
		}
		return 0

	case wmExitSizeMove:
		if app != nil && app.ready {
			app.captureNormalRect()
			app.saveWindowState()
		}
		return 0

	case wmDPIChanged:
		if app != nil {
			dpi := uint32(wParam & 0xFFFF)
			if lParam != 0 {
				var r rect
				procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&r)), lParam, unsafe.Sizeof(r))
				procSetWindowPos.Call(
					hwnd,
					0,
					uintptr(r.Left),
					uintptr(r.Top),
					uintptr(r.Right-r.Left),
					uintptr(r.Bottom-r.Top),
					swpNoZOrder|swpNoActivate,
				)
			}
			app.reloadIcons(dpi)
			if app.chromium != nil {
				app.chromium.Resize()
			}
		}
		return 0

	case wmSettingChange:
		if app != nil && isImmersiveColorSettingChange(lParam) {
			app.refreshTheme()
		}
		return 0

	case wmTray:
		if app != nil {
			app.handleTrayMessage(lParam)
		}
		return 0

	case wmCopyData:
		if app != nil && !app.shutting && app.receiveNotification(lParam) {
			return 1
		}
		return 0

	case wmActivateWindow:
		restoreAndFocus(hwnd)
		return 0

	case wmNavTarget:
		if app != nil && !app.shutting && app.chromium != nil {
			app.stopProbeLoop()
			app.showingWaiting = false
			app.navigateTarget()
		}
		return 0

	case wmShowWaiting:
		if app != nil && !app.shutting && app.chromium != nil {
			app.showWaitingPage("暂时无法连接 Collie，正在自动重试…")
			app.ensureProbeLoop()
		}
		return 0

	case wmEndSession:
		if app != nil && wParam != 0 {
			app.saveWindowState()
			if app.tray != nil {
				app.tray.remove()
			}
		}
		return 0

	case wmDestroy:
		if app != nil {
			app.shutting = true
			app.stopProbeLoop()
			if !app.savedOnExit {
				app.saveWindowState()
			}
			if app.tray != nil {
				app.tray.remove()
			}
			if app.chromium != nil {
				app.chromium.ShuttingDown()
			}
			app.icons.destroy()
			deleteBrush(app.bgBrush)
			app.bgBrush = 0
		}
		procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (app *desktopApp) handleTrayMessage(lParam uintptr) {
	switch uint32(lParam & 0xFFFF) {
	case wmLButtonUp, wmLButtonDblClk:
		restoreAndFocus(app.hwnd)
	case ninBalloonUserClick:
		restoreAndFocus(app.hwnd)
		if app.tray != nil && app.tray.hash != "" && app.chromium != nil && !app.shutting {
			app.pendingHash, app.tray.hash = app.tray.hash, ""
			if !app.showingWaiting {
				app.navigateTarget()
			}
		}
	case wmRButtonUp, wmContextMenu:
		if app.tray == nil {
			return
		}
		switch app.tray.showContextMenu() {
		case trayMenuOpen:
			restoreAndFocus(app.hwnd)
		case trayMenuReload:
			app.reloadOrReconnect()
		case trayMenuQuit:
			app.quit()
		}
	}
}

func (app *desktopApp) navigateTarget() {
	target := app.targetURL
	if app.pendingHash != "" {
		base, _, _ := strings.Cut(target, "#")
		target = base + app.pendingHash
		app.pendingHash = ""
	}
	app.chromium.Navigate(target)
}

func (app *desktopApp) reloadOrReconnect() {
	if app.chromium == nil || app.shutting {
		return
	}
	if app.showingWaiting {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			if ProbeURL(ctx, app.targetURL, NewProbeClient(probeTimeout)) {
				procPostMessageW.Call(app.hwnd, wmNavTarget, 0, 0)
			}
		}()
		app.ensureProbeLoop()
		return
	}
	reloadWebView(app.chromium)
}

func (app *desktopApp) quit() {
	if app.shutting {
		return
	}
	app.saveWindowState()
	app.savedOnExit = true
	if app.tray != nil {
		app.tray.remove()
	}
	procDestroyWindow.Call(app.hwnd)
}

func (app *desktopApp) showWaitingPage(status string) {
	if app.chromium == nil {
		return
	}
	app.showingWaiting = true
	app.chromium.NavigateToString(BuildWaitingHTML(app.targetURL, status))
}

func (app *desktopApp) ensureProbeLoop() {
	app.probeMu.Lock()
	if app.probeCancel != nil || app.shutting {
		app.probeMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	app.probeCancel = cancel
	hwnd := app.hwnd
	targetURL := app.targetURL
	app.probeMu.Unlock()

	go func() {
		defer func() {
			app.probeMu.Lock()
			app.probeCancel = nil
			app.probeMu.Unlock()
		}()
		client := NewProbeClient(probeTimeout)
		ticker := time.NewTicker(probeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				reqCtx, reqCancel := context.WithTimeout(ctx, probeTimeout)
				ok := ProbeURL(reqCtx, targetURL, client)
				reqCancel()
				if ok {
					procPostMessageW.Call(hwnd, wmNavTarget, 0, 0)
					return
				}
			}
		}
	}()
}

func (app *desktopApp) stopProbeLoop() {
	app.probeMu.Lock()
	cancel := app.probeCancel
	app.probeCancel = nil
	app.probeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (app *desktopApp) onNavigationCompleted(sender *edge.ICoreWebView2, args *edge.ICoreWebView2NavigationCompletedEventArgs) {
	if app.shutting || sender == nil || app.showingWaiting {
		return
	}
	failed, status := readNavigationFailure(args)
	if !failed || !isConnectivityWebError(status) {
		return
	}
	src, err := sender.GetSource()
	if err != nil || !SameOrigin(app.targetURL, src) {
		return
	}
	procPostMessageW.Call(app.hwnd, wmShowWaiting, 0, 0)
}

func (app *desktopApp) captureNormalRect() {
	if app.hwnd == 0 {
		return
	}
	vis, _, _ := procIsWindowVisible.Call(app.hwnd)
	if vis == 0 {
		return
	}
	iconic, _, _ := procIsIconic.Call(app.hwnd)
	zoomed, _, _ := procIsZoomed.Call(app.hwnd)
	if iconic != 0 || zoomed != 0 {
		return
	}
	var r rect
	ok, _, _ := procGetWindowRect.Call(app.hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return
	}
	if int(r.Right-r.Left) < minWidth || int(r.Bottom-r.Top) < minHeight {
		return
	}
	app.normalRect = r
	app.hasNormalRect = true
}

func (app *desktopApp) saveWindowState() {
	if app.hwnd == 0 {
		return
	}
	app.captureNormalRect()
	var rc rect
	var showCmd uint32
	if app.hasNormalRect {
		rc = app.normalRect
	} else {
		var wp windowPlacement
		wp.Length = wpfLength
		r, _, _ := procGetWindowPlacement.Call(app.hwnd, uintptr(unsafe.Pointer(&wp)))
		if r == 0 {
			return
		}
		rc = wp.RcNormalPosition
		showCmd = wp.ShowCmd
	}
	zoomed, _, _ := procIsZoomed.Call(app.hwnd)
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	cfg := Config{
		URL:       app.configURL,
		X:         int(rc.Left),
		Y:         int(rc.Top),
		Width:     w,
		Height:    h,
		Maximized: app.lastMaximized || zoomed != 0 || showCmd == swShowMaximized,
	}
	_ = SaveConfig(app.configPath, cfg)
}

func (app *desktopApp) refreshTheme() {
	dark := isDarkTheme()
	if dark == app.darkMode {
		return
	}
	app.darkMode = dark
	applyDarkTitleBar(app.hwnd, dark)
	newBrush := createBgBrush(dark)
	if newBrush != 0 {
		gclpHbrBackground := ^uintptr(9) // GCLP_HBRBACKGROUND = -10
		procSetClassLongPtrW.Call(app.hwnd, gclpHbrBackground, newBrush)
		deleteBrush(app.bgBrush)
		app.bgBrush = newBrush
		procInvalidateRect.Call(app.hwnd, 0, 1)
	}
	if app.chromium != nil {
		applyWebViewBackground(app.chromium, dark)
	}
}

func (app *desktopApp) reloadIcons(dpi uint32) {
	next := loadAppIcons(dpi)
	if next.big == 0 && next.small == 0 && next.tray == 0 {
		return
	}
	old := app.icons
	app.icons = next
	applyWindowIcons(app.hwnd, next)
	if app.tray != nil && next.tray != 0 {
		app.tray.updateIcon(next.tray)
	}
	old.destroy()
}

func applyWindowIcons(hwnd uintptr, set iconSet) {
	if set.big != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, set.big)
	}
	if set.small != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, set.small)
	}
}

func restoreAndFocus(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	app := currentApp
	iconic, _, _ := procIsIconic.Call(hwnd)
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if app != nil && app.lastMaximized && (iconic != 0 || vis == 0) {
		procShowWindow.Call(hwnd, swShowMaximized)
	} else if iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swShow)
	}
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)
}

func enableDPIAwareness() {
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
		ctx := ^uintptr(3)
		r, _, _ := procSetProcessDpiAwarenessCtx.Call(ctx)
		if r != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

func windowDPI(hwnd uintptr) uint32 {
	if procGetDpiForWindow.Find() == nil {
		v, _, _ := procGetDpiForWindow.Call(hwnd)
		if v > 0 {
			return uint32(v)
		}
	}
	return 96
}

func isDarkTheme() bool {
	k, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetIntegerValue("AppsUseLightTheme")
	if err != nil {
		return false
	}
	return val == 0
}

func applyDarkTitleBar(hwnd uintptr, dark bool) {
	if procDwmSetWindowAttribute.Find() != nil {
		return
	}
	var v uint32
	if dark {
		v = 1
	}
	procDwmSetWindowAttribute.Call(hwnd, dwmUseImmersiveDarkMode, uintptr(unsafe.Pointer(&v)), 4)
}

func isImmersiveColorSettingChange(lParam uintptr) bool {
	if lParam == 0 {
		return true
	}
	target, err := windows.UTF16PtrFromString("ImmersiveColorSet")
	if err != nil {
		return false
	}
	r, _, _ := procLstrcmpiW.Call(lParam, uintptr(unsafe.Pointer(target)))
	return int32(r) == 0
}

func createBgBrush(dark bool) uintptr {
	// Win32 COLORREF is 0x00BBGGRR matching Alpine Slate tokens (#fcfcfd / #0d1016).
	colorRef := uintptr(0x00FDFCFC)
	if dark {
		colorRef = 0x0016100D
	}
	h, _, _ := procCreateSolidBrush.Call(colorRef)
	return h
}

func deleteBrush(h uintptr) {
	if h != 0 {
		procDeleteObject.Call(h)
	}
}

func applyWebViewBackground(chromium *edge.Chromium, dark bool) {
	if dark {
		chromium.SetBackgroundColour(0x0d, 0x10, 0x16, 0xff)
	} else {
		chromium.SetBackgroundColour(0xfc, 0xfc, 0xfd, 0xff)
	}
}

func configureWebViewSettings(chromium *edge.Chromium) {
	settings, err := chromium.GetSettings()
	if err != nil || settings == nil {
		return
	}
	_ = settings.PutIsStatusBarEnabled(false)
	_ = settings.PutAreDevToolsEnabled(true)
	_ = settings.PutAreDefaultContextMenusEnabled(true)
	_ = settings.PutIsZoomControlEnabled(true)
	_ = settings.PutIsBuiltInErrorPageEnabled(false)
}

func listMonitorWorkAreas() []WorkArea {
	monitorCollect = nil
	procEnumDisplayMonitors.Call(0, 0, enumMonitorProc, 0)
	out := make([]WorkArea, len(monitorCollect))
	copy(out, monitorCollect)
	return out
}

func enumMonitorCallback(hMonitor, _ uintptr, _ *rect, _ uintptr) uintptr {
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	r, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi)))
	if r != 0 {
		wa := WorkArea{
			Left:   mi.RcWork.Left,
			Top:    mi.RcWork.Top,
			Right:  mi.RcWork.Right,
			Bottom: mi.RcWork.Bottom,
		}
		if mi.DwFlags&monitorInfoPrimary != 0 {
			monitorCollect = append([]WorkArea{wa}, monitorCollect...)
		} else {
			monitorCollect = append(monitorCollect, wa)
		}
	}
	return 1
}

func showErrorBox(title, body string) {
	tPtr, _ := windows.UTF16PtrFromString(title)
	bPtr, _ := windows.UTF16PtrFromString(body)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(bPtr)), uintptr(unsafe.Pointer(tPtr)), mbOK|mbIconErr)
	fmt.Fprintln(os.Stderr, title+": "+body)
}
