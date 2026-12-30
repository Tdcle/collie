package collie

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeDirectoryExclusiveLock(t *testing.T) {
	const key = "GO_TEST_NODE_LOCK_DIR"
	if dir := os.Getenv(key); dir != "" {
		if f, err := acquireNodeDirLock(dir, "second"); err == nil {
			f.Close()
			t.Fatal("second process acquired node.lock")
		} else if !errors.Is(err, errNodeDirLocked) || !strings.Contains(err.Error(), fmt.Sprintf("pid=%d ", os.Getppid())) ||
			!strings.Contains(err.Error(), "started=") || !strings.Contains(err.Error(), "first-node") {
			t.Fatalf("missing lock holder: %v", err)
		}
		return
	}
	dir := t.TempDir()
	first, err := acquireNodeDirLock(dir, "first-node")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	other, err := acquireNodeDirLock(t.TempDir(), "other")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	hub, err := acquireHubDirLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNodeDirectoryExclusiveLock$")
	cmd.Env = append(os.Environ(), key+"="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(first.Name()); err != nil || !strings.Contains(string(b), "first-node") {
		t.Fatalf("holder metadata lost: %q, %v", b, err)
	}
	next, err := acquireNodeDirLock(dir, "next")
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}

func TestNodeLockLifecycle(t *testing.T) {
	// Keep engine initialization, the process ledger and node UI in a test child.
	const key = "GO_TEST_NODE_LIFECYCLE"
	if os.Getenv(key) == "" {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNodeLockLifecycle$")
		cmd.Env = append(os.Environ(), key+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("COLLIE_HOME", dir)
	t.Setenv("COLLIE_SUPERVISED", "1")
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/pair" {
			fmt.Fprint(w, `{"id":"test","token":"test"}`)
			return
		}
		if f, err := acquireNodeDirLock(dir, "during-connect"); !errors.Is(err, errNodeDirLocked) {
			if f != nil {
				f.Close()
			}
			t.Errorf("node not locked during connect: %v", err)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer hub.Close()
	first, err := acquireNodeDirLock(dir, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if code := runNodeContext(t.Context(), []string{"--hub", hub.URL, "--code", "test", "--pair-only"}); code != 0 {
		t.Fatalf("pair-only exit %d", code)
	}
	args := []string{"--ui", "off"}
	if code := runNodeContext(t.Context(), args); code != nodeExitLocked || !daemonPermanentExit("node", code) {
		t.Fatalf("lock conflict exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "herd.db")); !os.IsNotExist(err) {
		t.Fatal("pair-only or contender initialized receipts")
	}
	first.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := runNodeContext(ctx, args); code != 0 || daemonPermanentExit("node", code) {
		t.Fatalf("normal exit %d", code)
	}
	if code := runNodeContext(t.Context(), args); code != 78 || !daemonPermanentExit("node", code) {
		t.Fatalf("revoked exit %d", code)
	}
	if daemonPermanentExit("node", 1) || daemonPermanentExit("hub", nodeExitLocked) {
		t.Fatal("ordinary failure suppressed")
	}
	again, err := acquireNodeDirLock(dir, "after")
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}
