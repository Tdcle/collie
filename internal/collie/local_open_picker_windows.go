package collie

import (
	"context"
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	clsctxInprocServer = 1
	fosPickFolders     = 0x20
	fosForceFilesystem = 0x40
	fosPathMustExist   = 0x800
	sigdnFileSysPath   = 0x80058000
	hrCancelled        = 0x800704c7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
)

var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
	iidShellItem        = windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}

	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	procSHCreateItem     = modShell32.NewProc("SHCreateItemFromParsingName")
	pickerUser32         = windows.NewLazySystemDLL("user32.dll")
	procSetTimer         = pickerUser32.NewProc("SetTimer")
	procKillTimer        = pickerUser32.NewProc("KillTimer")
	procGetActiveWindow  = pickerUser32.NewProc("GetActiveWindow")
	procSetForeground    = pickerUser32.NewProc("SetForegroundWindow")
)

// ShObjIdl_core.h, including inherited IUnknown and IModalWindow slots.
type fileOpenDialog struct{ vtbl *fileOpenDialogVtbl }
type fileOpenDialogVtbl struct {
	QueryInterface, AddRef, Release, Show                                 uintptr
	SetFileTypes, SetFileTypeIndex, GetFileTypeIndex, Advise, Unadvise    uintptr
	SetOptions, GetOptions, SetDefaultFolder, SetFolder, GetFolder        uintptr
	GetCurrentSelection, SetFileName, GetFileName, SetTitle               uintptr
	SetOkButtonLabel, SetFileNameLabel, GetResult, AddPlace               uintptr
	SetDefaultExtension, Close, SetClientGuid, ClearClientData, SetFilter uintptr
	GetResults, GetSelectedItems                                          uintptr
}

type shellItem struct{ vtbl *shellItemVtbl }
type shellItemVtbl struct {
	QueryInterface, AddRef, Release                                  uintptr
	BindToHandler, GetParent, GetDisplayName, GetAttributes, Compare uintptr
}

func pickerError(op string, hr uintptr) error {
	return fmt.Errorf("%s failed: HRESULT 0x%08x", op, uint32(hr))
}

func (item *shellItem) release() {
	syscall.SyscallN(item.vtbl.Release, uintptr(unsafe.Pointer(item)))
}

func (item *shellItem) path() (string, error) {
	var name *uint16
	hr, _, _ := syscall.SyscallN(item.vtbl.GetDisplayName, uintptr(unsafe.Pointer(item)),
		sigdnFileSysPath, uintptr(unsafe.Pointer(&name)))
	if int32(hr) < 0 || name == nil {
		return "", pickerError("IShellItem.GetDisplayName", hr)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return windows.UTF16PtrToString(name), nil
}

func (d *fileOpenDialog) setFolder(dir string) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return
	}
	var item *shellItem
	hr, _, _ := procSHCreateItem.Call(uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 || item == nil {
		return
	}
	defer item.release()
	// The initial folder is only a hint. It may have disappeared since Stat.
	syscall.SyscallN(d.vtbl.SetFolder, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(item)))
}

// SetTimer dispatches through Show's modal message loop on the owning STA.
// Share one callback for the process (NewCallback trampolines are permanent).
type pickerTimer struct {
	ctx     context.Context
	dialog  *fileOpenDialog
	thread  uint32
	id      uintptr
	focused bool
}

var (
	activePicker atomic.Pointer[pickerTimer]
	pickerTick   = windows.NewCallback(onPickerTick)
)

func onPickerTick(_, _, id, _ uintptr) uintptr {
	p := activePicker.Load()
	if p == nil || p.id != id || p.thread != windows.GetCurrentThreadId() {
		return 0
	}
	if p.ctx.Err() != nil {
		syscall.SyscallN(p.dialog.vtbl.Close, uintptr(unsafe.Pointer(p.dialog)), hrCancelled)
	} else if !p.focused {
		// GetActiveWindow is thread-local. Never disable or take ownership of
		// an unrelated foreground window, and only request focus once.
		if hwnd, _, _ := procGetActiveWindow.Call(); hwnd != 0 {
			p.focused = true
			procSetForeground.Call(hwnd)
		}
	}
	return 0
}

func (d *fileOpenDialog) show(ctx context.Context) (uintptr, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	id, _, err := procSetTimer.Call(0, 0, 100, pickerTick)
	if id == 0 {
		return 0, fmt.Errorf("SetTimer: %w", err)
	}
	defer procKillTimer.Call(0, id)
	activePicker.Store(&pickerTimer{ctx: ctx, dialog: d, thread: windows.GetCurrentThreadId(), id: id})
	defer activePicker.Store(nil)
	hr, _, _ := syscall.SyscallN(d.vtbl.Show, uintptr(unsafe.Pointer(d)), 0)
	return hr, ctx.Err()
}

func pickLocalDir(ctx context.Context, initialDir string) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread)
	if int32(hr) < 0 {
		return "", pickerError("CoInitializeEx", hr)
	}
	defer procCoUninitialize.Call()

	var d *fileOpenDialog
	hr, _, _ = procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0,
		clsctxInprocServer, uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&d)))
	if int32(hr) < 0 || d == nil {
		return "", pickerError("CoCreateInstance", hr)
	}
	defer syscall.SyscallN(d.vtbl.Release, uintptr(unsafe.Pointer(d)))
	var opts uint32
	hr, _, _ = syscall.SyscallN(d.vtbl.GetOptions, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&opts)))
	if int32(hr) < 0 {
		return "", pickerError("IFileDialog.GetOptions", hr)
	}
	opts |= fosPickFolders | fosForceFilesystem | fosPathMustExist
	hr, _, _ = syscall.SyscallN(d.vtbl.SetOptions, uintptr(unsafe.Pointer(d)), uintptr(opts))
	if int32(hr) < 0 {
		return "", pickerError("IFileDialog.SetOptions", hr)
	}
	if initialDir != "" {
		d.setFolder(initialDir)
	}
	hr, err := d.show(ctx)
	if err != nil || uint32(hr) == hrCancelled {
		return "", err
	}
	if int32(hr) < 0 {
		return "", pickerError("IFileDialog.Show", hr)
	}
	var item *shellItem
	hr, _, _ = syscall.SyscallN(d.vtbl.GetResult, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 || item == nil {
		return "", pickerError("IFileDialog.GetResult", hr)
	}
	defer item.release()
	return item.path()
}
