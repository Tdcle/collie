//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ninBalloonUserClick = 0x0405

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010
	niifInfo   = 0x00000001

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	trayMenuOpen   = 1001
	trayMenuReload = 1002
	trayMenuQuit   = 1003
)

// notifyIconDataW matches Win32 NOTIFYICONDATAW layout on amd64 (976 bytes).
type notifyIconDataW struct {
	cbSize           uint32
	_                uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	_                uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

type trayIcon struct {
	hwnd        uintptr
	hIcon       uintptr
	callbackMsg uint32
	tip         string
	added       bool
	hash        string
}

func newTrayIcon(hwnd, hIcon uintptr, callbackMsg uint32, tip string) *trayIcon {
	return &trayIcon{
		hwnd:        hwnd,
		hIcon:       hIcon,
		callbackMsg: callbackMsg,
		tip:         tip,
	}
}

func (t *trayIcon) makeData() notifyIconDataW {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = t.hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = t.callbackMsg
	nid.hIcon = t.hIcon
	if tipU16, err := windows.UTF16FromString(t.tip); err == nil {
		copy(nid.szTip[:len(nid.szTip)-1], tipU16)
	}
	return nid
}

func (t *trayIcon) add() bool {
	if t.hwnd == 0 {
		return false
	}
	nid := t.makeData()
	r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	t.added = r != 0
	return t.added
}

func (t *trayIcon) reAdd() bool {
	t.added = false
	return t.add()
}

func (t *trayIcon) updateIcon(hIcon uintptr) {
	t.hIcon = hIcon
	if !t.added {
		return
	}
	nid := t.makeData()
	nid.uFlags = nifIcon
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *trayIcon) notify(n *notification) bool {
	nid := t.makeData()
	nid.uFlags = nifInfo
	nid.dwInfoFlags = niifInfo
	copyNotificationText(nid.szInfoTitle[:], n.Title)
	copyNotificationText(nid.szInfo[:], n.Body)
	r, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	if r != 0 {
		t.hash = n.Hash
	}
	return r != 0
}

func (app *desktopApp) receiveNotification(lParam uintptr) bool {
	if lParam == 0 || app.tray == nil || !app.tray.added {
		return false
	}
	var data struct {
		id   uintptr
		size uint32
		ptr  uintptr
	}
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&data)), lParam, unsafe.Sizeof(data))
	// The Node accepts 16 KiB of JSON, which may expand when re-escaped.
	if data.id != 0x434f4c4c || data.size == 0 || data.size > 128<<10 || data.ptr == 0 {
		return false
	}
	payload := make([]byte, data.size)
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&payload[0])), data.ptr, uintptr(data.size))
	n, ok := decodeNotification(payload, app.notifyToken)
	return ok && (n == nil || app.tray.notify(n))
}

func (t *trayIcon) remove() {
	if !t.added {
		return
	}
	nid := t.makeData()
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	t.added = false
}

func (t *trayIcon) showContextMenu() uintptr {
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return 0
	}
	defer procDestroyMenu.Call(hMenu)

	appendMenuString(hMenu, mfString, trayMenuOpen, "打开 Collie")
	appendMenuString(hMenu, mfString, trayMenuReload, "重新加载")
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	appendMenuString(hMenu, mfString, trayMenuQuit, "退出")

	procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmRightButton|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		t.hwnd,
		0,
	)
	procPostMessageW.Call(t.hwnd, wmNull, 0, 0)
	return cmd
}

func appendMenuString(hMenu uintptr, flags uint32, id uintptr, label string) {
	u16, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	procAppendMenuW.Call(hMenu, uintptr(flags), id, uintptr(unsafe.Pointer(u16)))
}
