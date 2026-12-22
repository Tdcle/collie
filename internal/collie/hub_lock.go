package collie

import (
	"fmt"
	"os"
	"path/filepath"
)

// Keep the same inode across restarts. Closing the handle (including on
// process exit or Unix exec) releases the lock without a stale PID check.
func acquireHubDirLock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockHubFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot acquire %s (another Hub may be running): %w", f.Name(), err)
	}
	return f, nil
}
