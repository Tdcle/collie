//go:build !windows

package collie

import (
	"os"
	"syscall"
)

func flockRetry(fd int, how int) error {
	for {
		err := syscall.Flock(fd, how)
		if err != syscall.EINTR {
			return err
		}
	}
}

func lockHubFile(f *os.File) error {
	return flockRetry(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockHubFile(f *os.File) error {
	return flockRetry(int(f.Fd()), syscall.LOCK_UN)
}

func fileLockBusy(err error) bool {
	return err == syscall.EWOULDBLOCK
}
