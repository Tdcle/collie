package collie

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type dirLock struct {
	mu     sync.Mutex
	f      *os.File
	closed bool
}

func (l *dirLock) Name() string {
	if l == nil || l.f == nil {
		return ""
	}
	return l.f.Name()
}

// Close explicitly releases the kernel file lock before closing the handle.
// On Linux, flock(2) is tied to the open file description: if a concurrent
// fork->execve temporarily holds a duplicated FD, plain Close() delays
// lock release until execve completes. Calling LOCK_UN first releases it
// immediately.
func (l *dirLock) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.f == nil {
		return nil
	}
	l.closed = true
	unlockErr := unlockHubFile(l.f)
	closeErr := l.f.Close()
	if closeErr != nil {
		return closeErr
	}
	return unlockErr
}

// Keep the same inode across restarts. Closing the handle (including on
// process exit or Unix exec) releases the lock without a stale PID check.
func acquireHubDirLock(dir string) (*dirLock, error) {
	f, err := os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockHubFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot acquire %s (another Hub may be running): %w", f.Name(), err)
	}
	return &dirLock{f: f}, nil
}
