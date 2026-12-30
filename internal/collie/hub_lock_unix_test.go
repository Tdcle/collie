//go:build !windows

package collie

import (
	"syscall"
	"testing"
)

func TestHubAndNodeDirLockImmediateReleaseWithDupFD(t *testing.T) {
	t.Parallel()

	t.Run("hub", func(t *testing.T) {
		dir := t.TempDir()
		first, err := acquireHubDirLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		dupFD, err := syscall.Dup(int(first.f.Fd()))
		if err != nil {
			first.Close()
			t.Fatal(err)
		}
		defer syscall.Close(dupFD)

		if err := first.Close(); err != nil {
			t.Fatalf("first close failed: %v", err)
		}
		if err := first.Close(); err != nil {
			t.Fatalf("idempotent second close failed: %v", err)
		}
		second, err := acquireHubDirLock(dir)
		if err != nil {
			t.Fatalf("re-acquire hub lock while dup FD open failed: %v", err)
		}
		if err := second.Close(); err != nil {
			t.Fatalf("second close failed: %v", err)
		}
	})

	t.Run("node", func(t *testing.T) {
		dir := t.TempDir()
		first, err := acquireNodeDirLock(dir, "dup-node")
		if err != nil {
			t.Fatal(err)
		}
		dupFD, err := syscall.Dup(int(first.f.Fd()))
		if err != nil {
			first.Close()
			t.Fatal(err)
		}
		defer syscall.Close(dupFD)

		if err := first.Close(); err != nil {
			t.Fatalf("first close failed: %v", err)
		}
		if err := first.Close(); err != nil {
			t.Fatalf("idempotent second close failed: %v", err)
		}
		second, err := acquireNodeDirLock(dir, "dup-node-2")
		if err != nil {
			t.Fatalf("re-acquire node lock while dup FD open failed: %v", err)
		}
		if err := second.Close(); err != nil {
			t.Fatalf("second close failed: %v", err)
		}
	})
}
