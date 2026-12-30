package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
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

// Reserve only while a branch mutation is in flight. A node resolves its own
// aliases and repo root, so gate new spawns on that machine until it replies.
// Never hold spawnMu or mu across a Git process or a tunnel request.
func (sp *Super) reserveBranchOperation(machine string) ([]string, func()) {
	if !sp.spawnMu.TryLock() {
		return nil, nil
	}
	defer sp.spawnMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.gitOperations[machine] {
		return nil, nil
	}
	if sp.gitOperations == nil {
		sp.gitOperations = make(map[string]bool)
	}
	sp.gitOperations[machine] = true
	var active []string
	for _, w := range sp.st.Workers {
		if w != nil && w.Machine == machine && !w.Ended && !w.Stopped && !w.historicalPTY {
			active = append(active, w.Cwd)
		}
	}
	return active, func() {
		sp.mu.Lock()
		delete(sp.gitOperations, machine)
		sp.mu.Unlock()
	}
}

type worktreeCreateReq struct {
	RepoDir      string `json:"repo_dir"`
	WorktreePath string `json:"worktree_path,omitempty"`
	WorkerName   string `json:"worker_name,omitempty"`
	Hash8        string `json:"hash8,omitempty"`
	Branch       string `json:"branch,omitempty"`
}

const worktreeStashWarning = "[worktree] Git stash is shared across all worktrees of this repo: NEVER run `git stash pop/drop/clear`; use a temporary WIP commit instead."

type worktreeCreateResp struct {
	RepoRoot     string `json:"repo_root"`
	WorktreePath string `json:"worktree_path"`
	Branch       string `json:"branch"`
	BaseRef      string `json:"base_ref"`
	BaseSHA      string `json:"base_sha"`
	BaseDrift    string `json:"base_drift,omitempty"`
}

// probeLocalBaseDrift checks only local refs (never runs `git fetch`) to warn
// when HEAD is behind its local upstream tracking branch.
func probeLocalBaseDrift(ctx context.Context, repoRoot, baseRef string) string {
	if strings.TrimSpace(repoRoot) == "" {
		return ""
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	upstream := "@{u}"
	upOut, err := workspaceGit(pctx, "-C", repoRoot, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}").Output()
	if err == nil && strings.TrimSpace(string(upOut)) != "" {
		upstream = strings.TrimSpace(string(upOut))
	} else {
		candidate := ""
		if baseRef != "" && baseRef != "HEAD" {
			candidate = "origin/" + baseRef
		} else {
			candidate = "origin/main"
		}
		if workspaceGit(pctx, "-C", repoRoot, "rev-parse", "--verify", "--quiet", "refs/remotes/"+candidate).Run() != nil {
			return ""
		}
		upstream = candidate
	}
	countOut, err := workspaceGit(pctx, "-C", repoRoot, "rev-list", "--count", "HEAD.."+upstream).Output()
	if err != nil {
		return ""
	}
	behindStr := strings.TrimSpace(string(countOut))
	if behindStr == "" || behindStr == "0" {
		return ""
	}
	logOut, _ := workspaceGit(pctx, "-C", repoRoot, "log", "--format=%h %s", "-n", "3", "HEAD.."+upstream).Output()
	var subjects []string
	for _, line := range strings.Split(strings.TrimSpace(string(logOut)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			subjects = append(subjects, clip(line, 90))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[worktree baseDrift] Local %s is %s commit(s) behind %s (local ref check, no git fetch).", firstNonEmpty(baseRef, "HEAD"), behindStr, upstream)
	if len(subjects) > 0 {
		fmt.Fprintf(&b, "\n  Recent %s commits: %s", upstream, strings.Join(subjects, " | "))
	}
	return b.String()
}

func workerNameStem(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	for {
		trimmed := strings.TrimRight(s, "0123456789")
		if trimmed == s {
			break
		}
		trimmed = strings.TrimRight(trimmed, "-_v")
		if trimmed == "" {
			break
		}
		s = trimmed
	}
	return s
}

func similarWorkerNames(a, b string) bool {
	sa, sb := workerNameStem(a), workerNameStem(b)
	if sa == "" || sb == "" {
		return false
	}
	// Ignore generic auto-generated engine stems like "codex" or "agy".
	switch sa {
	case "codex", "agy", "claude", "worker":
		return false
	}
	if sa == sb {
		return true
	}
	if len(sa) >= 4 && len(sb) >= 4 && (strings.HasPrefix(sa, sb) || strings.HasPrefix(sb, sa)) {
		return true
	}
	return false
}

// findDuplicateActiveWorkerWarning returns a non-blocking warning when another
// active (non-ended) worker is already operating on the same project/repo or
// nearby directory/name.
func findDuplicateActiveWorkerWarning(workers map[string]*Worker, machine, name, cwd, worktreeRepo, projectID string) string {
	if len(workers) == 0 {
		return ""
	}
	names := make([]string, 0, len(workers))
	for k := range workers {
		names = append(names, k)
	}
	sort.Strings(names)
	var matches []string
	for _, k := range names {
		other := workers[k]
		if other == nil || other.Name == name || other.Ended || other.Stopped || other.historicalPTY {
			continue
		}
		sameProject := projectID != "" && other.Identity != nil && other.Identity.ProjectID == projectID
		sameRepo := false
		if worktreeRepo != "" {
			if (other.WorktreeRepo != "" && samePath(other.WorktreeRepo, worktreeRepo)) ||
				(other.Cwd != "" && workspacePathsOverlap(other.Cwd, worktreeRepo)) {
				sameRepo = true
			}
		} else if cwd != "" && other.WorktreeRepo != "" && other.Machine == machine && workspacePathsOverlap(cwd, other.WorktreeRepo) {
			sameRepo = true
		}
		sameDir := other.Machine == machine && cwd != "" && other.Cwd != "" && workspacePathsOverlap(other.Cwd, cwd)
		closeName := similarWorkerNames(name, other.Name)
		if sameRepo || sameDir || (sameProject && (closeName || other.Machine == machine)) {
			matches = append(matches, fmt.Sprintf("%s(%s)", other.Name, other.Status))
		}
	}
	if len(matches) == 0 {
		return ""
	}
	if len(matches) > 3 {
		matches = append(matches[:3], fmt.Sprintf("+%d more", len(matches)-3))
	}
	return "active worker(s) already on same repo/project: " + strings.Join(matches, ", ") + " — verify this is not a duplicate dispatch"
}

type worktreeRemoveReq struct {
	RepoRoot     string `json:"repo_root"`
	WorktreePath string `json:"worktree_path"`
	Branch       string `json:"branch,omitempty"`
	BaseSHA      string `json:"base_sha,omitempty"`
	Force        bool   `json:"force,omitempty"`
}

type worktreeRemoveResp struct {
	Removed  bool   `json:"removed"`
	Retained bool   `json:"retained,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Path     string `json:"path,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

func sanitizeWorktreeSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "worker"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "worker"
	}
	return out
}

func worktreeBranchName(workerName, hash8 string) string {
	seg := sanitizeWorktreeSegment(workerName)
	h := sanitizeWorktreeSegment(hash8)
	if len(h) > 8 {
		h = h[:8]
	}
	if h == "" || h == "worker" {
		h = hashToken(workerName + time.Now().Format(time.RFC3339Nano))[:8]
	}
	return fmt.Sprintf("collie/%s-%s", seg, h)
}

func worktreeRetainedHint(wtPath, branch, reason string) string {
	parts := []string{fmt.Sprintf("worktree retained (%s)", reason)}
	if branch != "" {
		parts = append(parts, "branch="+branch)
	}
	if wtPath != "" {
		parts = append(parts, fmt.Sprintf("path=%q", wtPath))
	}
	cleanup := fmt.Sprintf("manual cleanup: git worktree remove --force %q", wtPath)
	if branch != "" {
		cleanup += fmt.Sprintf(" && git branch -D %s", branch)
	}
	return strings.Join(parts, " ") + "; " + cleanup
}

// Scope Git for Windows long-path support to Collie's own commands.
func workspaceGit(ctx context.Context, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		args = append([]string{"-c", "core.longpaths=true"}, args...)
	}
	return exec.CommandContext(ctx, "git", args...)
}

var runWorktreeRemove = func(ctx context.Context, args ...string) ([]byte, error) {
	return workspaceGit(ctx, args...).CombinedOutput()
}

// createGitWorktree verifies repoDir is inside a Git repository and creates a
// named-branch worktree (collie/<worker>-<hash8>) at worktreePath, recording
// baseRef and baseSHA. On failure, any partial directory is rolled back.
func createGitWorktree(ctx context.Context, req worktreeCreateReq) (worktreeCreateResp, error) {
	if strings.TrimSpace(req.RepoDir) == "" {
		return worktreeCreateResp{}, fmt.Errorf("--worktree requires a non-empty working directory")
	}
	topCmd := workspaceGit(ctx, "-C", req.RepoDir, "rev-parse", "--show-toplevel")
	var topOut, topErr bytes.Buffer
	topCmd.Stdout = &topOut
	topCmd.Stderr = &topErr
	if err := topCmd.Run(); err != nil {
		msg := strings.TrimSpace(topErr.String())
		if msg == "" {
			msg = err.Error()
		}
		return worktreeCreateResp{}, fmt.Errorf("--worktree requires a Git repository (%s): %s", req.RepoDir, msg)
	}
	repoRoot := strings.TrimSpace(topOut.String())
	if repoRoot == "" {
		return worktreeCreateResp{}, fmt.Errorf("--worktree could not resolve Git repository root for %s", req.RepoDir)
	}

	shaCmd := workspaceGit(ctx, "-C", repoRoot, "rev-parse", "HEAD")
	var shaOut, shaErr bytes.Buffer
	shaCmd.Stdout = &shaOut
	shaCmd.Stderr = &shaErr
	if err := shaCmd.Run(); err != nil {
		msg := strings.TrimSpace(shaErr.String())
		if msg == "" {
			msg = err.Error()
		}
		return worktreeCreateResp{}, fmt.Errorf("--worktree requires at least one commit (HEAD): %s", msg)
	}
	baseSHA := strings.TrimSpace(shaOut.String())

	baseRef := "HEAD"
	refCmd := workspaceGit(ctx, "-C", repoRoot, "symbolic-ref", "--short", "-q", "HEAD")
	if refOut, err := refCmd.Output(); err == nil {
		if r := strings.TrimSpace(string(refOut)); r != "" {
			baseRef = r
		}
	}

	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		branch = worktreeBranchName(req.WorkerName, req.Hash8)
	}

	wtPath, err := reserveWorktreePath(req.WorktreePath, branch)
	if err != nil {
		return worktreeCreateResp{}, fmt.Errorf("create worktree directory: %w", err)
	}
	addCmd := workspaceGit(ctx, "-C", repoRoot, "-c", "user.name=collie", "-c", "user.email=collie@local", "worktree", "add", "-b", branch, wtPath, baseSHA)
	var addOut, addErr bytes.Buffer
	addCmd.Stdout = &addOut
	addCmd.Stderr = &addErr
	if err := addCmd.Run(); err != nil {
		rmPath := wtPath
		if runtime.GOOS == "windows" {
			rmPath = extendedWorktreePath(wtPath)
		}
		_ = removeDirAllRetry(rmPath)
		msg := strings.TrimSpace(addErr.String())
		if msg == "" {
			msg = strings.TrimSpace(addOut.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return worktreeCreateResp{}, fmt.Errorf("git worktree add failed: %s", msg)
	}
	return worktreeCreateResp{
		RepoRoot:     repoRoot,
		WorktreePath: wtPath,
		Branch:       branch,
		BaseRef:      baseRef,
		BaseSHA:      baseSHA,
		BaseDrift:    probeLocalBaseDrift(ctx, repoRoot, baseRef),
	}, nil
}

// inspectWorktreeRetention checks whether worktreePath has uncommitted changes
// or unmerged commits ahead of baseSHA.
func inspectWorktreeRetention(ctx context.Context, worktreePath, baseSHA string) (retain bool, reason string) {
	statusCmd := workspaceGit(ctx, "-C", worktreePath, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	if out, err := statusCmd.Output(); err != nil {
		return true, "could not verify worktree status"
	} else if strings.TrimSpace(string(out)) != "" {
		return true, "uncommitted changes"
	}
	if strings.TrimSpace(baseSHA) != "" {
		logCmd := workspaceGit(ctx, "-C", worktreePath, "log", "--oneline", strings.TrimSpace(baseSHA)+"..HEAD")
		if out, err := logCmd.Output(); err != nil {
			return true, "could not verify worktree commits"
		} else {
			trimmed := strings.TrimSpace(string(out))
			if trimmed != "" {
				n := len(strings.Split(trimmed, "\n"))
				short := baseSHA
				if len(short) > 8 {
					short = short[:8]
				}
				return true, fmt.Sprintf("%d unmerged commit(s) ahead of %s", n, short)
			}
		}
	}
	return false, ""
}

// removeGitWorktree safely removes a worktree created by createGitWorktree.
// Unless req.Force is true, any uncommitted changes or unmerged commits ahead
// of BaseSHA prevent removal and return Retained=true with manual cleanup hints.
func removeGitWorktree(ctx context.Context, req worktreeRemoveReq) (worktreeRemoveResp, error) {
	if strings.TrimSpace(req.WorktreePath) == "" {
		return worktreeRemoveResp{Removed: true}, nil
	}
	if !req.Force {
		if _, err := os.Stat(req.WorktreePath); os.IsNotExist(err) {
			return worktreeRemoveResp{Removed: true, Branch: req.Branch, Path: req.WorktreePath}, nil
		} else if err != nil {
			return worktreeRemoveResp{}, err
		}
		if strings.TrimSpace(req.RepoRoot) == "" {
			return worktreeRemoveResp{}, fmt.Errorf("cannot verify worktree without repository root")
		}
		if retain, reason := inspectWorktreeRetention(ctx, req.WorktreePath, req.BaseSHA); retain {
			return worktreeRemoveResp{
				Removed:  false,
				Retained: true,
				Reason:   reason,
				Branch:   req.Branch,
				Path:     req.WorktreePath,
				Hint:     worktreeRetainedHint(req.WorktreePath, req.Branch, reason),
			}, nil
		}
	}
	if strings.TrimSpace(req.RepoRoot) == "" {
		return worktreeRemoveResp{}, fmt.Errorf("cannot remove worktree without repository root")
	}
	candidate := windowsCleanupCandidate(ctx, req)
	args := []string{"-C", req.RepoRoot, "worktree", "remove"}
	if req.Force {
		args = append(args, "--force")
	}
	args = append(args, req.WorktreePath)
	out, err := runWorktreeRemove(ctx, args...)
	if err != nil {
		failure := fmt.Errorf("git worktree remove: %w (%s)", err, strings.TrimSpace(string(out)))
		if candidate == nil || ctx.Err() != nil || !windowsRemovalError(string(out)) {
			return worktreeRemoveResp{}, failure
		}
		current, statErr := os.Lstat(req.WorktreePath)
		if statErr == nil {
			if !current.IsDir() || !os.SameFile(candidate, current) || !plainWorktreeDir(req.WorktreePath) {
				return worktreeRemoveResp{}, failure
			}
			if err := removeDirAllRetry(extendedWorktreePath(req.WorktreePath)); err != nil {
				return worktreeRemoveResp{}, fmt.Errorf("%v; fallback cleanup: %w", failure, err)
			}
		} else if !os.IsNotExist(statErr) {
			return worktreeRemoveResp{}, failure
		}
	}
	if out, err := workspaceGit(ctx, "-C", req.RepoRoot, "worktree", "prune").CombinedOutput(); err != nil {
		return worktreeRemoveResp{}, fmt.Errorf("git worktree prune: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(req.Branch) != "" {
		delFlag := "-d"
		if req.Force {
			delFlag = "-D"
		}
		_ = workspaceGit(ctx, "-C", req.RepoRoot, "branch", delFlag, req.Branch).Run()
	}
	return worktreeRemoveResp{
		Removed: true,
		Branch:  req.Branch,
		Path:    req.WorktreePath,
	}, nil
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
			if err != nil || entry.Type()&os.ModeSymlink != 0 {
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

// handleNodeWorktreeCreate handles POST /node/worktree/create on a node.
func (s *Server) handleNodeWorktreeCreate(w http.ResponseWriter, r *http.Request) {
	var req worktreeCreateReq
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	resp, err := createGitWorktree(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleNodeWorktreeRemove handles POST /node/worktree/remove on a node.
func (s *Server) handleNodeWorktreeRemove(w http.ResponseWriter, r *http.Request) {
	var req worktreeRemoveReq
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	resp, err := removeGitWorktree(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (sp *Super) postNodeWorktree(ctx context.Context, machineID, endpoint string, in, out any) error {
	if sp == nil || sp.s == nil || sp.s.fleet == nil {
		return fmt.Errorf("fleet unavailable for remote worktree on machine %q", machineID)
	}
	client, err := sp.s.fleet.Client(machineID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node"+endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &errBody) == nil && errBody.Error != "" {
			return fmt.Errorf("%s", errBody.Error)
		}
		return fmt.Errorf("remote node %s returned HTTP %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return err
		}
	}
	return nil
}

func (sp *Super) isLocalMachineID(machineID string) bool {
	if strings.TrimSpace(machineID) == "" {
		return true
	}
	if sp != nil && sp.s != nil && sp.s.fleet != nil {
		if m, err := sp.s.fleet.machine(machineID); err == nil && m != nil {
			return m.Local
		}
	}
	return false
}

func (sp *Super) createWorkerWorktree(ctx context.Context, machineID string, local bool, req worktreeCreateReq) (worktreeCreateResp, error) {
	if local {
		return createGitWorktree(ctx, req)
	}
	// The node chooses a writable root in its own path namespace.
	req.WorktreePath = ""
	var resp worktreeCreateResp
	if err := sp.postNodeWorktree(ctx, machineID, "/node/worktree/create", req, &resp); err != nil {
		return worktreeCreateResp{}, err
	}
	return resp, nil
}

func (sp *Super) cleanupWorkerWorktree(machineID string, req worktreeRemoveReq) (worktreeRemoveResp, error) {
	if strings.TrimSpace(req.WorktreePath) == "" {
		return worktreeRemoveResp{Removed: true}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if sp.isLocalMachineID(machineID) {
		return removeGitWorktree(ctx, req)
	}
	var resp worktreeRemoveResp
	if err := sp.postNodeWorktree(ctx, machineID, "/node/worktree/remove", req, &resp); err != nil {
		return worktreeRemoveResp{}, err
	}
	return resp, nil
}

func (sp *Super) sweepEndedWorktrees() {
	type target struct {
		name    string
		machine string
		req     worktreeRemoveReq
	}
	var pending []target
	sp.mu.Lock()
	if sp.st != nil {
		now := sp.now()
		checkRetained := !now.Before(sp.nextRetainedCheck)
		for _, w := range sp.st.Workers {
			if w != nil && (w.Ended || w.Stopped) && w.WorktreePath != "" && (!w.WorktreeRetained || checkRetained) {
				if w.WorktreeRetained {
					sp.nextRetainedCheck = now.Add(time.Minute)
				}
				pending = append(pending, target{
					name:    w.Name,
					machine: w.Machine,
					req: worktreeRemoveReq{
						RepoRoot:     w.WorktreeRepo,
						WorktreePath: w.WorktreePath,
						Branch:       w.WorktreeBranch,
						BaseSHA:      w.WorktreeBaseSHA,
						Force:        false,
					},
				})
			}
		}
	}
	sp.mu.Unlock()
	for _, item := range pending {
		res, err := sp.cleanupWorkerWorktree(item.machine, item.req)
		if err != nil {
			continue
		}
		sp.mu.Lock()
		if sp.st != nil {
			if w := sp.st.Workers[item.name]; w != nil && (w.Ended || w.Stopped) && w.Machine == item.machine && w.WorktreePath == item.req.WorktreePath {
				if res.Retained && !w.WorktreeRetained {
					w.WorktreeRetained = true
					w.WorktreeNote = res.Hint
					sp.markWorkerDirtyLocked(w.Name)
					sp.addEntryLocked("event", w.Thread, fmt.Sprintf("%s worktree 已保留（%s）：branch=%s；%s", w.Name, res.Reason, res.Branch, res.Hint), w.Name, "warn")
				} else if res.Removed {
					w.WorktreeRepo, w.WorktreePath = "", ""
					w.WorktreeBranch, w.WorktreeBaseRef, w.WorktreeBaseSHA = "", "", ""
					w.WorktreeRetained, w.WorktreeNote = false, ""
					sp.markWorkerDirtyLocked(w.Name)
				}
			}
		}
		sp.mu.Unlock()
	}
}
