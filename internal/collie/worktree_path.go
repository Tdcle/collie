package collie

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func canonicalTempDir() string {
	tmp := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil && real != "" {
		return real
	}
	return tmp
}

func shortWorktreeRoots() []string {
	var roots []string
	if drive := os.Getenv("SystemDrive"); isDriveRoot(drive) && len(drive) == 2 {
		roots = append(roots, drive+"\\cw")
	}
	return append(roots, filepath.Join(canonicalTempDir(), "cw"))
}

func shortWorktreeLeaf(branch string) string {
	var hash string
	if i := strings.LastIndexByte(branch, '-'); i >= 0 {
		hash = branch[i+1:]
	}
	if len(hash) != 8 || !isValidGitSHA(hash) {
		hash = hashToken(branch)[:8]
	}
	return "w-" + hash
}

func plainWorktreeDir(dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && samePath(real, dir)
}

// Reserve the leaf atomically. An add failure must never roll back a pre-existing
// checkout, even if two requests share the same eight-character suffix.
func reserveWorktreePath(explicit, branch string) (string, error) {
	if dir := strings.TrimSpace(explicit); dir != "" {
		if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
			return "", err
		}
		return dir, os.Mkdir(dir, 0700)
	}
	roots := []string{filepath.Join(os.TempDir(), "collie-worktrees")}
	leaf := sanitizeWorktreeSegment(strings.TrimPrefix(branch, "collie/"))
	if runtime.GOOS == "windows" {
		roots, leaf = shortWorktreeRoots(), shortWorktreeLeaf(branch)
	}
	var err error
	for _, root := range roots {
		if err = os.MkdirAll(root, 0700); err != nil {
			continue
		}
		if runtime.GOOS == "windows" && !plainWorktreeDir(root) {
			err = fmt.Errorf("refusing redirected worktree root %q", root)
			continue
		}
		dir := filepath.Join(root, leaf)
		if err = os.Mkdir(dir, 0700); err == nil || os.IsExist(err) {
			return dir, err
		}
	}
	return "", err
}

func managedWindowsWorktree(req worktreeRemoveReq) bool {
	dir := req.WorktreePath
	leaf, ok := strings.CutPrefix(req.Branch, "collie/")
	if !ok || sanitizeWorktreeSegment(leaf) != leaf || !filepath.IsAbs(dir) || filepath.Clean(dir) != filepath.FromSlash(dir) {
		return false
	}
	// Include old checkouts created before the short path layout.
	if samePath(dir, filepath.Join(os.TempDir(), "collie-worktrees", leaf)) ||
		samePath(dir, filepath.Join(canonicalTempDir(), "collie-worktrees", leaf)) {
		return true
	}
	for _, root := range shortWorktreeRoots() {
		if samePath(dir, filepath.Join(root, shortWorktreeLeaf(req.Branch))) {
			return true
		}
	}
	return false
}

// Git can remove .git and its registration before reporting a long-path error.
// Capture the directory identity and verify the checkout before running remove.
func windowsCleanupCandidate(ctx context.Context, req worktreeRemoveReq) os.FileInfo {
	if runtime.GOOS != "windows" || (!req.Force && !isValidGitSHA(req.BaseSHA)) ||
		!managedWindowsWorktree(req) || !plainWorktreeDir(req.WorktreePath) {
		return nil
	}
	dot, err := os.Lstat(filepath.Join(req.WorktreePath, ".git"))
	if err != nil || !dot.Mode().IsRegular() {
		return nil
	}
	out, err := workspaceGit(ctx, "-C", req.RepoRoot, "worktree", "list", "--porcelain", "-z").Output()
	if err != nil {
		return nil
	}
	for _, record := range strings.Split(string(out), "\x00\x00") {
		fields := strings.Split(record, "\x00")
		if len(fields) != 3 {
			continue
		}
		headOK := strings.HasPrefix(fields[1], "HEAD ")
		if !req.Force {
			headOK = fields[1] == "HEAD "+req.BaseSHA
		}
		if !samePath(strings.TrimPrefix(fields[0], "worktree "), req.WorktreePath) ||
			!headOK || fields[2] != "branch refs/heads/"+req.Branch {
			continue
		}
		dir, err := os.Open(req.WorktreePath)
		if err != nil {
			return nil
		}
		defer dir.Close()
		info, _ := dir.Stat()
		return info
	}
	return nil
}

func windowsRemovalError(out string) bool {
	msg := strings.ToLower(out)
	if strings.Contains(msg, "modified or untracked") || strings.Contains(msg, "locked") {
		return false
	}
	for _, fragment := range []string{"filename too long", "file name too long", "path too long", "failed to delete", "cannot remove directory", "failed to remove directory", "could not remove directory", "unable to remove directory", "directory not empty"} {
		if strings.Contains(msg, fragment) {
			return true
		}
	}
	return false
}

func extendedWorktreePath(dir string) string {
	dir = winClean(dir)
	if strings.HasPrefix(dir, "\\\\") {
		return "\\\\?\\UNC\\" + dir[2:]
	}
	return "\\\\?\\" + dir
}
