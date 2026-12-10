package collie

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestResolveDaemonArgsPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Empty with no saved file -> nil/empty.
	if got := resolveDaemonArgs(dir, "node", nil); len(got) != 0 {
		t.Fatalf("initial empty resolveDaemonArgs = %v, want empty", got)
	}

	// Non-empty persists to node-args.json.
	want := []string{"--name", "wlc", "--ui", "127.0.0.1:17788"}
	if got := resolveDaemonArgs(dir, "node", want); !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveDaemonArgs(want) = %v, want %v", got, want)
	}
	if _, err := os.Stat(daemonArgsPath(dir, "node")); err != nil {
		t.Fatalf("args file not persisted: %v", err)
	}

	// Subsequent empty start (e.g. switch-wlc.ps1) reuses saved args.
	if got := resolveDaemonArgs(dir, "node", nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveDaemonArgs(nil) = %v, want saved %v", got, want)
	}
	if got := resolveDaemonArgs(dir, "node", []string{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveDaemonArgs([]) = %v, want saved %v", got, want)
	}

	// Explicit new args overwrite saved args.
	updated := []string{"--name", "wlc-2"}
	if got := resolveDaemonArgs(dir, "node", updated); !reflect.DeepEqual(got, updated) {
		t.Fatalf("resolveDaemonArgs(updated) = %v, want %v", got, updated)
	}
	if got := resolveDaemonArgs(dir, "node", nil); !reflect.DeepEqual(got, updated) {
		t.Fatalf("resolveDaemonArgs(nil after update) = %v, want %v", got, updated)
	}
}

func TestDaemonStopFilesReReadsChildPIDAndReportsSurvivors(t *testing.T) {
	t.Parallel()

	t.Run("rereads restarted child PID and kills it", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "node.pid")
		childFile := filepath.Join(dir, "node.child.pid")
		stopFile := filepath.Join(dir, "node.stop")

		_ = os.WriteFile(pidFile, []byte("100\n"), 0o600)
		_ = os.WriteFile(childFile, []byte("200\n"), 0o600)

		aliveSet := map[int]bool{100: true, 201: true} // child 200 already exited and supervisor restarted 201
		killed := map[int]bool{}
		polls := 0
		isAlive := func(pid int) bool {
			polls++
			if polls == 3 {
				// Simulate supervisor writing restarted child PID mid-wait.
				_ = os.WriteFile(childFile, []byte(strconv.Itoa(201)+"\n"), 0o600)
			}
			return aliveSet[pid]
		}
		killProc := func(pid int) bool {
			killed[pid] = true
			aliveSet[pid] = false
			return true
		}

		if err := daemonStopFiles("node", pidFile, childFile, stopFile, isAlive, killProc, time.Millisecond); err != nil {
			t.Fatalf("daemonStopFiles returned unexpected error: %v", err)
		}
		if !killed[100] || !killed[201] {
			t.Fatalf("expected both supervisor 100 and restarted child 201 to be killed; killed=%v", killed)
		}
		for _, f := range []string{pidFile, childFile, stopFile} {
			if _, err := os.Stat(f); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be removed after clean stop", filepath.Base(f))
			}
		}
	})

	t.Run("returns error when process remains alive", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "node.pid")
		childFile := filepath.Join(dir, "node.child.pid")
		stopFile := filepath.Join(dir, "node.stop")

		_ = os.WriteFile(pidFile, []byte("300\n"), 0o600)
		_ = os.WriteFile(childFile, []byte("301\n"), 0o600)

		isAlive := func(pid int) bool { return pid == 301 }
		killProc := func(pid int) bool { return false } // stubborn survivor

		err := daemonStopFiles("node", pidFile, childFile, stopFile, isAlive, killProc, time.Millisecond)
		if err == nil {
			t.Fatal("expected non-nil error when child process stays alive")
		}
		if _, statErr := os.Stat(childFile); statErr != nil {
			t.Fatalf("childFile should remain when process is still alive: %v", statErr)
		}
	})
}
