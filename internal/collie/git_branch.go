package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	gitInspectFreshTTL = 12 * time.Second
	gitInspectStaleTTL = 30 * time.Second
	gitInspectMaxCache = 256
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

func branchGitRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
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
	return cmd.Output()
}

func branchGit(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := branchGitRaw(ctx, dir, args...)
	return strings.TrimRight(string(out), "\r\n"), err
}

func resolveGitDirs(dir string) (root, gitDir, commonDir string, ok bool) {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return "", "", "", false
	}
	realDir := dir
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		realDir = r
	} else {
		realDir = filepath.Clean(dir)
	}
	for cur := realDir; ; {
		dotGit := filepath.Join(cur, ".git")
		di, err := os.Stat(dotGit)
		if err == nil {
			switch {
			case di.IsDir():
				if _, err := os.Stat(filepath.Join(dotGit, "HEAD")); err != nil {
					return "", "", "", false
				}
				root, gitDir = cur, dotGit
			case di.Mode().IsRegular():
				f, err := os.Open(dotGit)
				if err != nil {
					return "", "", "", false
				}
				raw, err := io.ReadAll(io.LimitReader(f, 16<<10))
				f.Close()
				if err != nil {
					return "", "", "", false
				}
				resolved := ""
				for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
					line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
					if after, found := strings.CutPrefix(line, "gitdir:"); found {
						target := filepath.FromSlash(strings.TrimSpace(after))
						if target != "" {
							if !filepath.IsAbs(target) {
								target = filepath.Join(cur, target)
							}
							resolved = filepath.Clean(target)
						}
						break
					}
				}
				if resolved == "" {
					return "", "", "", false
				}
				gi, err := os.Stat(resolved)
				if err != nil || !gi.IsDir() {
					return "", "", "", false
				}
				root, gitDir = cur, resolved
			default:
				return "", "", "", false
			}
			if samePath(realDir, gitDir) {
				return "", "", "", false
			}
			if rel, err := filepath.Rel(gitDir, realDir); err == nil && filepath.IsLocal(rel) {
				return "", "", "", false
			}
			commonDir = gitDir
			if cf, err := os.Open(filepath.Join(gitDir, "commondir")); err == nil {
				raw, rerr := io.ReadAll(io.LimitReader(cf, 16<<10))
				cf.Close()
				if rerr == nil {
					line := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
					if i := strings.IndexByte(line, '\n'); i >= 0 {
						line = strings.TrimSpace(line[:i])
					}
					if line != "" {
						cand := filepath.FromSlash(line)
						if !filepath.IsAbs(cand) {
							cand = filepath.Join(gitDir, cand)
						}
						cand = filepath.Clean(cand)
						if ci, err := os.Stat(cand); err == nil && ci.IsDir() {
							commonDir = cand
						}
					}
				}
			}
			return root, gitDir, commonDir, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", "", false
		}
		cur = parent
	}
}

func gitConfigBool(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true", "yes", "on", "1":
		return true
	default:
		return false
	}
}

func gitConfigRemoteRepo(remote string) (string, bool) {
	if strings.HasPrefix(remote, "git@github.com:") {
		remote = "ssh://git@github.com/" + strings.TrimPrefix(remote, "git@github.com:")
	}
	u, err := url.Parse(remote)
	if err != nil || !strings.EqualFold(u.Hostname(), "github.com") || (u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "git") {
		return "", false
	}
	repo := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), ".git")
	if !validGithubRepo(repo) {
		return "", false
	}
	return repo, true
}

func parseGitConfigRemotes(data []byte, remotes map[string]string) (worktreeConfig bool) {
	s := string(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	n := len(s)
	i := 0
	section := ""
	subsection := ""
	hasSub := false

	skipComment := func() {
		for i < n && s[i] != '\n' {
			i++
		}
	}
	skipHSpace := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
	}
	isNameChar := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-'
	}

	for i < n {
		skipHSpace()
		if i >= n {
			break
		}
		switch s[i] {
		case '\n':
			i++
			continue
		case '#', ';':
			skipComment()
			continue
		case '[':
			i++
			skipHSpace()
			secStart := i
			for i < n && isNameChar(s[i]) {
				i++
			}
			sec := strings.ToLower(s[secStart:i])
			skipHSpace()
			if i >= n {
				break
			}
			if s[i] == ']' {
				i++
				section, subsection, hasSub = sec, "", false
				continue
			}
			if s[i] == '"' {
				i++
				var sub strings.Builder
				closed := false
				for i < n && s[i] != '\n' {
					if s[i] == '\\' && i+1 < n && s[i+1] != '\n' {
						i++
						sub.WriteByte(s[i])
						i++
						continue
					}
					if s[i] == '"' {
						i++
						closed = true
						break
					}
					sub.WriteByte(s[i])
					i++
				}
				skipHSpace()
				if closed && i < n && s[i] == ']' {
					i++
					section, subsection, hasSub = sec, sub.String(), true
					continue
				}
				skipComment()
				continue
			}
			if s[i] == '.' {
				i++
				subStart := i
				for i < n && s[i] != ']' && s[i] != '\n' {
					i++
				}
				if i < n && s[i] == ']' {
					section, subsection, hasSub = sec, strings.ToLower(strings.TrimSpace(s[subStart:i])), true
					i++
					continue
				}
				skipComment()
				continue
			}
			skipComment()
			continue
		}

		keyStart := i
		for i < n && s[i] != '=' && s[i] != '\n' && s[i] != '#' && s[i] != ';' && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		key := strings.ToLower(s[keyStart:i])
		skipHSpace()
		val := ""
		if i < n && s[i] == '=' {
			i++
			skipHSpace()
			var vb strings.Builder
			inQuote := false
			lastNonSpace := 0
			for i < n {
				c := s[i]
				if inQuote {
					if c == '\n' {
						break
					}
					if c == '"' {
						inQuote = false
						i++
						lastNonSpace = vb.Len()
						continue
					}
					if c == '\\' && i+1 < n {
						i++
						switch s[i] {
						case '\n':
							i++
							continue
						case 'n':
							vb.WriteByte('\n')
						case 't':
							vb.WriteByte('\t')
						case 'b':
							vb.WriteByte('\b')
						default:
							vb.WriteByte(s[i])
						}
						i++
						lastNonSpace = vb.Len()
						continue
					}
					vb.WriteByte(c)
					i++
					lastNonSpace = vb.Len()
					continue
				}
				if c == '\n' {
					i++
					break
				}
				if c == '#' || c == ';' {
					skipComment()
					break
				}
				if c == '"' {
					inQuote = true
					i++
					continue
				}
				if c == '\\' && i+1 < n {
					i++
					switch s[i] {
					case '\n':
						i++
						continue
					case 'n':
						vb.WriteByte('\n')
					case 't':
						vb.WriteByte('\t')
					case 'b':
						vb.WriteByte('\b')
					default:
						vb.WriteByte(s[i])
					}
					i++
					lastNonSpace = vb.Len()
					continue
				}
				vb.WriteByte(c)
				i++
				if c != ' ' && c != '\t' {
					lastNonSpace = vb.Len()
				}
			}
			val = vb.String()[:lastNonSpace]
		} else {
			if i < n && (s[i] == '#' || s[i] == ';') {
				skipComment()
			} else if i < n && s[i] == '\n' {
				i++
			}
			if key != "" {
				val = "true"
			}
		}

		if section == "extensions" && !hasSub && key == "worktreeconfig" {
			worktreeConfig = gitConfigBool(val)
		} else if section == "remote" && hasSub && key == "url" && githubRemoteName.MatchString(subsection) {
			if repo, ok := gitConfigRemoteRepo(val); ok {
				remotes[subsection] = repo
			}
		}
	}
	return worktreeConfig
}

func readGitHubRemotes(commonDir, gitDir string) map[string]string {
	remotes := map[string]string{}
	readCfg := func(path string) ([]byte, bool) {
		f, err := os.Open(path)
		if err != nil {
			return nil, false
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 1<<20))
		return data, err == nil
	}
	var wtCfg bool
	if commonDir != "" {
		if data, ok := readCfg(filepath.Join(commonDir, "config")); ok {
			wtCfg = parseGitConfigRemotes(data, remotes)
		}
	}
	if wtCfg && gitDir != "" && !samePath(gitDir, commonDir) {
		if data, ok := readCfg(filepath.Join(gitDir, "config.worktree")); ok {
			parseGitConfigRemotes(data, remotes)
		}
	}
	return remotes
}

func parseGitStatusPorcelainV2(raw []byte) (head, branch string, dirty bool) {
	if len(raw) == 0 {
		return "", "", false
	}
	tokens := bytes.Split(raw, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) == 0 {
			continue
		}
		if bytes.HasPrefix(tok, []byte("# ")) {
			if v, ok := bytes.CutPrefix(tok, []byte("# branch.oid ")); ok {
				s := string(v)
				if s != "(initial)" && isValidGitSHA(s) {
					head = s
				}
			} else if v, ok := bytes.CutPrefix(tok, []byte("# branch.head ")); ok {
				s := string(v)
				if s != "(detached)" {
					branch = s
				}
			}
			continue
		}
		dirty = true
		if bytes.HasPrefix(tok, []byte("2 ")) && i+1 < len(tokens) {
			i++ // skip rename/copy original path token
		}
	}
	return head, branch, dirty
}

func inspectBranchFast(ctx context.Context, root, gitDir, commonDir string) (branchState, string) {
	var (
		st        branchState
		statusRaw []byte
		statusErr error
		refsOut   string
		refsErr   error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		statusRaw, statusErr = branchGitRaw(ctx, root, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	}()
	go func() {
		defer wg.Done()
		refsOut, refsErr = branchGit(ctx, root, "for-each-ref", "--format=%(refname:strip=2)", "refs/heads/")
	}()
	opDirty := gitOperationInProgress(gitDir)
	remotes := readGitHubRemotes(commonDir, gitDir)
	wg.Wait()
	if statusErr != nil || refsErr != nil {
		return st, "git_failed"
	}
	head, branch, statusDirty := parseGitStatusPorcelainV2(statusRaw)
	st.Head = head
	st.Branch = branch
	st.Branches = []string{}
	if refsOut != "" {
		st.Branches = strings.Split(strings.ReplaceAll(refsOut, "\r\n", "\n"), "\n")
	}
	st.Dirty = opDirty || statusDirty
	st.Remotes = remotes
	st.Root = root
	return st, ""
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
	_, gitDir, _, ok := resolveGitDirs(dir)
	if !ok {
		var err error
		gitDir, err = branchGit(ctx, dir, "rev-parse", "--absolute-git-dir")
		if err != nil || gitDir == "" {
			return false, "git_failed"
		}
	}
	if gitOperationInProgress(gitDir) {
		return true, ""
	}
	out, err := branchGitRaw(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return false, "git_failed"
	}
	return len(out) > 0, ""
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
	root, gitDir, commonDir, ok := resolveGitDirs(dir)
	if !ok {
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
	var code string
	st, code = inspectBranchFast(ctx, root, gitDir, commonDir)
	if code != "" {
		return st, code
	}
	if op == "inspect" {
		return st, ""
	}
	if code := st.checkChange(op, q.branchChange); code != "" {
		return st, code
	}
	var err error
	if op == "switch" {
		_, err = branchGit(ctx, root, "switch", "--no-guess", q.Name)
	} else {
		_, err = branchGit(ctx, root, "switch", "-c", q.Name, q.ExpectedHead)
	}
	if err != nil {
		return st, "git_failed"
	}
	return inspectBranchFast(ctx, root, gitDir, commonDir)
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

type gitInspectKey struct {
	machine string
	pathKey string
}

type gitInspectEntry struct {
	machine   string
	pathKey   string
	rootKey   string
	rawCwd    string
	state     branchState
	fetchedAt time.Time
	client    *http.Client
}

type gitInspectFlight struct {
	done  chan struct{}
	gen   uint64
	state branchState
	code  string
}

type gitInspectCache struct {
	mu       sync.Mutex
	gen      uint64
	entries  map[gitInspectKey]*gitInspectEntry
	inflight map[gitInspectKey]*gitInspectFlight
	freshTTL time.Duration
	staleTTL time.Duration
	nowFn    func() time.Time
}

func (c *gitInspectCache) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

var gitInspectCacheRegistry = struct {
	mu       sync.Mutex
	byServer map[*Server]*gitInspectCache
}{byServer: map[*Server]*gitInspectCache{}}

func gitInspectCacheFor(s *Server) *gitInspectCache {
	gitInspectCacheRegistry.mu.Lock()
	defer gitInspectCacheRegistry.mu.Unlock()
	c := gitInspectCacheRegistry.byServer[s]
	if c == nil {
		c = &gitInspectCache{
			entries:  map[gitInspectKey]*gitInspectEntry{},
			inflight: map[gitInspectKey]*gitInspectFlight{},
			freshTTL: gitInspectFreshTTL,
			staleTTL: gitInspectStaleTTL,
		}
		gitInspectCacheRegistry.byServer[s] = c
	}
	return c
}

func cloneBranchState(st branchState) branchState {
	cp := st
	if st.Branches != nil {
		cp.Branches = slices.Clone(st.Branches)
	}
	if st.Remotes != nil {
		cp.Remotes = maps.Clone(st.Remotes)
	}
	cp.ActiveWorkers = nil
	return cp
}

func gitPathKeysOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return a == b ||
		strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/") ||
		strings.HasPrefix(b, strings.TrimSuffix(a, "/")+"/")
}

func (s *Server) gitInspectCacheKey(machine, cwd string) (gitInspectKey, string) {
	machine = normalizeRoutedMachine(machine)
	home := s.home
	if machine != "" {
		home = ""
		if s.fleet != nil {
			if m, err := s.fleet.machine(machine); err == nil {
				home = m.Home
			}
		}
	}
	pk := projectPathKey(cwd, home, isWindowsPath(cwd) || isWindowsPath(home))
	if pk == "" {
		pk = strings.TrimSpace(cwd)
	}
	return gitInspectKey{machine: machine, pathKey: pk}, home
}

func (s *Server) invalidateProjectGitCache(machine string, paths ...string) {
	if s == nil {
		return
	}
	machine = normalizeRoutedMachine(machine)
	home := s.home
	if machine != "" {
		home = ""
		if s.fleet != nil {
			if m, err := s.fleet.machine(machine); err == nil {
				home = m.Home
			}
		}
	}
	var targets []string
	invalidateAll := len(paths) == 0
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pk := projectPathKey(raw, home, isWindowsPath(raw) || isWindowsPath(home))
		if pk == "" {
			invalidateAll = true
			continue
		}
		targets = append(targets, pk)
	}
	if len(targets) == 0 {
		invalidateAll = true
	}
	matches := func(m, pathKey, rootKey, rawCwd string) bool {
		if m != machine {
			return false
		}
		if invalidateAll {
			return true
		}
		for _, target := range targets {
			if gitPathKeysOverlap(target, pathKey) ||
				(rootKey != "" && gitPathKeysOverlap(target, rootKey)) ||
				(rawCwd != "" && gitPathKeysOverlap(target, rawCwd)) {
				return true
			}
		}
		return false
	}
	c := gitInspectCacheFor(s)
	c.mu.Lock()
	c.gen++
	for k, e := range c.entries {
		if matches(e.machine, e.pathKey, e.rootKey, e.rawCwd) {
			delete(c.entries, k)
		}
	}
	for k := range c.inflight {
		if matches(k.machine, k.pathKey, "", "") {
			delete(c.inflight, k)
		}
	}
	c.mu.Unlock()
}

func (sp *Super) invalidateWorkerGitCache(machine, cwd, wtPath, wtRepo string) {
	if sp == nil || sp.s == nil {
		return
	}
	var paths []string
	for _, p := range []string{cwd, wtPath, wtRepo} {
		if strings.TrimSpace(p) != "" {
			paths = append(paths, p)
		}
	}
	sp.s.invalidateProjectGitCache(machine, paths...)
}

func (s *Server) finishGitInspectFlight(c *gitInspectCache, key gitInspectKey, pCopy Project, home string, client *http.Client, flight *gitInspectFlight) {
	st, code := s.runProjectGit(context.Background(), &pCopy, "inspect", branchChange{})
	rootKey := ""
	if st.Root != "" {
		win := isWindowsPath(st.Root) || isWindowsPath(pCopy.Cwd) || isWindowsPath(home)
		rootKey = projectPathKey(st.Root, home, win)
	}
	stored := cloneBranchState(st)
	c.mu.Lock()
	flight.state = cloneBranchState(st)
	flight.code = code
	if code == "" && c.gen == flight.gen {
		if _, exists := c.entries[key]; !exists && len(c.entries) >= gitInspectMaxCache {
			var oldestKey gitInspectKey
			var oldestAt time.Time
			first := true
			for k, e := range c.entries {
				if first || e.fetchedAt.Before(oldestAt) {
					oldestKey, oldestAt, first = k, e.fetchedAt, false
				}
			}
			if !first {
				delete(c.entries, oldestKey)
			}
		}
		c.entries[key] = &gitInspectEntry{
			machine:   pCopy.Machine,
			pathKey:   key.pathKey,
			rootKey:   rootKey,
			rawCwd:    strings.TrimSpace(pCopy.Cwd),
			state:     stored,
			fetchedAt: c.now(),
			client:    client,
		}
	}
	if c.inflight[key] == flight {
		delete(c.inflight, key)
	}
	close(flight.done)
	c.mu.Unlock()
}

func (s *Server) projectGit(ctx context.Context, p *Project, op string, change branchChange) (branchState, string) {
	machine := normalizeRoutedMachine(p.Machine)
	if op != "inspect" {
		s.invalidateProjectGitCache(machine, p.Cwd)
		st, code := s.runProjectGit(ctx, p, op, change)
		s.invalidateProjectGitCache(machine, p.Cwd, st.Root)
		// Only the Hub owns the worker list. Never forward names supplied by a node.
		st.ActiveWorkers = nil
		st.Root = ""
		return st, code
	}
	if strings.TrimSpace(p.Cwd) == "" {
		st, code := s.runProjectGit(ctx, p, op, change)
		st.ActiveWorkers = nil
		if code == "" {
			st.ActiveWorkers = s.activeWorkspaceWorkers(p, st.Root)
		}
		st.Root = ""
		return st, code
	}
	var client *http.Client
	if machine != "" {
		if s.fleet == nil {
			return branchState{}, "machine_offline"
		}
		var err error
		client, err = s.fleet.Client(machine)
		if err != nil {
			return branchState{}, "machine_offline"
		}
	}
	key, home := s.gitInspectCacheKey(machine, p.Cwd)
	c := gitInspectCacheFor(s)
	pCopy := *p
	pCopy.Machine = machine

	c.mu.Lock()
	entry := c.entries[key]
	if entry != nil && (machine == "" || entry.client == client) {
		age := c.now().Sub(entry.fetchedAt)
		if age < c.freshTTL {
			st := cloneBranchState(entry.state)
			c.mu.Unlock()
			st.ActiveWorkers = s.activeWorkspaceWorkers(p, st.Root)
			st.Root = ""
			return st, ""
		}
		if age < c.staleTTL {
			st := cloneBranchState(entry.state)
			if c.inflight[key] == nil {
				flight := &gitInspectFlight{done: make(chan struct{}), gen: c.gen}
				c.inflight[key] = flight
				go s.finishGitInspectFlight(c, key, pCopy, home, client, flight)
			}
			c.mu.Unlock()
			st.ActiveWorkers = s.activeWorkspaceWorkers(p, st.Root)
			st.Root = ""
			return st, ""
		}
	}
	flight := c.inflight[key]
	if flight == nil {
		flight = &gitInspectFlight{done: make(chan struct{}), gen: c.gen}
		c.inflight[key] = flight
		go s.finishGitInspectFlight(c, key, pCopy, home, client, flight)
	}
	c.mu.Unlock()

	select {
	case <-flight.done:
		if flight.code != "" {
			return branchState{}, flight.code
		}
		st := cloneBranchState(flight.state)
		st.ActiveWorkers = s.activeWorkspaceWorkers(p, st.Root)
		st.Root = ""
		return st, ""
	case <-ctx.Done():
		return branchState{}, "git_failed"
	}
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
