//go:build unix

package collie

import (
	"os/exec"
	"syscall"
)

func startEngineTree(cmd *exec.Cmd) (func(), func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	pid := cmd.Process.Pid
	term := func() { _ = syscall.Kill(-pid, syscall.SIGTERM) }
	kill := func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }
	return term, kill, nil
}
