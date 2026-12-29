//go:build windows && amd64

package main

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestTrayNotificationProbe(t *testing.T) {
	app := desktopApp{notifyToken: "desk", tray: &trayIcon{added: true}}
	payload := []byte(`{"Token":"desk","Notify":null}`)
	data := struct {
		id   uintptr
		size uint32
		ptr  *byte
	}{0x434f4c4c, uint32(len(payload)), &payload[0]}
	if !app.receiveNotification(uintptr(unsafe.Pointer(&data))) {
		t.Fatal("tray did not acknowledge the Node probe")
	}
	app.notifyToken = "other"
	if app.receiveNotification(uintptr(unsafe.Pointer(&data))) {
		t.Fatal("stale desktop token acknowledged")
	}
	runtime.KeepAlive(data)
}

func TestWin32StructLayoutsAMD64(t *testing.T) {
	if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
		t.Errorf("notifyIconDataW size = %d, want 976", got)
	}
	if got := unsafe.Offsetof(notifyIconDataW{}.szTip); got != 40 {
		t.Errorf("notifyIconDataW.szTip offset = %d, want 40", got)
	}
	if got := unsafe.Sizeof(wndClassExW{}); got != 80 {
		t.Errorf("wndClassExW size = %d, want 80", got)
	}
	if got := unsafe.Sizeof(msg{}); got != 48 {
		t.Errorf("msg size = %d, want 48", got)
	}
	if got := unsafe.Sizeof(windowPlacement{}); got != 44 {
		t.Errorf("windowPlacement size = %d, want 44", got)
	}
	if got := unsafe.Sizeof(monitorInfo{}); got != 40 {
		t.Errorf("monitorInfo size = %d, want 40", got)
	}
	if got := unsafe.Offsetof(rawCoreWebView2Vtbl{}.reload); got != 31*8 {
		t.Errorf("ICoreWebView2::Reload offset = %d, want %d", got, 31*8)
	}
	if got := unsafe.Offsetof(rawCoreWebView2Vtbl{}.addNewWindowRequested); got != 44*8 {
		t.Errorf("ICoreWebView2::AddNewWindowRequested offset = %d, want %d", got, 44*8)
	}
	if got := unsafe.Offsetof(newWindowArgsVtbl{}.getURI); got != 3*8 {
		t.Errorf("NewWindowRequestedEventArgs::get_Uri offset = %d, want %d", got, 3*8)
	}
	if got := unsafe.Offsetof(newWindowArgsVtbl{}.putHandled); got != 6*8 {
		t.Errorf("NewWindowRequestedEventArgs::put_Handled offset = %d, want %d", got, 6*8)
	}
	if got := unsafe.Offsetof(navCompletedArgsVtbl{}.getIsSuccess); got != 3*8 {
		t.Errorf("NavigationCompletedEventArgs::get_IsSuccess offset = %d, want %d", got, 3*8)
	}
	if got := unsafe.Offsetof(navCompletedArgsVtbl{}.getWebErrorStatus); got != 4*8 {
		t.Errorf("NavigationCompletedEventArgs::get_WebErrorStatus offset = %d, want %d", got, 4*8)
	}
}
