package collie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type gitAnchor struct {
	HeadSHA  string `json:"head_sha,omitempty"`
	DiffHash string `json:"diff_hash,omitempty"`
}

type GitAnchorStatus struct {
	BaseSHA     string `json:"base_sha,omitempty"`
	HeadSHA     string `json:"head_sha,omitempty"`
	DiffHash    string `json:"diff_hash,omitempty"`
	CurrentHead string `json:"current_head,omitempty"`
	CurrentDiff string `json:"current_diff,omitempty"`
	Drifted     bool   `json:"drifted,omitempty"`
	DriftNote   string `json:"drift_note,omitempty"`
}

func shortGitSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func isValidGitSHA(sha string) bool {
	sha = strings.TrimSpace(sha)
	if len(sha) < 7 || len(sha) > 64 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func probeLocalGitSnapshot(ctx context.Context, dir string) gitAnchor {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return gitAnchor{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	headOut, err := exec.CommandContext(pctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return gitAnchor{}
	}
	headSHA := strings.TrimSpace(string(headOut))
	if !isValidGitSHA(headSHA) {
		return gitAnchor{}
	}

	statOut, err := exec.CommandContext(pctx, "git", "-C", dir, "diff", "HEAD", "--stat").Output()
	if err != nil {
		statOut, _ = exec.CommandContext(pctx, "git", "-C", dir, "diff", "--stat").Output()
	}
	sum := sha256.Sum256(bytes.TrimSpace(statOut))
	return gitAnchor{
		HeadSHA:  headSHA,
		DiffHash: hex.EncodeToString(sum[:])[:12],
	}
}

// resetGitWorktree resets an exclusive git worktree back to baseSHA and cleans
// untracked files. It refuses non-worktree directories (where .git is a directory)
// and surfaces an explicit error if index.lock exists.
func resetGitWorktree(ctx context.Context, worktreePath, baseSHA string) error {
	worktreePath = strings.TrimSpace(worktreePath)
	baseSHA = strings.TrimSpace(baseSHA)
	if worktreePath == "" {
		return errors.New("refusing --reset-worktree: empty worktree path")
	}
	if !isValidGitSHA(baseSHA) {
		return fmt.Errorf("refusing --reset-worktree: invalid base_sha %q", baseSHA)
	}
	dotGit := filepath.Join(worktreePath, ".git")
	fi, err := os.Stat(dotGit)
	if err != nil {
		return fmt.Errorf("refusing --reset-worktree: %s is not a git worktree (%v)", worktreePath, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("refusing --reset-worktree: %s is a primary git repository, not an isolated worktree", worktreePath)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	gitDirOut, err := exec.CommandContext(rctx, "git", "-C", worktreePath, "rev-parse", "--git-dir").Output()
	if err != nil {
		return fmt.Errorf("refusing --reset-worktree: cannot resolve git dir for %s: %w", worktreePath, err)
	}
	gitDir := strings.TrimSpace(string(gitDirOut))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktreePath, gitDir)
	}
	for _, lockPath := range []string{filepath.Join(gitDir, "index.lock"), filepath.Join(dotGit, "index.lock")} {
		if _, err := os.Stat(lockPath); err == nil {
			return fmt.Errorf("cannot reset worktree: %s exists (another git process may be running)", lockPath)
		}
	}

	verifyCmd := exec.CommandContext(rctx, "git", "-C", worktreePath, "rev-parse", "--verify", baseSHA+"^{commit}")
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("refusing --reset-worktree: base_sha %s not found: %s", baseSHA, strings.TrimSpace(string(out)))
	}

	resetCmd := exec.CommandContext(rctx, "git", "-C", worktreePath, "-c", "user.name=collie", "-c", "user.email=collie@local", "reset", "--hard", baseSHA)
	if out, err := resetCmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git reset --hard %s failed: %s", baseSHA, msg)
	}
	cleanCmd := exec.CommandContext(rctx, "git", "-C", worktreePath, "clean", "-fd")
	if out, err := cleanCmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git clean -fd failed: %s", msg)
	}
	return nil
}

type nodeGitAnchorReq struct {
	Cwd string `json:"cwd"`
}

type nodeWorktreeResetReq struct {
	WorktreePath string `json:"worktree_path"`
	BaseSHA      string `json:"base_sha"`
}

func (s *Server) handleNodeGitAnchor(w http.ResponseWriter, r *http.Request) {
	var req nodeGitAnchorReq
	if !decode(w, r, &req) {
		return
	}
	writeJSON(w, 200, probeLocalGitSnapshot(r.Context(), req.Cwd))
}

func (s *Server) handleNodeWorktreeReset(w http.ResponseWriter, r *http.Request) {
	var req nodeWorktreeResetReq
	if !decode(w, r, &req) {
		return
	}
	if err := resetGitWorktree(r.Context(), req.WorktreePath, req.BaseSHA); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (sp *Super) probeGitSnapshot(ctx context.Context, machineID, cwd string) gitAnchor {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return gitAnchor{}
	}
	if sp == nil || sp.isLocalMachineID(machineID) {
		return probeLocalGitSnapshot(ctx, cwd)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var resp gitAnchor
	if err := sp.postNodeWorktree(pctx, machineID, "/node/git/anchor", nodeGitAnchorReq{Cwd: cwd}, &resp); err != nil {
		return gitAnchor{}
	}
	return resp
}

func (sp *Super) resetWorkerWorktree(ctx context.Context, machineID, worktreePath, baseSHA string) error {
	if sp == nil || sp.isLocalMachineID(machineID) {
		return resetGitWorktree(ctx, worktreePath, baseSHA)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var resp map[string]any
	return sp.postNodeWorktree(rctx, machineID, "/node/worktree/reset", nodeWorktreeResetReq{
		WorktreePath: worktreePath,
		BaseSHA:      baseSHA,
	}, &resp)
}

func (sp *Super) inspectAttemptGitAnchor(ctx context.Context, a TaskAttempt) *GitAnchorStatus {
	if a.BaseSHA == "" && a.HeadSHA == "" && a.DiffHash == "" {
		return nil
	}
	st := &GitAnchorStatus{
		BaseSHA:  a.BaseSHA,
		HeadSHA:  a.HeadSHA,
		DiffHash: a.DiffHash,
	}
	if a.Cwd != "" && a.HeadSHA != "" {
		cur := sp.probeGitSnapshot(ctx, a.Machine, a.Cwd)
		if cur.HeadSHA != "" {
			st.CurrentHead = cur.HeadSHA
			st.CurrentDiff = cur.DiffHash
			if cur.HeadSHA != a.HeadSHA || (a.DiffHash != "" && cur.DiffHash != a.DiffHash) {
				st.Drifted = true
				st.DriftNote = fmt.Sprintf("workspace drifted since submission (submitted=%s/%s current=%s/%s)",
					shortGitSHA(a.HeadSHA), a.DiffHash, shortGitSHA(cur.HeadSHA), cur.DiffHash)
			}
		}
	}
	return st
}

// resetExclusiveWorktreeForAttempt enforces strict safety guards before
// executing `git reset --hard <base_sha> && git clean -fd` on a rework target:
// 1. Target worker must have an exclusive --worktree path matching the attempt.
// 2. A valid base_sha must exist on the attempt or worker worktree record.
// 3. No other active worker on the same machine may share or overlap that path.
func (sp *Super) resetExclusiveWorktreeForAttempt(ctx context.Context, taskID, attemptID string) error {
	if sp == nil || sp.ledger == nil {
		return errors.New("ledger unavailable")
	}
	a, err := sp.ledger.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	if taskID != "" && a.TaskID != taskID {
		return ErrTaskTransition
	}

	sp.mu.Lock()
	w, err := sp.lookupWorkerLocked(a.WorkerName)
	if err != nil {
		sp.mu.Unlock()
		return err
	}
	if w == nil || strings.TrimSpace(w.WorktreePath) == "" {
		sp.mu.Unlock()
		return fmt.Errorf("refusing --reset-worktree: worker %q is not in an exclusive --worktree", a.WorkerName)
	}
	wtPath := strings.TrimSpace(w.WorktreePath)
	if a.Cwd != "" && !samePath(wtPath, a.Cwd) {
		sp.mu.Unlock()
		return fmt.Errorf("refusing --reset-worktree: attempt cwd %q does not match worktree %q", a.Cwd, wtPath)
	}
	baseSHA := firstNonEmpty(a.BaseSHA, w.WorktreeBaseSHA)
	if !isValidGitSHA(baseSHA) {
		sp.mu.Unlock()
		return fmt.Errorf("refusing --reset-worktree: missing valid base_sha for attempt %s", attemptID)
	}
	machineID := w.Machine
	if sp.st != nil {
		for _, other := range sp.st.Workers {
			if other == nil || other.Name == w.Name || other.Ended || other.Stopped || other.Machine != machineID {
				continue
			}
			if (other.Cwd != "" && workspacePathsOverlap(other.Cwd, wtPath)) ||
				(other.WorktreePath != "" && workspacePathsOverlap(other.WorktreePath, wtPath)) {
				sp.mu.Unlock()
				return fmt.Errorf("refusing --reset-worktree: active worker %q shares worktree path %q", other.Name, wtPath)
			}
		}
	}
	sp.mu.Unlock()

	if err := sp.resetWorkerWorktree(ctx, machineID, wtPath, baseSHA); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return err
	}
	return nil
}
