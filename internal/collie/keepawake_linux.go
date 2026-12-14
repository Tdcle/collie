//go:build linux

package collie

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

type linuxKeepAwake struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	getenv func(string) string
	stat   func(string) (os.FileInfo, error)
}

func newPlatformKeepAwake() keepAwakeBackend {
	return &linuxKeepAwake{
		getenv: os.Getenv,
		stat:   os.Stat,
	}
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// shouldSkipLinuxKeepAwake returns true in headless/cloud Linux environments or
// when COLLIE_NO_KEEPAWAKE is explicitly set, so cloud Hubs do not needlessly
// spawn systemd-inhibit + cat processes.
func shouldSkipLinuxKeepAwake(getenv func(string) string, stat func(string) (os.FileInfo, error)) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if stat == nil {
		stat = os.Stat
	}
	if isTruthyEnv(getenv("COLLIE_NO_KEEPAWAKE")) {
		return true
	}
	hasDisplay := strings.TrimSpace(getenv("DISPLAY")) != "" ||
		strings.TrimSpace(getenv("WAYLAND_DISPLAY")) != ""
	if !hasDisplay {
		sessionType := strings.ToLower(strings.TrimSpace(getenv("XDG_SESSION_TYPE")))
		hasDisplay = sessionType == "x11" || sessionType == "wayland"
	}
	if !hasDisplay {
		return true
	}
	// Require systemd-logind D-Bus socket (org.freedesktop.login1) to be present.
	if _, err := stat("/run/dbus/system_bus_socket"); err != nil {
		return true
	}
	return false
}

func (l *linuxKeepAwake) Acquire() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cmd != nil {
		return nil
	}
	if shouldSkipLinuxKeepAwake(l.getenv, l.stat) {
		return nil
	}
	bin, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		// Graceful degradation on hosts/containers without systemd-inhibit.
		return nil
	}
	cmd := exec.Command(bin, "--what=idle:sleep", "--who=collie", "--why=Active Collie worker", "--mode=block", "cat")
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		// Graceful degradation when logind/D-Bus is unavailable.
		return nil
	}
	l.cmd = cmd
	l.stdin = stdin
	go func(c *exec.Cmd) {
		_ = c.Wait()
	}(cmd)
	return nil
}

func (l *linuxKeepAwake) Release() {
	l.mu.Lock()
	cmd, stdin := l.cmd, l.stdin
	l.cmd, l.stdin = nil, nil
	l.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
