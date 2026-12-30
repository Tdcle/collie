//go:build windows

package collie

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	swShowNormal           = 1
	coinitApartmentThread  = 0x2
	comSOK                 = 0x00000000
	comSFalse              = 0x00000001
	rpcEChangedMode        = 0x80010106
	revealCOMTimeout       = 5 * time.Second
)

var (
	modShell32                = windows.NewLazySystemDLL("shell32.dll")
	modOle32                  = windows.NewLazySystemDLL("ole32.dll")
	procShellExecuteW         = modShell32.NewProc("ShellExecuteW")
	procILCreateFromPathW     = modShell32.NewProc("ILCreateFromPathW")
	procSHOpenFolderAndSelect = modShell32.NewProc("SHOpenFolderAndSelectItems")
	procILFree                = modShell32.NewProc("ILFree")
	procCoInitializeEx        = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize        = modOle32.NewProc("CoUninitialize")
)

func openLocalPath(path string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		swShowNormal,
	)
	if r <= 32 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return fmt.Errorf("打开失败（ShellExecuteW=%d）：%w", r, callErr)
		}
		return fmt.Errorf("打开失败（ShellExecuteW=%d）", r)
	}
	return nil
}

func windowsRevealCmd(absPath string) (*exec.Cmd, error) {
	spec, err := buildLocalRevealSpec("windows", absPath)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(spec.Name)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: spec.CmdLine}
	return cmd, nil
}

func revealLocalPath(path string) error {
	ch := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		ch <- revealViaShell(path)
	}()
	select {
	case err := <-ch:
		if err == nil {
			return nil
		}
		cmd, cmdErr := windowsRevealCmd(path)
		if cmdErr != nil {
			return cmdErr
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	case <-time.After(revealCOMTimeout):
		return errors.New("打开资源管理器超时")
	}
}

func revealViaShell(path string) error {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread)
	hres := uint32(hr)
	switch hres {
	case comSOK, comSFalse:
		defer procCoUninitialize.Call()
	case rpcEChangedMode:
		// Thread already initialized with a different apartment model; still attempt shell reveal.
	default:
		return fmt.Errorf("CoInitializeEx failed: 0x%x", hres)
	}
	target, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	pidl, _, _ := procILCreateFromPathW.Call(uintptr(unsafe.Pointer(target)))
	if pidl == 0 {
		return errors.New("ILCreateFromPathW returned nil")
	}
	defer procILFree.Call(pidl)
	shRes, _, _ := procSHOpenFolderAndSelect.Call(pidl, 0, 0, 0)
	if uint32(shRes) != comSOK {
		return fmt.Errorf("SHOpenFolderAndSelectItems failed: 0x%x", uint32(shRes))
	}
	return nil
}
