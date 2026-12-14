package collie

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// canonicalWorkspacePath normalizes a POSIX or Windows directory path for
// lease comparison, resolving local symlinks when the path exists on disk.
func canonicalWorkspacePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if isWindowsPath(p) {
		norm := strings.ReplaceAll(p, "\\", "/")
		norm = path.Clean(norm)
		norm = strings.ToLower(norm)
		if len(norm) > 3 {
			norm = strings.TrimRight(norm, "/")
		}
		return norm
	}
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = resolved
	}
	cleaned = filepath.ToSlash(filepath.Clean(cleaned))
	if len(cleaned) > 1 {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	return cleaned
}

// workspacePathsOverlap reports whether two directory paths are identical or
// one is an ancestor/descendant of the other.
func workspacePathsOverlap(a, b string) bool {
	ca := canonicalWorkspacePath(a)
	cb := canonicalWorkspacePath(b)
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	if ca == "/" || cb == "/" {
		return true
	}
	if strings.HasSuffix(ca, ":/") && strings.HasPrefix(cb, ca) {
		return true
	}
	if strings.HasSuffix(cb, ":/") && strings.HasPrefix(ca, cb) {
		return true
	}
	return strings.HasPrefix(cb, ca+"/") || strings.HasPrefix(ca, cb+"/")
}

// isWorkerWriteLeaseActive reports whether a worker currently holds an active
// write lease on its working directory.
func isWorkerWriteLeaseActive(w *Worker) bool {
	if w == nil || w.Ended || w.Stopped || w.historicalPTY {
		return false
	}
	if strings.TrimSpace(w.Cwd) == "" {
		return false
	}
	if w.EngineOpen != nil && w.EngineOpen.Sandbox == "read-only" {
		return false
	}
	return true
}

// findWorkspaceLeaseConflict returns the first active write worker (in sorted
// name order) on the same machine whose canonical cwd equals or overlaps cwd.
func findWorkspaceLeaseConflict(workers map[string]*Worker, machine, cwd string) *Worker {
	if len(workers) == 0 || strings.TrimSpace(cwd) == "" {
		return nil
	}
	names := make([]string, 0, len(workers))
	for name := range workers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w := workers[name]
		if w == nil || w.Machine != machine || !isWorkerWriteLeaseActive(w) {
			continue
		}
		if workspacePathsOverlap(w.Cwd, cwd) {
			return w
		}
	}
	return nil
}

// createGitWorktree verifies repoDir is inside a Git repository and creates a
// detached worktree at worktreePath. On failure, any partial directory is
// rolled back and an explicit error is returned.
func createGitWorktree(ctx context.Context, repoDir, worktreePath string) (string, error) {
	if strings.TrimSpace(repoDir) == "" {
		return "", fmt.Errorf("--worktree requires a non-empty working directory")
	}
	topCmd := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "--show-toplevel")
	var topOut, topErr bytes.Buffer
	topCmd.Stdout = &topOut
	topCmd.Stderr = &topErr
	if err := topCmd.Run(); err != nil {
		msg := strings.TrimSpace(topErr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("--worktree requires a Git repository (%s): %s", repoDir, msg)
	}
	repoRoot := strings.TrimSpace(topOut.String())
	if repoRoot == "" {
		return "", fmt.Errorf("--worktree could not resolve Git repository root for %s", repoDir)
	}
	if err := os.MkdirAll(filepath.Dir(worktreePath), 0o755); err != nil {
		return "", fmt.Errorf("create worktree parent directory: %w", err)
	}
	addCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "worktree", "add", "--detach", worktreePath, "HEAD")
	var addOut, addErr bytes.Buffer
	addCmd.Stdout = &addOut
	addCmd.Stderr = &addErr
	if err := addCmd.Run(); err != nil {
		_ = removeDirAllRetry(worktreePath)
		msg := strings.TrimSpace(addErr.String())
		if msg == "" {
			msg = strings.TrimSpace(addOut.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git worktree add failed: %s", msg)
	}
	return repoRoot, nil
}

// removeGitWorktree safely removes a worktree created by createGitWorktree,
// including Windows-compatible read-only attribute clearing and retry cleanup
// for residual directories.
func removeGitWorktree(ctx context.Context, repoRoot, worktreePath string) error {
	if strings.TrimSpace(worktreePath) == "" {
		return nil
	}
	var firstErr error
	if strings.TrimSpace(repoRoot) != "" {
		rmCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "worktree", "remove", "--force", worktreePath)
		if out, err := rmCmd.CombinedOutput(); err != nil {
			firstErr = fmt.Errorf("git worktree remove: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		pruneCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "worktree", "prune")
		_ = pruneCmd.Run()
	}
	if err := removeDirAllRetry(worktreePath); err != nil {
		if firstErr != nil {
			return fmt.Errorf("%v; fallback cleanup: %w", firstErr, err)
		}
		return err
	}
	return nil
}

// removeDirAllRetry removes a directory tree with read-only chmod clearing and
// short retries so Windows residual git object/index files are cleaned cleanly.
func removeDirAllRetry(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	var lastErr error
	delays := []time.Duration{0, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}
	for _, d := range delays {
		if d > 0 {
			time.Sleep(d)
		}
		_ = filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				_ = os.Chmod(p, 0o700)
			} else {
				_ = os.Chmod(p, 0o600)
			}
			return nil
		})
		if err := os.RemoveAll(dir); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func (sp *Super) cleanupWorkerWorktree(repoRoot, worktreePath string) {
	if strings.TrimSpace(worktreePath) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = removeGitWorktree(ctx, repoRoot, worktreePath)
}

func (sp *Super) sweepEndedWorktrees() {
	type target struct{ repo, path string }
	var pending []target
	sp.mu.Lock()
	if sp.st != nil {
		for _, w := range sp.st.Workers {
			if w != nil && (w.Ended || w.Stopped) && w.WorktreePath != "" {
				pending = append(pending, target{repo: w.WorktreeRepo, path: w.WorktreePath})
				w.WorktreeRepo, w.WorktreePath = "", ""
				sp.markWorkerDirtyLocked(w.Name)
			}
		}
	}
	sp.mu.Unlock()
	for _, item := range pending {
		sp.cleanupWorkerWorktree(item.repo, item.path)
	}
}
