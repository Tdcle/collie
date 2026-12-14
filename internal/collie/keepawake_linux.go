//go:build linux

package collie

import (
	"io"
	"os/exec"
	"sync"
	"syscall"
)

type linuxKeepAwake struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func newPlatformKeepAwake() keepAwakeBackend {
	return &linuxKeepAwake{}
}

func (l *linuxKeepAwake) Acquire() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cmd != nil {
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
