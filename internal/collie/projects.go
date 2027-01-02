package collie

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Project represents a pinned workspace directory bound to a specific machine
// and a preferred default agent, grouping its sessions in the sidebar like a
// native desktop IDE/agent app.
type Project struct {
	GitHubRepo   string    `json:"github_repo,omitempty"`
	GitHubRepoID int64     `json:"github_repo_id,omitempty"`
	GitHubRemote string    `json:"github_remote,omitempty"`
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Machine      string    `json:"machine"`            // "" = Hub, or node device ID
	Cwd          string    `json:"cwd"`                // e.g. "~/maso/collie" or "D:\\Paper"
	Roots        []string  `json:"roots,omitempty"`    // optional multi-root paths imported from host app
	Kind         string    `json:"kind"`               // default agent kind: claude | codex | agy
	Model        string    `json:"model,omitempty"`    // optional default model
	Effort       string    `json:"effort,omitempty"`   // optional default effort
	HostApp      string    `json:"host_app,omitempty"` // e.g. "Codex 桌面版" when synced from host
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

var projectStore = struct {
	sync.Mutex
	list      []*Project
	dismissed map[string]bool
	loaded    bool
}{}

func newProjectID() string {
	var b [5]byte
	_, _ = rand.Read(b[:])
	return "prj_" + hex.EncodeToString(b[:])
}

// A binding uses stored task/session identities. Names are hints even when
// only one project currently has that name. An empty Machine denotes the Hub.
type ProjectBindingQuery struct {
	ProjectID, TaskID, Kind, Session, Machine, Cwd, Alias, Remote string
}

type ProjectBinding struct {
	crossMachine bool
	ProjectID    string
	Ambiguous    bool
	Candidates   []string
}

func bindingCandidates(ids []string, exact bool) ProjectBinding {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if exact && len(ids) == 1 {
		return ProjectBinding{ProjectID: ids[0]}
	}
	return ProjectBinding{Ambiguous: len(ids) > 0, Candidates: ids}
}

// projectPathKey operates in the node's path namespace, regardless of the
// Hub's OS. Relative paths and unexpanded homes cannot prove an identity.
func projectPathKey(cwd, home string, windows bool) string {
	if windows {
		cwd = strings.ReplaceAll(stripExtendedPrefix(cwd), `\`, "/")
		home = strings.ReplaceAll(stripExtendedPrefix(home), `\`, "/")
	}
	if cwd == "~" || strings.HasPrefix(cwd, "~/") {
		if home == "" {
			return ""
		}
		if cwd == "~" {
			cwd = home
		} else {
			cwd = strings.TrimSuffix(home, "/") + cwd[1:]
		}
	}
	if windows {
		drive := len(cwd) >= 3 && isAlpha(cwd[0]) && cwd[1:3] == ":/"
		if !drive {
			server, rest, ok := strings.Cut(strings.TrimPrefix(cwd, "//"), "/")
			share, _, _ := strings.Cut(rest, "/")
			if !strings.HasPrefix(cwd, "//") || !ok || server == "" || server == "." || server == ".." || server == "?" || share == "" || share == "." || share == ".." {
				return ""
			}
		}
		return strings.ReplaceAll(windowsPathKey(cwd), `\`, "/")
	}
	if !path.IsAbs(cwd) {
		return ""
	}
	return path.Clean(cwd)
}

func (s *Server) projectMachine(id string) Machine {
	if s.fleet != nil {
		for _, m := range s.fleet.Machines() {
			if m.ID == id {
				return m
			}
		}
	}
	if id == "" {
		return Machine{Home: s.home, OS: runtime.GOOS}
	}
	return Machine{ID: id}
}

func (m Machine) windowsProjectPath(cwd string) bool {
	if m.OS != "" || m.Home != "" {
		return m.isWindows()
	}
	return isWindowsPath(cwd)
}

// A disconnected node may have a pin but no advertised home. Preserve the
// spelling for registration until the path can be resolved on that machine.
func (m Machine) registeredProjectKey(cwd string) string {
	if key := projectPathKey(cwd, m.Home, m.windowsProjectPath(cwd)); key != "" {
		return key
	}
	return cwd
}

// Compare only the unmatched suffix, so a longer machine home does not win
// when two nodes both pin the same home-relative checkout.
func (p *Project) rootDistance(cwd string, m Machine) int {
	win := m.windowsProjectPath(cwd)
	cwd = projectPathKey(cwd, m.Home, win)
	distance := math.MaxInt
	for _, root := range append(slices.Clone(p.Roots), p.Cwd) {
		key := projectPathKey(root, m.Home, win)
		if key != "" && (cwd == key || strings.HasPrefix(cwd, strings.TrimSuffix(key, "/")+"/")) {
			distance = min(distance, len(strings.TrimPrefix(strings.TrimPrefix(cwd, key), "/")))
		}
	}
	return distance
}

func (s *Server) ResolveProjectBinding(q ProjectBindingQuery) (ProjectBinding, error) {
	fleetHint := q.Machine == ""
	if q.Machine == "hub" || q.Machine == "local" {
		q.Machine = ""
	}
	projects := s.snapshotProjects()
	known := make(map[string]*Project, len(projects))
	for _, p := range projects {
		known[p.ID] = p
	}
	if q.ProjectID != "" {
		if known[q.ProjectID] != nil {
			return ProjectBinding{ProjectID: q.ProjectID}, nil
		}
		return ProjectBinding{}, nil
	}
	var bound []string
	if q.TaskID != "" {
		rdb := s.sup.readDB()
		if s.sup == nil || rdb == nil {
			return ProjectBinding{}, errors.New("task bindings unavailable")
		}
		var id string
		err := rdb.QueryRow("SELECT project_id FROM tasks WHERE task_id=?", q.TaskID).Scan(&id)
		if err != nil && err != sql.ErrNoRows {
			return ProjectBinding{}, err
		}
		if known[id] != nil {
			bound = append(bound, id)
		}
	}
	if q.Kind != "" && q.Session != "" {
		m := s.sessionMetaEntry(canonicalSessionKey(q.Kind, q.Machine, q.Session))
		if m != nil {
			if m.Deleted || m.ProjectID == "-" {
				return bindingCandidates(bound, true), nil
			}
			if p := known[m.ProjectID]; p != nil && p.Machine == q.Machine {
				bound = append(bound, p.ID)
			}
		}
	}
	if len(bound) > 0 {
		return bindingCandidates(bound, true), nil
	}
	m := s.projectMachine(q.Machine)
	var matches, hints []string
	nearest := math.MaxInt
	alias := strings.ToLower(strings.TrimSpace(q.Alias))
	for _, p := range projects {
		if (fleetHint || p.Machine == q.Machine) && alias != "" && (strings.Contains(strings.ToLower(p.Name), alias) || strings.Contains(strings.ToLower(baseOfPath(p.Cwd)), alias)) {
			hints = append(hints, p.ID)
		}
		if p.Machine != q.Machine {
			continue
		}
		if n := p.rootDistance(q.Cwd, m); n != math.MaxInt && n <= nearest {
			if n < nearest {
				nearest, matches = n, nil
			}
			matches = append(matches, p.ID)
		}
	}
	if len(matches) > 0 {
		return bindingCandidates(matches, true), nil
	}
	if len(hints) == 0 {
		if fb, ok := resolveFallbackProjectBinding(projects, q); ok {
			return fb, nil
		}
	}
	return bindingCandidates(hints, false), nil
}

func extractRepoSlug(raw string) (owner, repo string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
		if slash := strings.IndexByte(s, '/'); slash >= 0 {
			s = s[slash+1:]
		} else {
			return "", ""
		}
	} else if at := strings.IndexByte(s, '@'); at >= 0 {
		if colon := strings.IndexByte(s[at:], ':'); colon >= 0 {
			s = s[at+colon+1:]
		}
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) >= 2 {
		return strings.ToLower(parts[len(parts)-2]), strings.ToLower(parts[len(parts)-1])
	}
	if len(parts) == 1 && parts[0] != "" {
		return "", strings.ToLower(parts[0])
	}
	return "", ""
}

func readLocalGitOriginRemote(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" || strings.Contains(dir, "://") {
		return ""
	}
	for range 6 {
		cfgPath := filepath.Join(dir, ".git", "config")
		if b, err := os.ReadFile(cfgPath); err == nil {
			inOrigin := false
			for _, line := range strings.Split(string(b), "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "[") {
					inOrigin = strings.EqualFold(trimmed, `[remote "origin"]`)
					continue
				}
				if inOrigin {
					if k, v, ok := strings.Cut(trimmed, "="); ok && strings.EqualFold(strings.TrimSpace(k), "url") {
						return strings.TrimSpace(v)
					}
				}
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir || parent == "" {
			break
		}
		dir = parent
	}
	return ""
}

func tempCheckoutDirName(cwd string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(cwd), `\`, "/")
	if norm == "" || strings.Contains(norm, "://") {
		return ""
	}
	lower := strings.ToLower(norm)
	for _, prefix := range []string{"/tmp/", "/var/tmp/", "/private/tmp/"} {
		if strings.HasPrefix(lower, prefix) {
			rest := strings.TrimPrefix(norm[len(prefix):], "/")
			seg, _, _ := strings.Cut(rest, "/")
			return strings.ToLower(strings.TrimSpace(seg))
		}
	}
	if idx := strings.Index(lower, "/temp/"); idx >= 0 {
		rest := strings.TrimPrefix(norm[idx+len("/temp/"):], "/")
		seg, _, _ := strings.Cut(rest, "/")
		return strings.ToLower(strings.TrimSpace(seg))
	}
	return ""
}

func projectAliases(p *Project) []string {
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if len(s) >= 3 && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	add(p.Name)
	add(baseOfPath(p.Cwd))
	if !strings.HasPrefix(p.ID, "prj_") {
		add(p.ID)
	}
	for _, r := range p.Roots {
		add(baseOfPath(r))
	}
	return out
}

func matchesTempPrefix(tempDir, alias string) bool {
	if tempDir == alias {
		return true
	}
	// Normalize owner/repo to owner-repo for temp dir names like tdcle-collie-p0p1.
	norm := strings.ReplaceAll(alias, "/", "-")
	if tempDir == norm || strings.HasPrefix(tempDir, norm+"-") || strings.HasPrefix(tempDir, norm+"_") {
		return true
	}
	if strings.Contains(tempDir, "-"+norm+"-") || strings.HasSuffix(tempDir, "-"+norm) {
		return true
	}
	if strings.Contains(tempDir, "_"+norm+"_") || strings.HasSuffix(tempDir, "_"+norm) {
		return true
	}
	return false
}

func resolveFallbackProjectBinding(projects []*Project, q ProjectBindingQuery) (ProjectBinding, bool) {
	if len(projects) == 0 || strings.Contains(q.Cwd, "://") {
		return ProjectBinding{}, false
	}
	remote := strings.TrimSpace(q.Remote)
	if remote == "" && q.Machine == "" && q.Cwd != "" {
		remote = readLocalGitOriginRemote(q.Cwd)
	}
	owner, repo := extractRepoSlug(remote)
	tempDir := tempCheckoutDirName(q.Cwd)
	if repo == "" && tempDir == "" {
		return ProjectBinding{}, false
	}
	var sameMachine, anyMachine []string
	for _, p := range projects {
		aliases := projectAliases(p)
		matched := false
		if repo != "" {
			for _, a := range aliases {
				if a == repo || (owner != "" && (a == owner+"/"+repo || a == owner+"-"+repo)) {
					matched = true
					break
				}
			}
		}
		if !matched && tempDir != "" {
			for _, a := range aliases {
				if matchesTempPrefix(tempDir, a) {
					matched = true
					break
				}
			}
		}
		if matched {
			anyMachine = append(anyMachine, p.ID)
			if p.Machine == q.Machine {
				sameMachine = append(sameMachine, p.ID)
			}
		}
	}
	if len(sameMachine) == 1 {
		return ProjectBinding{ProjectID: sameMachine[0]}, true
	}
	if len(sameMachine) == 0 && len(anyMachine) == 1 {
		return ProjectBinding{ProjectID: anyMachine[0]}, true
	}
	return ProjectBinding{}, false
}

func defaultProjectName(cwd string) string {
	s := strings.TrimSpace(cwd)
	s = strings.TrimRight(s, "/\\")
	if s == "" || s == "~" || s == "/" {
		return "主目录"
	}
	if len(s) == 2 && isAlpha(s[0]) && s[1] == ':' {
		return strings.ToUpper(s)
	}
	idx := strings.LastIndexAny(s, "/\\")
	if idx >= 0 && idx+1 < len(s) {
		return s[idx+1:]
	}
	return s
}

func (s *Server) loadProjectsLocked() {
	if projectStore.loaded {
		return
	}
	projectStore.loaded = true
	projectStore.list = []*Project{}
	projectStore.dismissed = map[string]bool{}
	if s.sup == nil || s.sup.db == nil {
		return
	}
	var raw string
	if s.sup.readDB().QueryRow(`SELECT v FROM kv WHERE k='projects'`).Scan(&raw) == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &projectStore.list)
		for _, p := range projectStore.list {
			if p != nil && p.Kind == "gemini" {
				p.Kind, p.Model, p.Effort = "codex", "", ""
			}
		}
		if projectStore.list == nil {
			projectStore.list = []*Project{}
		}
	}
	var rawDis string
	if s.sup.readDB().QueryRow(`SELECT v FROM kv WHERE k='projects_dismissed'`).Scan(&rawDis) == nil && rawDis != "" {
		_ = json.Unmarshal([]byte(rawDis), &projectStore.dismissed)
		if projectStore.dismissed == nil {
			projectStore.dismissed = map[string]bool{}
		}
	}
}

func (s *Server) saveProjectsLocked() error {
	if s.sup == nil || s.sup.db == nil {
		return nil
	}
	projects, err := json.Marshal(projectStore.list)
	if err != nil {
		return err
	}
	// Keep the registry and dismissal keys atomic, including on disk errors.
	query := `INSERT INTO kv(k,v) VALUES('projects',?)`
	args := []any{string(projects)}
	if projectStore.dismissed != nil {
		dismissed, err := json.Marshal(projectStore.dismissed)
		if err != nil {
			return err
		}
		query += `,('projects_dismissed',?)`
		args = append(args, string(dismissed))
	}
	_, err = s.sup.db.Exec(query+` ON CONFLICT(k) DO UPDATE SET v=excluded.v`, args...)
	if err != nil {
		log.Printf("save projects: %v", err)
	}
	return err
}

func (s *Server) projectsSnapshot() []*Project {
	if s.node {
		return nil
	}
	projectStore.Lock()
	defer projectStore.Unlock()
	s.loadProjectsLocked()
	if len(projectStore.list) == 0 {
		return nil
	}
	out := make([]*Project, 0, len(projectStore.list))
	for _, p := range projectStore.list {
		if p == nil {
			continue
		}
		cp := *p
		if len(p.Roots) > 0 {
			cp.Roots = append([]string(nil), p.Roots...)
		}
		out = append(out, &cp)
	}
	return out
}

func (s *Server) listProjects(w http.ResponseWriter, _ *http.Request) {
	list := s.projectsSnapshot()
	if list == nil {
		list = []*Project{}
	}
	writeJSON(w, 200, map[string]any{"projects": list})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CreateOnly bool   `json:"create_only"`
		Name       string `json:"name"`
		Machine    string `json:"machine"`
		Cwd        string `json:"cwd"`
		Kind       string `json:"kind"`
		Model      string `json:"model"`
		Effort     string `json:"effort"`
	}
	if !decode(w, r, &body) {
		return
	}
	cwd := strings.TrimSpace(body.Cwd)
	if cwd == "" {
		writeJSON(w, 400, map[string]any{"error": "请选择项目目录"})
		return
	}
	kind := normSessionKind(body.Kind)
	if kind == "" {
		kind = "claude"
	}
	if _, ok := kinds[kind]; !ok {
		writeJSON(w, 400, map[string]any{"error": "不支持的 Agent 类型"})
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = defaultProjectName(cwd)
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	machine := strings.TrimSpace(body.Machine)
	if machine == "hub" || machine == "local" {
		machine = ""
	}
	now := time.Now()
	m := s.projectMachine(machine)
	cwdKey := m.registeredProjectKey(cwd)

	projectStore.Lock()
	s.loadProjectsLocked()
	index := slices.IndexFunc(projectStore.list, func(p *Project) bool {
		return p != nil && p.Machine == machine && m.registeredProjectKey(p.Cwd) == cwdKey
	})
	var created Project
	if index >= 0 {
		created = *projectStore.list[index]
		if body.CreateOnly {
			projectStore.Unlock()
			writeJSON(w, 200, map[string]any{"ok": true, "project": created})
			return
		}
	} else {
		created = Project{ID: newProjectID(), Machine: machine, CreatedAt: now}
	}
	created.Name, created.Cwd, created.Kind = name, cwd, kind
	created.Model, created.Effort = strings.TrimSpace(body.Model), strings.TrimSpace(body.Effort)
	created.UpdatedAt = now

	before, dismissed := projectStore.list, projectStore.dismissed
	projectStore.list = slices.Clone(before)
	if index >= 0 {
		projectStore.list[index] = &created
	} else {
		projectStore.list = append(projectStore.list, &created)
	}
	projectStore.dismissed = maps.Clone(dismissed)
	delete(projectStore.dismissed, machine+"|"+cwdKey)
	if m.windowsProjectPath(cwd) {
		delete(projectStore.dismissed, machine+"|"+strings.ToLower(cwdKey))
	}
	if err := s.saveProjectsLocked(); err != nil {
		projectStore.list, projectStore.dismissed = before, dismissed
		projectStore.Unlock()
		writeJSON(w, 503, map[string]string{"error": "项目保存失败，请重试", "error_code": "storage_error"})
		return
	}
	result := created
	projectStore.Unlock()

	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "project": result})
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Name    *string `json:"name"`
		Machine *string `json:"machine"`
		Cwd     *string `json:"cwd"`
		Kind    *string `json:"kind"`
		Model   *string `json:"model"`
		Effort  *string `json:"effort"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Kind != nil && kinds[normSessionKind(*body.Kind)] == "" {
		writeJSON(w, 400, map[string]any{"error": "不支持的 Agent 类型"})
		return
	}
	projectStore.Lock()
	s.loadProjectsLocked()
	var updated *Project
	for _, p := range projectStore.list {
		if p == nil || p.ID != id {
			continue
		}
		oldMachine, oldCwd := p.Machine, p.Cwd
		if body.Cwd != nil {
			cwd := strings.TrimSpace(*body.Cwd)
			if cwd == "" {
				projectStore.Unlock()
				writeJSON(w, 400, map[string]any{"error": "项目目录不能为空"})
				return
			}
			p.Cwd = cwd
		}
		if body.Name != nil {
			name := strings.TrimSpace(*body.Name)
			if name == "" {
				name = defaultProjectName(p.Cwd)
			}
			if len([]rune(name)) > 60 {
				name = string([]rune(name)[:60])
			}
			p.Name = name
		}
		if body.Machine != nil {
			m := strings.TrimSpace(*body.Machine)
			if m == "hub" || m == "local" {
				m = ""
			}
			p.Machine = m
		}
		if oldMachine != p.Machine || oldCwd != p.Cwd {
			p.GitHubRepo, p.GitHubRepoID, p.GitHubRemote = "", 0, ""
		}
		if body.Kind != nil {
			p.Kind = normSessionKind(*body.Kind)
		}
		if body.Model != nil {
			p.Model = strings.TrimSpace(*body.Model)
		}
		if body.Effort != nil {
			p.Effort = strings.TrimSpace(*body.Effort)
		}
		p.UpdatedAt = time.Now()
		cp := *p
		updated = &cp
		break
	}
	if updated == nil {
		projectStore.Unlock()
		writeJSON(w, 404, map[string]any{"error": "找不到这个项目"})
		return
	}
	s.saveProjectsLocked()
	projectStore.Unlock()

	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "project": updated})
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	sessionMetaStore := s.sessionStore()
	id := strings.TrimSpace(r.PathValue("id"))
	projectStore.Lock()
	s.loadProjectsLocked()
	next := make([]*Project, 0, len(projectStore.list))
	removed := false
	for _, p := range projectStore.list {
		if p != nil && p.ID == id {
			removed = true
			m := s.projectMachine(p.Machine)
			if projectStore.dismissed == nil {
				projectStore.dismissed = map[string]bool{}
			}
			if k := m.registeredProjectKey(p.Cwd); k != "" {
				projectStore.dismissed[p.Machine+"|"+k] = true
			}
			for _, rt := range p.Roots {
				if k := m.registeredProjectKey(rt); k != "" {
					projectStore.dismissed[p.Machine+"|"+k] = true
				}
			}
			continue
		}
		if p != nil {
			next = append(next, p)
		}
	}
	projectStore.list = next
	if removed {
		s.saveProjectsLocked()
	}
	projectStore.Unlock()
	if !removed {
		writeJSON(w, 404, map[string]any{"error": "找不到这个项目"})
		return
	}

	// Unbind sessions explicitly referencing the deleted project without deleting the sessions.
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	dirtyMeta := false
	for k, m := range sessionMetaStore.byKey {
		if m != nil && m.ProjectID == id {
			m.ProjectID = ""
			m.UpdatedAt = time.Now()
			if m.Title == "" && !m.Archived && !m.Deleted && m.ProjectID == "" {
				delete(sessionMetaStore.byKey, k)
			}
			dirtyMeta = true
		}
	}
	if dirtyMeta {
		s.saveSessionMetaLocked()
	}
	sessionMetaStore.Unlock()

	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) bindPaneProject(paneID, projectID string) {
	sessionMetaStore := s.sessionStore()
	paneID = strings.TrimSpace(paneID)
	projectID = strings.TrimSpace(projectID)
	if paneID == "" || projectID == "" || s.node {
		return
	}
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	sessionMetaStore.upsertMetaKey("p:"+paneID, func(m *SessionMeta) {
		m.ProjectID = projectID
	})
	s.saveSessionMetaLocked()
	sessionMetaStore.Unlock()
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
}

func (s *Server) promotePaneProjectToSession(paneID, kind, machine, session string) {
	sessionMetaStore := s.sessionStore()
	if s.node || paneID == "" || session == "" {
		return
	}
	ckey := canonicalSessionKey(kind, machine, session)
	if ckey == "" {
		return
	}
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	pm := sessionMetaStore.byKey["p:"+paneID]
	if pm != nil && pm.ProjectID != "" {
		cm := sessionMetaStore.byKey[ckey]
		if cm == nil || cm.ProjectID == "" {
			sessionMetaStore.upsertMetaKey(ckey, func(m *SessionMeta) {
				m.ProjectID = pm.ProjectID
			})
			s.saveSessionMetaLocked()
		}
	}
	sessionMetaStore.Unlock()
}

// assignSessionProject explicitly binds a session to a project (or "-" to detach
// it from automatic folder-based project grouping).
func (s *Server) assignSessionProject(w http.ResponseWriter, r *http.Request) {
	sessionMetaStore := s.sessionStore()
	var body struct {
		Key       string `json:"key"`
		PaneID    string `json:"pane_id"`
		ExtID     string `json:"ext_id"`
		HistID    string `json:"hist_id"`
		Kind      string `json:"kind"`
		Machine   string `json:"machine"`
		Session   string `json:"session"`
		ProjectID string `json:"project_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	pid := strings.TrimSpace(body.ProjectID)
	ckey := canonicalSessionKey(body.Kind, body.Machine, body.Session)
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	for _, k := range []string{body.Key, ckey, prefixKey("p:", body.PaneID), prefixKey("x:", body.ExtID), prefixKey("h:", body.HistID)} {
		sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) {
			m.ProjectID = pid
		})
	}
	s.saveSessionMetaLocked()
	sessionMetaStore.Unlock()
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "project_id": pid})
}

func sessionMetaKeyMatchesMachine(k, machine string) bool {
	if machine == "" || k == "" {
		return false
	}
	if strings.HasPrefix(k, "s:") {
		parts := strings.SplitN(k, ":", 4)
		return len(parts) == 4 && parts[2] == machine
	}
	if strings.HasPrefix(k, "p:") || strings.HasPrefix(k, "x:") {
		_, m := split(k[2:])
		return m == machine
	}
	return false
}

// purgeMachineData cascade-deletes all projects, session metadata, external
// session snapshots, history entries, and machine settings bound to a removed
// machine so deleting a computer leaves zero orphaned records behind.
func (s *Server) purgeMachineData(machine string) {
	sessionMetaStore := s.sessionStore()
	machine = strings.TrimSpace(machine)
	if machine == "" {
		return
	}
	if s.fleet != nil {
		s.fleet.purgeMachine(machine)
	}
	s.cliUpdateMgr().deleteMachineCache(machine)

	// 1. Remove projects and dismissed project tombstones for this machine.
	removedProjIDs := map[string]bool{}
	projectStore.Lock()
	s.loadProjectsLocked()
	keptProjs := make([]*Project, 0, len(projectStore.list))
	projChanged := false
	for _, p := range projectStore.list {
		if p == nil {
			continue
		}
		if p.Machine == machine {
			removedProjIDs[p.ID] = true
			projChanged = true
			continue
		}
		keptProjs = append(keptProjs, p)
	}
	projectStore.list = keptProjs
	prefix := machine + "|"
	for k := range projectStore.dismissed {
		if strings.HasPrefix(k, prefix) {
			delete(projectStore.dismissed, k)
			projChanged = true
		}
	}
	if projChanged {
		s.saveProjectsLocked()
	}
	projectStore.Unlock()

	// 2. Remove ended history entries for this machine and collect their IDs.
	removedHistIDs := map[string]bool{}
	history.Lock()
	s.loadHistory()
	keptHist := make([]*Ended, 0, len(history.list))
	histChanged := false
	for _, e := range history.list {
		if e == nil {
			continue
		}
		if e.Machine == machine {
			if e.ID != "" {
				removedHistIDs[e.ID] = true
			}
			histChanged = true
			continue
		}
		keptHist = append(keptHist, e)
	}
	history.list = keptHist
	if histChanged {
		s.saveHistory()
	}
	history.Unlock()

	// 3. Remove session_meta entries belonging to this machine or its deleted projects/history.
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	metaChanged := false
	for k, m := range sessionMetaStore.byKey {
		if sessionMetaKeyMatchesMachine(k, machine) ||
			(strings.HasPrefix(k, "h:") && removedHistIDs[k[2:]]) {
			delete(sessionMetaStore.byKey, k)
			metaChanged = true
			continue
		}
		if m != nil && removedProjIDs[m.ProjectID] {
			m.ProjectID = ""
			m.UpdatedAt = time.Now()
			metaChanged = true
		}
	}
	if metaChanged {
		s.saveSessionMetaLocked()
	}
	sessionMetaStore.Unlock()

	// 4. Clear cached and persisted external session snapshots for this machine.
	remoteExternal.Lock()
	delete(remoteExternal.m, machine)
	remoteExternal.Unlock()
	if s.sup != nil && s.sup.db != nil {
		_, _ = s.sup.db.Exec(`DELETE FROM kv WHERE k=?`, "ext_snapshot:"+machine)
	}
	s.clearExternalSnapshotHash(machine)

	// 5. Clear WorkerMachine references if they pointed to this machine.
	if s.sup != nil {
		s.sup.flushMu.Lock()
		s.sup.mu.Lock()
		settingsChanged := false
		if s.sup.st.Settings.WorkerMachine == machine {
			s.sup.st.Settings.WorkerMachine = ""
			settingsChanged = true
			s.sup.markKVDirtyLocked("settings")
		}
		if settingsChanged || projChanged || histChanged || metaChanged {
			s.sup.wakeSubscribersLocked()
		}
		s.sup.mu.Unlock()
		s.sup.flushMu.Unlock()
	}
}

// snapshotProjects returns value copies of all registered projects for safe
// lock-free inspection by Router prompts, `collie list`, and project matching.
func (s *Server) snapshotProjects() []*Project {
	if s == nil {
		return nil
	}
	projectStore.Lock()
	s.loadProjectsLocked()
	out := make([]*Project, 0, len(projectStore.list))
	for _, p := range projectStore.list {
		if p == nil {
			continue
		}
		cp := *p
		cp.Roots = slices.Clone(p.Roots)
		out = append(out, &cp)
	}
	projectStore.Unlock()
	return out
}

// matchProjectsInText finds pinned projects explicitly mentioned by name (or cwd)
// in a user's message so Collie immediately knows which computer and directory
// hold that project without guessing.
func (s *Server) matchProjectsInText(text string) []*Project {
	return matchProjectsInText(s.snapshotProjects(), text)
}

func matchProjectsInText(all []*Project, text string) []*Project {
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []*Project
	for _, p := range all {
		name := strings.TrimSpace(p.Name)
		cwd := strings.TrimSpace(p.Cwd)
		matched := false
		if name != "" && name != "主目录" && len([]rune(name)) >= 2 && strings.Contains(low, strings.ToLower(name)) {
			matched = true
		} else if len(cwd) >= 4 && cwd != "~" && strings.Contains(low, strings.ToLower(cwd)) {
			matched = true
		}
		if !matched {
			continue
		}
		dedupKey := p.ID
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		out = append(out, p)
	}
	return out
}

// pruneOrphanMachineState cleans up any leftover kv records for machines that
// are no longer in Auth.devices (e.g. deleted by an older Collie version).
func (s *Server) pruneOrphanMachineState() {
	if s.node || s.auths == nil {
		return
	}
	valid := map[string]bool{"": true}
	for _, d := range s.auths.list() {
		if d.Kind == "machine" {
			valid[d.ID] = true
		}
	}
	orphans := map[string]bool{}
	projectStore.Lock()
	s.loadProjectsLocked()
	for _, p := range projectStore.list {
		if p != nil && !valid[p.Machine] {
			orphans[p.Machine] = true
		}
	}
	for k := range projectStore.dismissed {
		if i := strings.IndexByte(k, '|'); i > 0 && !valid[k[:i]] {
			orphans[k[:i]] = true
		}
	}
	projectStore.Unlock()

	if rdb := s.sup.readDB(); rdb != nil {
		rows, err := rdb.Query(`SELECT k FROM kv WHERE k LIKE 'ext_snapshot:%'`)
		if err == nil {
			for rows.Next() {
				var k string
				if rows.Scan(&k) == nil {
					if m := strings.TrimPrefix(k, "ext_snapshot:"); m != "" && !valid[m] {
						orphans[m] = true
					}
				}
			}
			rows.Close()
		}
	}
	for m := range orphans {
		s.purgeMachineData(m)
	}
}
