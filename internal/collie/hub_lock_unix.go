//go:build !windows

package collie

import (
	"os"
	"syscall"
)

func lockHubFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func fileLockBusy(err error) bool {
	return err == syscall.EWOULDBLOCK
}
