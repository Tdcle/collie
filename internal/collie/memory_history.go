package collie

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const memoryHistoryDirName = ".memory-history.git"

// One Hub per process. Serialize init, stale-lock cleanup, staging and commit
// as a unit, independently of Super.mu and the delivery database.
var memoryHistoryMu sync.Mutex

func memoryGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
}

func (sp *Super) snapshotMemoryHistory(ctx context.Context, label string) bool {
	if sp.snapshotHistoryFn != nil {
		return sp.snapshotHistoryFn(ctx, label)
	}
	if sp.dir == "" {
		return false
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return false
	}
	mem, err := filepath.Abs(sp.memDir())
	if err != nil {
		return false
	}
	if fi, err := os.Lstat(mem); err != nil || !fi.IsDir() {
		return false
	}
	dir := filepath.Join(filepath.Dir(mem), memoryHistoryDirName)
	memoryHistoryMu.Lock()
	defer memoryHistoryMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	env := memoryGitEnv()
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = mem, env, 2*time.Second
		hideCmd(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %s: %w %s", args[len(args)-1], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	committed := false
	snapshot := func() error {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := checkMemoryPath(filepath.Dir(dir), memoryHistoryDirName); err != nil {
			return err
		}
		for _, name := range []string{"index.lock", "HEAD.lock", "config.lock"} {
			path := filepath.Join(dir, name)
			if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) >= 2*time.Minute {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
		if !isFile(filepath.Join(dir, "HEAD")) {
			if err := run("init", "--bare", "--quiet", "--template=", dir); err != nil {
				return err
			}
			if err := run("--git-dir="+dir, "config", "gc.autoDetach", "false"); err != nil {
				return err
			}
		}
		// Explicit work tree, no templates, hooks, global filters or background GC.
		base := []string{"--git-dir=" + dir, "--work-tree=" + mem, "-c", "core.hooksPath=" + os.DevNull,
			"-c", "core.autocrlf=false", "-c", "gc.autoDetach=false", "-c", "user.name=Collie", "-c", "user.email=collie@local"}
		if err := run(append(base, "add", "-A", "--", ".", ":(exclude)*.tmp", ":(exclude).sync-*", ":(exclude)**/.sync-*", ":(exclude)**/.projection-*")...); err != nil {
			return err
		}
		err := run(append(base, "diff", "--cached", "--quiet")...)
		if err == nil {
			return nil
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return err
		}
		if err := run(append(base, "commit", "--no-verify", "--no-gpg-sign", "-q", "-m", label)...); err != nil {
			return err
		}
		committed = true
		return nil
	}
	if err := snapshot(); err != nil {
		log.Printf("memory history (%s): %v", label, err)
		return false
	}
	return committed
}
