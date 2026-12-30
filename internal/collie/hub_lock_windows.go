package collie

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockHubFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func unlockHubFile(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}

func fileLockBusy(err error) bool {
	return err == windows.ERROR_LOCK_VIOLATION
}
