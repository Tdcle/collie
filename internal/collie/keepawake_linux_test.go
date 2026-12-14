//go:build linux

package collie

import (
	"os"
	"testing"
)

func TestLinuxKeepAwakeSkipsHeadlessAndOptOut(t *testing.T) {
	socketPresent := func(string) (os.FileInfo, error) { return nil, nil }
	socketMissing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	envOf := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	if !shouldSkipLinuxKeepAwake(envOf(map[string]string{}), socketPresent) {
		t.Fatal("expected headless Linux (no display env) to skip keep-awake")
	}
	if !shouldSkipLinuxKeepAwake(envOf(map[string]string{"XDG_SESSION_TYPE": "tty"}), socketPresent) {
		t.Fatal("expected tty session to skip keep-awake")
	}
	if !shouldSkipLinuxKeepAwake(envOf(map[string]string{"DISPLAY": ":0", "COLLIE_NO_KEEPAWAKE": "1"}), socketPresent) {
		t.Fatal("expected COLLIE_NO_KEEPAWAKE=1 to force skip keep-awake")
	}
	if !shouldSkipLinuxKeepAwake(envOf(map[string]string{"WAYLAND_DISPLAY": "wayland-0"}), socketMissing) {
		t.Fatal("expected missing D-Bus/logind socket to skip keep-awake")
	}
	if shouldSkipLinuxKeepAwake(envOf(map[string]string{"DISPLAY": ":0"}), socketPresent) {
		t.Fatal("expected graphical X11 session with logind socket NOT to skip keep-awake")
	}
	if shouldSkipLinuxKeepAwake(envOf(map[string]string{"XDG_SESSION_TYPE": "wayland"}), socketPresent) {
		t.Fatal("expected wayland session with logind socket NOT to skip keep-awake")
	}

	// Acquire in headless mode must be a silent no-op (never spawns systemd-inhibit).
	l := &linuxKeepAwake{
		getenv: envOf(map[string]string{}),
		stat:   socketPresent,
	}
	if err := l.Acquire(); err != nil {
		t.Fatalf("headless Acquire returned error: %v", err)
	}
	if l.cmd != nil {
		l.Release()
		t.Fatal("expected headless Acquire not to spawn systemd-inhibit")
	}
}
