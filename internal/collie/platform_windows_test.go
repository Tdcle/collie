//go:build windows

package collie

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsLiveRuntime(t *testing.T) {
	// Process snapshot, alive() and PEB working-directory lookup on our own process.
	pid := os.Getpid()
	if !alive(pid) {
		t.Fatalf("alive(self=%d) = false", pid)
	}
	ps, err := listProcs()
	if err != nil {
		t.Fatalf("listProcs: %v", err)
	}
	if ps[pid] == nil {
		t.Fatalf("self pid %d missing from listProcs()", pid)
	}
	wantCwd, _ := os.Getwd()
	cwds := cwdOf([]int{pid})
	if !samePath(cwds[pid], wantCwd) {
		t.Fatalf("cwdOf(self) = %q, want %q", cwds[pid], wantCwd)
	}

	// Drive enumeration and birthTime.
	if drives := windowsDrives(); len(drives) == 0 {
		t.Fatalf("windowsDrives returned empty")
	}
	tmpFile := filepath.Join(t.TempDir(), "born.txt")
	if err := os.WriteFile(tmpFile, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	if birthTime(fi).IsZero() {
		t.Fatal("empty file creation time")
	}
}

func TestCleanupStaleBinaries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "collie.exe")
	now := time.Now()

	writeFile := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}

	writeFile("collie.exe", 48*time.Hour)
	oldBin := writeFile("collie.exe.old", time.Minute)
	oldPidBin := writeFile("collie.exe.old.1234", time.Minute)
	staleStage := writeFile(".collie-stage-4932b0e.exe", 25*time.Hour)
	freshStage := writeFile(".collie-stage-abcdef0.exe", 2*time.Hour)
	stalePending := writeFile("collie-deadbeef.pending.exe", 30*time.Hour)
	freshPending := writeFile("collie-cafebabe.pending.exe", 1*time.Hour)

	cleanupStaleBinaries(exe, now)

	for _, removed := range []string{oldBin, oldPidBin, staleStage, stalePending} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed", filepath.Base(removed))
		}
	}
	for _, kept := range []string{exe, freshStage, freshPending} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be kept: %v", filepath.Base(kept), err)
		}
	}
}
