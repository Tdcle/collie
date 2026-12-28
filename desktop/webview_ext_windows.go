//go:build windows

package main

import (
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

const (
	eNoInterface = 0x80004002
	sOK          = 0
)

var (
	iidIUnknown = windows.GUID{
		Data1: 0x00000000,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidNewWindowRequestedHandler = windows.GUID{
		Data1: 0xd4c185fe,
		Data2: 0xc81c,
		Data3: 0x4989,
		Data4: [8]byte{0x97, 0xaf, 0x2d, 0x3f, 0xa7, 0xab, 0x56, 0x51},
	}
)

// rawCoreWebView2Vtbl covers ICoreWebView2 slots 0..45 (matches go-webview2 v1.0.23 corewebview2.go).
type rawCoreWebView2Vtbl struct {
	queryInterface                         uintptr
	addRef                                 uintptr
	release                                uintptr
	getSettings                            uintptr
	getSource                              uintptr
	navigate                               uintptr
	navigateToString                       uintptr
	addNavigationStarting                  uintptr
	removeNavigationStarting               uintptr
	addContentLoading                      uintptr
	removeContentLoading                   uintptr
	addSourceChanged                       uintptr
	removeSourceChanged                    uintptr
	addHistoryChanged                      uintptr
	removeHistoryChanged                   uintptr
	addNavigationCompleted                 uintptr
	removeNavigationCompleted              uintptr
	addFrameNavigationStarting             uintptr
	removeFrameNavigationStarting          uintptr
	addFrameNavigationCompleted            uintptr
	removeFrameNavigationCompleted         uintptr
	addScriptDialogOpening                 uintptr
	removeScriptDialogOpening              uintptr
	addPermissionRequested                 uintptr
	removePermissionRequested              uintptr
	addProcessFailed                       uintptr
	removeProcessFailed                    uintptr
	addScriptToExecuteOnDocumentCreated    uintptr
	removeScriptToExecuteOnDocumentCreated uintptr
	executeScript                          uintptr
	capturePreview                         uintptr
	reload                                 uintptr
	postWebMessageAsJSON                   uintptr
	postWebMessageAsString                 uintptr
	addWebMessageReceived                  uintptr
	removeWebMessageReceived               uintptr
	callDevToolsProtocolMethod             uintptr
	getBrowserProcessID                    uintptr
	getCanGoBack                           uintptr
	getCanGoForward                        uintptr
	goBack                                 uintptr
	goForward                              uintptr
	getDevToolsProtocolEventReceiver       uintptr
	stop                                   uintptr
	addNewWindowRequested                  uintptr
	removeNewWindowRequested               uintptr
}

type rawCoreWebView2 struct {
	vtbl *rawCoreWebView2Vtbl
}

type newWindowArgsVtbl struct {
	queryInterface    uintptr
	addRef            uintptr
	release           uintptr
	getURI            uintptr
	putNewWindow      uintptr
	getNewWindow      uintptr
	putHandled        uintptr
	getHandled        uintptr
	getIsUserInit     uintptr
	getWindowFeatures uintptr
	getDeferral       uintptr
}

type newWindowRequestedEventArgs struct {
	vtbl *newWindowArgsVtbl
}

func (a *newWindowRequestedEventArgs) uri() (string, error) {
	var raw *uint16
	hr, _, _ := syscall.SyscallN(
		a.vtbl.getURI,
		uintptr(unsafe.Pointer(a)),
		uintptr(unsafe.Pointer(&raw)),
	)
	if int32(hr) < 0 {
		return "", windows.Errno(hr)
	}
	if raw == nil {
		return "", nil
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(raw))
	return windows.UTF16PtrToString(raw), nil
}

func (a *newWindowRequestedEventArgs) setHandled(handled bool) {
	var v uintptr
	if handled {
		v = 1
	}
	syscall.SyscallN(a.vtbl.putHandled, uintptr(unsafe.Pointer(a)), v)
}

type navCompletedArgsVtbl struct {
	queryInterface    uintptr
	addRef            uintptr
	release           uintptr
	getIsSuccess      uintptr
	getWebErrorStatus uintptr
	getNavigationID   uintptr
}

type rawNavCompletedArgs struct {
	vtbl *navCompletedArgsVtbl
}

func readNavigationFailure(args *edge.ICoreWebView2NavigationCompletedEventArgs) (failed bool, status uint32) {
	if args == nil {
		return false, 0
	}
	raw := (*rawNavCompletedArgs)(unsafe.Pointer(args))
	var ok int32
	hr, _, _ := syscall.SyscallN(raw.vtbl.getIsSuccess, uintptr(unsafe.Pointer(raw)), uintptr(unsafe.Pointer(&ok)))
	if int32(hr) < 0 || ok != 0 {
		return false, 0
	}
	syscall.SyscallN(raw.vtbl.getWebErrorStatus, uintptr(unsafe.Pointer(raw)), uintptr(unsafe.Pointer(&status)))
	return true, status
}

func isConnectivityWebError(status uint32) bool {
	switch status {
	case 6, // SERVER_UNREACHABLE
		7,  // TIMEOUT
		10, // CONNECTION_RESET
		11, // DISCONNECTED
		12, // CANNOT_CONNECT
		13: // HOST_NAME_NOT_RESOLVED
		return true
	default:
		return false
	}
}

type newWindowHandlerVtbl struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
	invoke         uintptr
}

type newWindowRequestedHandler struct {
	vtbl      *newWindowHandlerVtbl
	targetURL string
	token     int64
}

var newWindowRequestedHandlerFn = newWindowHandlerVtbl{
	queryInterface: windows.NewCallback(nwQueryInterface),
	addRef:         windows.NewCallback(nwAddRef),
	release:        windows.NewCallback(nwRelease),
	invoke:         windows.NewCallback(nwInvoke),
}

func nwQueryInterface(this *newWindowRequestedHandler, refiid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return eNoInterface
	}
	*ppv = 0
	if refiid == nil {
		return eNoInterface
	}
	if *refiid == iidIUnknown || *refiid == iidNewWindowRequestedHandler {
		*ppv = uintptr(unsafe.Pointer(this))
		return sOK
	}
	return eNoInterface
}

func nwAddRef(_ *newWindowRequestedHandler) uintptr  { return 1 }
func nwRelease(_ *newWindowRequestedHandler) uintptr { return 1 }

func nwInvoke(this *newWindowRequestedHandler, sender *edge.ICoreWebView2, args *newWindowRequestedEventArgs) uintptr {
	if args == nil {
		return sOK
	}
	uri, err := args.uri()
	if err != nil {
		return sOK
	}
	if uri == "" {
		args.setHandled(true)
		return sOK
	}
	if SameOrigin(this.targetURL, uri) {
		args.setHandled(true)
		if sender != nil {
			_ = sender.Navigate(uri)
		}
		return sOK
	}
	if IsExternalWebURL(uri) {
		args.setHandled(true)
		openInDefaultBrowser(uri)
		return sOK
	}
	args.setHandled(true)
	return sOK
}

func openInDefaultBrowser(target string) {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return
	}
	urlPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return
	}
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(urlPtr)), 0, 0, swShowNormal)
}

func coreWebView2FromChromium(c *edge.Chromium) *edge.ICoreWebView2 {
	if c == nil {
		return nil
	}
	ctrl := c.GetController()
	if ctrl == nil {
		return nil
	}
	wv2, err := ctrl.GetCoreWebView2()
	if err != nil || wv2 == nil {
		return nil
	}
	return wv2
}

func attachNewWindowHandler(c *edge.Chromium, targetURL string) (*newWindowRequestedHandler, error) {
	wv2 := coreWebView2FromChromium(c)
	if wv2 == nil {
		return nil, windows.ERROR_NOT_READY
	}
	defer wv2.Release()

	h := &newWindowRequestedHandler{
		vtbl:      &newWindowRequestedHandlerFn,
		targetURL: targetURL,
	}
	raw := (*rawCoreWebView2)(unsafe.Pointer(wv2))
	hr, _, _ := syscall.SyscallN(
		raw.vtbl.addNewWindowRequested,
		uintptr(unsafe.Pointer(wv2)),
		uintptr(unsafe.Pointer(h)),
		uintptr(unsafe.Pointer(&h.token)),
	)
	if int32(hr) < 0 {
		return nil, windows.Errno(hr)
	}
	return h, nil
}

func reloadWebView(c *edge.Chromium) {
	if c == nil {
		return
	}
	wv2 := coreWebView2FromChromium(c)
	if wv2 == nil {
		c.Eval("location.reload()")
		return
	}
	defer wv2.Release()

	raw := (*rawCoreWebView2)(unsafe.Pointer(wv2))
	hr, _, _ := syscall.SyscallN(raw.vtbl.reload, uintptr(unsafe.Pointer(wv2)))
	if int32(hr) < 0 {
		c.Eval("location.reload()")
	}
}
