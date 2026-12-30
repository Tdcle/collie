package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type branchChange struct {
	Name         string `json:"name"`
	ExpectedHead string `json:"expected_head"`
}

type nodeGitRequest struct {
	branchChange
	Cwd    string   `json:"cwd"`
	Active []string `json:"active,omitempty"`
}

type branchState struct {
	Root          string            `json:"root,omitempty"` // node to Hub only
	ActiveWorkers []string          `json:"active_workers,omitempty"`
	Head          string            `json:"head"`
	Branch        string            `json:"branch"`
	Branches      []string          `json:"branches"`
	Dirty         bool              `json:"dirty"`
	Remotes       map[string]string `json:"remotes"`
}

func branchGit(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{"--no-optional-locks", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false", "-c", "protocol.allow=never", "-C", dir}
	cmd := workspaceGit(ctx, append(base, args...)...)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		if !strings.HasPrefix(k, "GIT_") && !strings.HasPrefix(k, "COLLIE_") && !strings.HasPrefix(k, "GH_") && !strings.HasPrefix(k, "GITHUB_") && k != "SSH_AUTH_SOCK" && k != "SSH_ASKPASS" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	// Keep the host's normal line-ending and attribute settings. In particular,
	// Git for Windows sets core.autocrlf in the system config, and a fresh
	// submodule checkout can otherwise appear dirty on the first stat change.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.Output()
	return strings.TrimRight(string(out), "\r\n"), err
}

// Git still validates the full ref syntax with check-ref-format.
func reservedBranchName(name string) bool {
	return name == "" || len(name) > 255 || strings.HasPrefix(name, "-") || name == "@" || name == "HEAD" || strings.HasPrefix(name, "refs/") || strings.Contains(name, "@{")
}

func (st branchState) checkChange(op string, q branchChange) string {
	if st.Dirty {
		return "dirty_worktree"
	}
	if st.Head == "" || q.ExpectedHead != st.Head || !isValidGitSHA(st.Head) {
		return "head_changed"
	}
	exists := slices.Contains(st.Branches, q.Name)
	switch op {
	case "switch":
		if !exists {
			return "branch_not_found"
		}
	case "create":
		if exists {
			return "branch_exists"
		}
	default:
		return "invalid_request"
	}
	return ""
}

func gitOperationInProgress(gitDir string) bool {
	for _, marker := range []string{"index.lock", "MERGE_HEAD", "rebase-apply", "rebase-merge", "REBASE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_LOG"} {
		if _, err := os.Lstat(filepath.Join(gitDir, marker)); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

func gitDirty(ctx context.Context, dir string) (bool, string) {
	gitDir, err := branchGit(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil || gitDir == "" {
		return false, "git_failed"
	}
	if gitOperationInProgress(gitDir) {
		return true, ""
	}
	out, err := branchGit(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return false, "git_failed"
	}
	return out != "", ""
}

func (s *Server) runBranch(ctx context.Context, op string, q nodeGitRequest) (branchState, string) {
	var st branchState
	if q.Cwd == "" {
		return st, "invalid_request"
	}
	dir := s.expand(q.Cwd)
	if secretPath(s.home, dir) {
		return st, "invalid_request"
	}
	root, err := branchGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || root == "" {
		return st, "not_git_repo"
	}
	if op != "inspect" {
		for _, cwd := range q.Active {
			path := s.expand(cwd)
			if real, err := filepath.EvalSymlinks(path); err == nil {
				path = real
			}
			if cwd == "" || workspacePathsOverlap(root, path) || workspacePathsOverlap(dir, s.expand(cwd)) {
				return st, "workspace_busy"
			}
		}
		if reservedBranchName(q.Name) {
			return st, "invalid_branch"
		}
		name, err := branchGit(ctx, root, "check-ref-format", "--branch", q.Name)
		if err != nil || name != q.Name {
			return st, "invalid_branch"
		}
	}
	refs, err := branchGit(ctx, root, "for-each-ref", "--format=%(refname:strip=2)", "refs/heads/")
	if err != nil {
		return st, "git_failed"
	}
	st.Branches = []string{}
	if refs != "" {
		st.Branches = strings.Split(strings.ReplaceAll(refs, "\r\n", "\n"), "\n")
	}
	st.Branch, _ = branchGit(ctx, root, "symbolic-ref", "--quiet", "HEAD")
	st.Branch = strings.TrimPrefix(st.Branch, "refs/heads/")
	st.Remotes = githubRemotes(ctx, root)
	var code string
	st.Dirty, code = gitDirty(ctx, root)
	if code != "" {
		return st, code
	}
	st.Head, err = branchGit(ctx, root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		st.Head = ""
	}
	if op == "inspect" {
		st.Root = root
		return st, ""
	}
	if code := st.checkChange(op, q.branchChange); code != "" {
		return st, code
	}
	if op == "switch" {
		_, err = branchGit(ctx, root, "switch", "--no-guess", q.Name)
	} else {
		_, err = branchGit(ctx, root, "switch", "-c", q.Name, q.ExpectedHead)
	}
	if err != nil {
		return st, "git_failed"
	}
	return s.runBranch(ctx, "inspect", nodeGitRequest{Cwd: root})
}

func (s *Server) nodeGit(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q nodeGitRequest
		if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil {
			githubError(w, "invalid_request")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		st, code := s.runBranch(ctx, op, q)
		if code != "" {
			githubError(w, code)
			return
		}
		writeJSON(w, 200, st)
	}
}

// Use the Git root already resolved by the node. Path keys are purely lexical:
// an inspect must not touch the filesystem for every worker (including remote ones).
func (s *Server) activeWorkspaceWorkers(p *Project, root string) []string {
	if s.sup == nil {
		return nil
	}
	home := s.home
	if p.Machine != "" {
		home = ""
		if s.fleet != nil {
			if m, err := s.fleet.machine(p.Machine); err == nil {
				home = m.Home
			}
		}
	}
	win := isWindowsPath(root) || isWindowsPath(p.Cwd) || isWindowsPath(home)
	key := projectPathKey(firstNonEmpty(root, p.Cwd), home, win)
	if key == "" {
		return nil
	}
	prefix := strings.TrimSuffix(key, "/") + "/"
	var names []string
	s.sup.mu.Lock()
	if s.sup.st != nil {
		for _, w := range s.sup.st.Workers {
			if w == nil || w.Machine != p.Machine || w.Ended || w.Stopped || w.Hibernating || w.historicalPTY ||
				w.MachineOffline || w.WorktreePath != "" || w.Name == "" {
				continue
			}
			switch w.Status {
			case "working", "starting", "waiting", "retrying":
				cwd := projectPathKey(w.Cwd, home, win)
				if cwd == key || strings.HasPrefix(cwd, prefix) {
					names = append(names, w.Name)
				}
			}
		}
	}
	s.sup.mu.Unlock()
	slices.Sort(names)
	return names
}

func (s *Server) projectGit(ctx context.Context, p *Project, op string, change branchChange) (branchState, string) {
	st, code := s.runProjectGit(ctx, p, op, change)
	// Only the Hub owns the worker list. Never forward names supplied by a node.
	st.ActiveWorkers = nil
	if op == "inspect" && code == "" {
		st.ActiveWorkers = s.activeWorkspaceWorkers(p, st.Root)
	}
	st.Root = ""
	return st, code
}

func (s *Server) runProjectGit(ctx context.Context, p *Project, op string, change branchChange) (branchState, string) {
	var st branchState
	q := nodeGitRequest{branchChange: change, Cwd: p.Cwd}
	if op != "inspect" {
		if change.ExpectedHead == "" {
			return st, "invalid_request"
		}
		active, release := s.sup.reserveBranchOperation(p.Machine)
		if release == nil {
			return st, "workspace_busy"
		}
		defer release()
		q.Active = active
		// Do not lift the lease merely because the browser disconnected.
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if p.Machine == "" {
		return s.runBranch(ctx, op, q)
	}
	if s.fleet == nil {
		return st, "machine_offline"
	}
	client, err := s.fleet.Client(p.Machine)
	if err != nil {
		return st, "machine_offline"
	}
	data, err := json.Marshal(q)
	if err != nil || len(data) > 1<<20 {
		return st, "workspace_busy"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/node/git/"+op, bytes.NewReader(data))
	if err != nil {
		return st, "git_failed"
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return st, "machine_offline"
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != 200 {
		var problem struct {
			Code string `json:"error_code"`
		}
		if dec.Decode(&problem) == nil && problem.Code != "" && githubHTTPStatus(problem.Code) < 500 {
			return st, problem.Code
		}
		if resp.StatusCode == 404 || resp.StatusCode == 405 {
			return st, "node_upgrade_required"
		}
		return st, "git_failed"
	}
	if dec.Decode(&st) != nil || st.Branches == nil {
		return st, "git_failed"
	}
	return st, ""
}

func (s *Server) gitInspect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var q struct {
		Machine string `json:"machine"`
		Cwd     string `json:"cwd"`
	}
	if !githubDecode(r, &q) {
		githubError(w, "invalid_request")
		return
	}
	m, code := workspaceTarget(s.workspaceMachines(), q.Machine, q.Cwd)
	if code != "" {
		githubError(w, code)
		return
	}
	p := &Project{Machine: m.ID, Cwd: q.Cwd}
	st, code := s.projectGit(r.Context(), p, "inspect", branchChange{})
	if code != "" {
		githubError(w, code)
		return
	}
	// A remote node must not be able to return credential-bearing clone URLs.
	if st.Remotes == nil {
		st.Remotes = map[string]string{}
	}
	for name, repo := range st.Remotes {
		if !githubRemoteName.MatchString(name) || !validGithubRepo(repo) {
			delete(st.Remotes, name)
		}
	}
	writeJSON(w, 200, st)
}

func (s *Server) branchAPI(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.githubProject(r.PathValue("id"))
		if p == nil {
			githubError(w, "project_not_found")
			return
		}
		var change branchChange
		if op != "inspect" && !githubDecode(r, &change) {
			githubError(w, "invalid_request")
			return
		}
		st, code := s.projectGit(r.Context(), p, op, change)
		if code != "" {
			githubError(w, code)
			return
		}
		writeJSON(w, 200, st)
	}
}
