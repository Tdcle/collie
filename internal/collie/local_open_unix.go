//go:build !windows

package collie

import (
	"os/exec"
	"runtime"
)

// A nil picker disables the capability and returns 501 after authorization.
var pickLocalDir localDirPicker

func openLocalPath(path string) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", path)
	} else {
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func revealLocalPath(path string) error {
	spec, err := buildLocalRevealSpec(runtime.GOOS, path)
	if err != nil {
		return err
	}
	cmd := exec.Command(spec.Name, spec.Args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
