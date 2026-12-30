package collie

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errNodeDirLocked = errors.New("another collie node is already running")

// Keep the same file across restarts. LockFileEx makes byte zero unreadable
// to contenders, so reserve it and put the diagnostic header at offset one.
func acquireNodeDirLock(dir, name string) (*dirLock, error) {
	f, err := os.OpenFile(filepath.Join(dir, "node.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var header [512]byte
	if err := lockHubFile(f); err != nil {
		defer f.Close()
		if !fileLockBusy(err) {
			return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
		}
		n, _ := f.ReadAt(header[:], 1)
		return nil, fmt.Errorf("%w: %s %s", errNodeDirLocked, f.Name(), strings.TrimSpace(string(header[:n])))
	}
	// Replace the whole header only after locking, even for a shorter name.
	for i := range header {
		header[i] = ' '
	}
	copy(header[1:], fmt.Sprintf("pid=%d started=%s name=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339), name))
	header[len(header)-1] = '\n'
	if _, err := f.WriteAt(header[:], 0); err != nil {
		_ = unlockHubFile(f)
		f.Close()
		return nil, err
	}
	return &dirLock{f: f}, nil
}
