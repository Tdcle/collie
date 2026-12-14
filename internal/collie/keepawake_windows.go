//go:build windows

package collie

import (
	"runtime"
	"sync"
	"syscall"
)

const (
	esContinuous     uintptr = 0x80000000
	esSystemRequired uintptr = 0x00000001
)

var (
	kernel32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32DLL.NewProc("SetThreadExecutionState")
)

type windowsKeepAwake struct {
	mu   sync.Mutex
	stop chan struct{}
}

func newPlatformKeepAwake() keepAwakeBackend {
	return &windowsKeepAwake{}
}

func (w *windowsKeepAwake) Acquire() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stop != nil {
		return nil
	}
	stop := make(chan struct{})
	ready := make(chan struct{})
	w.stop = stop
	// SetThreadExecutionState is thread-affine; hold it on a locked OS thread
	// until Release() signals it to clear ES_SYSTEM_REQUIRED and exit.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_, _, _ = procSetThreadExecutionState.Call(esContinuous | esSystemRequired)
		close(ready)
		<-stop
		_, _, _ = procSetThreadExecutionState.Call(esContinuous)
	}()
	<-ready
	return nil
}

func (w *windowsKeepAwake) Release() {
	w.mu.Lock()
	stop := w.stop
	w.stop = nil
	w.mu.Unlock()
	if stop != nil {
		close(stop)
	}
}
