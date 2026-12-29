//go:build windows

package collie

import (
	"encoding/json"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	notifyUser32      = windows.NewLazySystemDLL("user32.dll")
	notifyFindWindow  = notifyUser32.NewProc("FindWindowW")
	notifySendMessage = notifyUser32.NewProc("SendMessageTimeoutW")
)

// WM_COPYDATA copies the payload across processes and dispatches on the tray
// thread. Bound the wait in case the desktop shell is busy or shutting down.
func desktopNotify(token string, n *localNotification) bool {
	class, _ := windows.UTF16PtrFromString("CollieDesktopWindow")
	hwnd, _, _ := notifyFindWindow.Call(uintptr(unsafe.Pointer(class)), 0)
	if hwnd == 0 {
		return false
	}
	payload, err := json.Marshal(struct {
		Token  string
		Notify *localNotification
	}{token, n})
	if err != nil {
		return false
	}
	data := struct {
		id   uintptr
		size uint32
		ptr  *byte
	}{0x434f4c4c, uint32(len(payload)), &payload[0]}
	const wmCopyData, smtoAbortIfHung = 0x004a, 0x0002
	var result uintptr
	ok, _, _ := notifySendMessage.Call(hwnd, wmCopyData, 0, uintptr(unsafe.Pointer(&data)),
		smtoAbortIfHung, 2000, uintptr(unsafe.Pointer(&result)))
	runtime.KeepAlive(payload)
	return ok != 0 && result == 1
}
