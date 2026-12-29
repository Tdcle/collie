package collie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lihuanyu0w0/collie/docs"
	"github.com/lihuanyu0w0/collie/web"
)

type Server struct {
	github githubState
	// Optional quota source for isolated runtimes. Defaults to the Hub cache.
	dispatchQuota func(string) (MachineQuota, bool)
	// Optional model probe source for isolated runtimes. Defaults to local/remote /api/models.
	dispatchModels func(context.Context, string, string) (*ModelInfo, error)

	modelCacheMu sync.Mutex
	modelCache   map[string]modelMark
	agyProbes    agyProbeState

	engines *EngineManager
	seen    seenPanes // panes you have opened here since they finished
	fleet   *Fleet
	token   string
	home    string
	web     fs.FS
	sup     *Super
	auths   *Auth // hub only: paired devices and computers
	node    bool  // serving the node API inside a tunnel (no auth, no super)

	receipts *sql.DB // durable claims on this hub or node

	port       int      // hub only: listening port, for addresses
	publicURLs []string // hub only: addresses given with -url, shown first

	startMu          sync.Mutex
	agyResuming      sync.Map                    // CLI history IDs being resumed on this node
	started          map[string]time.Time        // pane → when Collie started an agent there
	paneSessions     map[string]paneBoundSession // pane → explicit bound session ID
	panePrompts      map[string]string           // pane → initial prompt for disambiguation
	excludedSessions map[string]bool             // "kind:session" keys excluded from guessing
	observedNames    map[string]string           // pane → last observed agent name

	sseMu     sync.Mutex
	activeSSE atomic.Int64
	sseHub    *stateBroadcaster
	sseTick   time.Duration // optional test override for stateBroadcaster interval

	evalCacheMu sync.Mutex
	evalStorage evalStorageCache
	evalInfra   evalInfraCache
}

func (s *Server) markStarted(pane string) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.started == nil {
		s.started = map[string]time.Time{}
	}
	s.started[pane] = time.Now()
}

func (s *Server) startedAt(pane string) (time.Time, bool) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	t, ok := s.started[pane]
	return t, ok
}

// Agent kinds Collie supports across its structured engines and session views.
// resumeArgs open an agent on an earlier conversation of its own.
func resumeArgs(agent, session string) []string {
	if session == "" {
		return nil
	}
	switch agent {
	case "claude":
		return []string{"--resume", session}
	case "codex":
		return []string{"resume", session}
	case "agy":
		return []string{"--conversation", session}
	}
	return nil
}

var kinds = map[string]string{
	"claude":      "claude",
	"codex":       "codex",
	"antigravity": "agy",
	"agy":         "agy",
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", s.static())
	mux.HandleFunc("GET /dl/latest", s.serveReleaseLatest)
	mux.HandleFunc("GET /dl/{asset}", s.serveReleaseMirror)
	mux.HandleFunc("GET /install.ps1", s.serveInstallPS1)
	mux.HandleFunc("GET /install.sh", s.serveInstallSH)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("POST /api/file/download", s.browserDownload)

	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	api("GET /api/session", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{"ok": true}) })
	api("GET /api/events", s.streamState)
	s.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return s.auth(s.routed(h)) })
	s.superRoutes(mux)
	api("GET /api/super/notebook", s.notebook)
	s.hubRoutes(mux)
	s.githubRoutes(mux)
	return securityHeaders(cors(mux))
}

// machineRoutes are the endpoints about one machine's panes. The hub serves
// them for its own machine and forwards the rest to the right node; a node
// serves them for itself inside the tunnel.
func (s *Server) machineRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/state", wrap(s.getState))
	mux.Handle("GET /api/dirs", wrap(s.listDirs))
	mux.Handle("POST /api/dirs", wrap(s.makeDir))
	mux.Handle("GET /api/file", wrap(s.readFile))
	mux.Handle("POST /api/uploads", wrap(s.upload))
	mux.Handle("GET /api/link-meta", wrap(s.linkMeta))
	mux.Handle("GET /api/titles", wrap(s.getTitles))
	mux.Handle("GET /api/models", wrap(s.listModels))
	mux.Handle("GET /api/quota", wrap(s.nodeQuota))
	mux.Handle("GET /api/search/node", wrap(s.nodeSearch))
	mux.Handle("POST /api/trust", wrap(s.trustFolder))
	mux.Handle("POST /api/update", wrap(s.selfUpdate))
	mux.Handle("GET /api/router-sync", wrap(s.routerSync))
	mux.Handle("POST /api/router-sync", wrap(s.routerSync))
	mux.Handle("POST /api/router-sync/v2", wrap(s.routerSync))
	mux.Handle("POST /api/skills-sync", wrap(s.skillsSync))
	mux.Handle("POST /api/skills-sync/v2", wrap(s.skillsSync))
	mux.Handle("POST /api/exec", wrap(s.nodeExec))
	mux.Handle("GET /api/transcript", wrap(s.getTranscript))
	mux.Handle("POST /api/seen", wrap(s.seenPane))
	mux.Handle("GET /api/host-projects", wrap(s.listHostProjectsNode))
	mux.Handle("GET /api/external", wrap(s.listExternal))
	mux.Handle("GET /api/external/{id}/chat", wrap(s.streamExternal))
	mux.Handle("GET /api/external/{id}/earlier", wrap(s.externalEarlier))
	mux.Handle("GET /api/external/{id}/last", wrap(s.externalLastMessage))
	mux.Handle("POST /api/external/{id}/send", wrap(s.sendExternal))
	mux.Handle("POST /api/external/{id}/interrupt", wrap(s.interruptExternal))
	mux.Handle("GET /api/codex/lock", wrap(s.checkCodexLock))
	mux.Handle("POST /api/codex/send", wrap(s.sendCodexSession))
	mux.Handle("POST /api/codex/interrupt", wrap(s.interruptCodex))
	mux.Handle("POST /api/codex/read", wrap(s.markCodexReadNode))
	mux.Handle("POST /api/external/{id}/reveal", wrap(s.revealExternal))
}

// NodeRoutes is what a node serves to its hub through the tunnel.
func (s *Server) NodeRoutes() http.Handler {
	mux := http.NewServeMux()
	s.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return h })
	mux.HandleFunc("PUT /api/sidebar/sends/{id}", s.sidebarReceipt)
	mux.HandleFunc("GET /api/sidebar/sends/{id}", s.sidebarReceipt)
	s.engineRoutes(mux)
	mux.HandleFunc("POST /api/node/pane-context", s.handleNodePaneContext)
	mux.HandleFunc("POST /node/worktree/create", s.handleNodeWorktreeCreate)
	mux.HandleFunc("POST /node/worktree/remove", s.handleNodeWorktreeRemove)
	mux.HandleFunc("POST /node/worktree/reset", s.handleNodeWorktreeReset)
	mux.HandleFunc("POST /node/git/anchor", s.handleNodeGitAnchor)
	for _, op := range []string{"inspect", "switch", "create"} {
		mux.HandleFunc("POST /node/git/"+op, s.nodeGit(op))
	}
	return mux
}

// ---------------------------------------------------------------- auth

const cookieName = "collie_token"

func ownerIdentity(master bool, d *Device) bool {
	return master || (d != nil && d.Kind == "browser")
}

// Use ServeMux's registered method and pattern, not a path prefix. Any new
// route requires an owner until its node-facing use is explicitly defined.
func (s *Server) machineAllowed(r *http.Request, d *Device) bool {
	switch r.Pattern {
	case "GET /api/super/triggers":
		return r.URL.Query().Get("queued") == "1" && s.activeRouterGrant(d.ID, "router/cli/", r.Header.Get("X-Collie-Router-CLI"))
	case "POST /api/super/report", "GET /api/super/eval", "GET /api/super/list",
		"GET /api/super/ledger/events", "POST /api/super/ledger/rework",
		"GET /api/super/project-memory/search", "GET /api/super/project-memory/show", "GET /api/super/project-memory/proposals":
		// Project memory enforces the attempt binding or review grant in its handlers.
		return true
	case "POST /api/super/tasks/{task}/{decision}":
		return r.PathValue("decision") == "accept" || r.PathValue("decision") == "rework"
	case "POST /api/super/project-memory/{action}":
		switch r.PathValue("action") {
		case "write", "propose", "commit", "approve", "reject", "revert", "restore":
			return true
		}
	case "GET /api/super/ledger/pending", "POST /api/super/ledger/accept-stale", "POST /api/super/spawn", "POST /api/super/reply", "POST /api/super/send", "OPTIONS /api/super/send",
		"PUT /api/super/sends/{id}", "GET /api/super/sends/{id}", "POST /api/super/subscribe",
		"POST /api/super/queue/cancel/{id}", "POST /api/super/stop", "POST /api/super/answer", "GET /api/super/show/{id}",
		"GET /api/super/timers", "POST /api/super/timers", "POST /api/super/timers/{id}/delete", "POST /api/super/exec":
		return s.activeRouterGrant(d.ID, "router/cli/", r.Header.Get("X-Collie-Router-CLI"))
	}
	return false
}

func (s *Server) auth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		master, d := s.identity(r)
		if !master && d == nil {
			w.Header().Set("X-Collie-Auth", "required")
			writeJSON(w, 401, map[string]any{"error": "unauthorized"})
			return
		}
		if !ownerIdentity(master, d) && (d.Kind != "machine" || !s.machineAllowed(r, d)) {
			w.Header().Set("X-Collie-Auth", "forbidden")
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "credential does not permit this operation"})
			return
		}
		if d != nil && r.Method == http.MethodGet {
			life := s.auths.credentialContext(d.Hash)
			if life == nil {
				w.Header().Set("X-Collie-Auth", "revoked")
				writeJSON(w, 401, map[string]string{"error": "unauthorized"})
				return
			}
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(life, cancel)
			defer stop()
			r = r.WithContext(ctx)
		}
		if !s.node {
			// Which web app the hub serves: an open page that sees it change offers to reload.
			w.Header().Set("X-Collie-Web", s.webBuild())
		}
		h.ServeHTTP(w, r)
	})
}

var webBuildOnce struct {
	sync.Once
	v string
}

// webBuild fingerprints the web app's files.
func (s *Server) webBuild() string {
	webBuildOnce.Do(func() {
		h := sha256.New()
		var names []string
		_ = fs.WalkDir(s.web, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".html" || ext == ".js" || ext == ".css" {
				names = append(names, p)
			}
			return nil
		})
		sort.Strings(names)
		for _, p := range names {
			b, _ := fs.ReadFile(s.web, p)
			h.Write([]byte(p))
			h.Write(b)
		}
		webBuildOnce.v = hex.EncodeToString(h.Sum(nil)[:6])
	})
	return webBuildOnce.v
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Token string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	a, b := sha256.Sum256([]byte(strings.TrimSpace(body.Token))), sha256.Sum256([]byte(s.token))
	if subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		time.Sleep(400 * time.Millisecond)
		writeJSON(w, 401, map[string]any{"error": "invalid token"})
		return
	}
	setTokenCookie(w, r, s.token)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- state

type AgentView struct {
	PaneID         string     `json:"pane_id"`
	WorkspaceID    string     `json:"workspace_id"`
	WorkspaceLabel string     `json:"workspace_label"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	Status         string     `json:"status"`
	Cwd            string     `json:"cwd"`
	Title          string     `json:"title"`
	Topic          string     `json:"topic,omitempty"`   // the session's own title
	Session        string     `json:"session,omitempty"` // id to resume it by
	IsAgent        bool       `json:"is_agent"`
	Machine        string     `json:"machine"`
	Run            *[2]string `json:"run,omitempty"` // model, effort Collie started it with
}

type PaneState struct {
	OK          bool                    `json:"ok"`
	Error       string                  `json:"error,omitempty"`
	Agents      []AgentView             `json:"agents"`
	Shells      []AgentView             `json:"shells"`
	Machines    []Machine               `json:"machines"`
	SessionMeta map[string]*SessionMeta `json:"session_meta,omitempty"`
	Projects    []*Project              `json:"projects,omitempty"`
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *Server) allMachines() []Machine {
	if s.fleet == nil {
		return nil
	}
	list := s.fleet.Machines()
	if s.auths == nil {
		return list
	}
	seen := map[string]bool{}
	for _, m := range list {
		seen[m.ID] = true
	}
	for _, d := range s.auths.list() {
		if d.Kind != "machine" || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		list = append(list, Machine{
			ID: d.ID, Name: d.Name, OS: d.OS, Home: d.Home, Online: false,
		})
	}
	return list
}

func (s *Server) state(_ context.Context) PaneState {
	return PaneState{
		OK:          true,
		Agents:      []AgentView{},
		Shells:      []AgentView{},
		Machines:    s.allMachines(),
		SessionMeta: s.sessionMetaSnapshot(),
		Projects:    s.projectsSnapshot(),
	}
}

func (s *Server) getState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.state(r.Context()))
}

type sseClient struct {
	indexWorkers bool
	mu           sync.Mutex
	pendingSuper []byte
	pendingState []byte
	notify       chan struct{}
}

func (c *sseClient) push(event string, data []byte) {
	c.mu.Lock()
	if event == "super" {
		c.pendingSuper = data
	} else {
		c.pendingState = data
	}
	c.mu.Unlock()
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *sseClient) take() (sup, st []byte) {
	c.mu.Lock()
	sup, st = c.pendingSuper, c.pendingState
	c.pendingSuper, c.pendingState = nil, nil
	c.mu.Unlock()
	return sup, st
}

// stateBroadcaster runs a single background sampler while at least one SSE
// client is connected, reusing one agent.list call per tick to build both
// superView and PaneState and serializing each changed payload once.
type stateBroadcaster struct {
	s    *Server
	tick time.Duration

	mu                          sync.Mutex
	clients                     map[*sseClient]bool
	running                     bool
	cancel                      context.CancelFunc
	lastIndex                   []byte
	lastSuper                   []byte
	lastState                   []byte
	fullSnapshot, indexSnapshot superSnapshotCache
}

type superSnapshotCache struct {
	data []byte
	etag string
	at   time.Time
	rev  uint64
}

func (b *stateBroadcaster) snapshotLocked(index bool) *superSnapshotCache {
	if index {
		return &b.indexSnapshot
	}
	return &b.fullSnapshot
}

// The revision is captured before sampling. Never stamp an in-flight
// response with a newer revision or let it replace a newer sample.
func (b *stateBroadcaster) cacheSnapshot(index bool, data []byte, rev uint64, at time.Time) superSnapshotCache {
	snap := superSnapshotCache{data: data, etag: fmt.Sprintf(`"%t-%x"`, index, sha256.Sum256(data)), rev: rev, at: at}
	b.mu.Lock()
	defer b.mu.Unlock()
	dst := b.snapshotLocked(index)
	if b.s.sup.snapshotRev.Load() == rev && !dst.at.After(at) {
		*dst = snap
	}
	return snap
}

func (s *Server) requestSnapshot(r *http.Request) (superSnapshotCache, error) {
	b := s.stateHub()
	index := r.URL.Query().Get("workers") == "index"
	b.mu.Lock()
	cached := *b.snapshotLocked(index)
	b.mu.Unlock()
	rev, at := s.sup.snapshotRev.Load(), time.Now()
	if cached.data != nil && cached.rev == rev && at.Sub(cached.at) <= 2*time.Second {
		return cached, nil
	}
	raw, err := json.Marshal(s.snapshotForRequest(r))
	if err != nil {
		return superSnapshotCache{}, err
	}
	if err = r.Context().Err(); err != nil {
		return superSnapshotCache{}, err
	}
	return b.cacheSnapshot(index, raw, rev, at), nil
}

func (s *Server) stateHub() *stateBroadcaster {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.sseHub == nil {
		tick := s.sseTick
		if tick <= 0 {
			tick = 1 * time.Second
		}
		s.sseHub = &stateBroadcaster{
			s:       s,
			tick:    tick,
			clients: map[*sseClient]bool{},
		}
	}
	return s.sseHub
}

func (b *stateBroadcaster) subscribe() (*sseClient, func()) { return b.subscribeWorkers(false) }

func (b *stateBroadcaster) subscribeWorkers(index bool) (*sseClient, func()) {
	c := &sseClient{indexWorkers: index, notify: make(chan struct{}, 1)}
	b.mu.Lock()
	b.clients[c] = true
	cache := b.lastSuper
	if index {
		cache = b.lastIndex
	}
	if len(cache) > 0 {
		c.push("super", cache)
	}
	if len(b.lastState) > 0 {
		c.push("state", b.lastState)
	}
	if !b.running {
		ctx, cancel := context.WithCancel(context.Background())
		b.running = true
		b.cancel = cancel
		go b.run(ctx)
	}
	b.mu.Unlock()
	return c, func() { b.unsubscribe(c) }
}

func (b *stateBroadcaster) unsubscribe(c *sseClient) {
	b.mu.Lock()
	delete(b.clients, c)
	var cancel context.CancelFunc
	if len(b.clients) == 0 && b.running {
		cancel = b.cancel
		b.running = false
		b.cancel = nil
		b.lastSuper = nil
		b.lastIndex = nil
		b.lastState = nil
	}
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (b *stateBroadcaster) run(ctx context.Context) {
	var supCh chan struct{}
	if b.s.sup != nil {
		c, done := b.s.sup.subscribe()
		defer done()
		supCh = c
	}
	tick := time.NewTicker(b.tick)
	defer tick.Stop()
	for {
		b.sample(ctx)
		select {
		case <-ctx.Done():
			return
		case <-supCh:
		case <-tick.C:
		}
	}
}

func (b *stateBroadcaster) sample(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	sampleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Collie's chat first: it is quick, and a message just sent should
	// show before the slower look across every computer's sessions.
	if b.s.sup != nil {
		rev, at := b.s.sup.snapshotRev.Load(), time.Now()
		live, _ := b.s.sup.liveAgents(sampleCtx)
		view := b.s.superStateWithLive(live)
		b.mu.Lock()
		var full, index bool
		for c := range b.clients {
			if c.indexWorkers {
				index = true
			} else {
				full = true
			}
		}
		if !full {
			b.lastSuper = nil
		}
		if !index {
			b.lastIndex = nil
		}
		b.mu.Unlock()
		if full {
			if raw, err := json.Marshal(view); err == nil {
				if sampleCtx.Err() == nil {
					b.cacheSnapshot(false, raw, rev, at)
				}
				b.broadcast(ctx, "super", raw)
			}
		}
		if index {
			view.indexEndedWorkers()
			if raw, err := json.Marshal(view); err == nil {
				if sampleCtx.Err() == nil {
					b.cacheSnapshot(true, raw, rev, at)
				}
				b.broadcast(ctx, "super-index", raw)
			}
		}
	}
	if b.s.fleet != nil {
		if raw, err := json.Marshal(b.s.state(sampleCtx)); err == nil {
			b.broadcast(ctx, "state", raw)
		}
	}
}

func (b *stateBroadcaster) broadcast(ctx context.Context, event string, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil || !b.running {
		return
	}
	if event == "super-index" {
		if bytes.Equal(b.lastIndex, data) {
			return
		}
		b.lastIndex = data
	} else if event == "super" {
		if bytes.Equal(b.lastSuper, data) {
			return
		}
		b.lastSuper = data
	} else {
		if bytes.Equal(b.lastState, data) {
			return
		}
		b.lastState = data
	}
	for c := range b.clients {
		if event == "super-index" {
			if c.indexWorkers {
				c.push("super", data)
			}
		} else if event != "super" || !c.indexWorkers {
			c.push(event, data)
		}
	}
}

// streamState pushes the fleet state and the super-agent view over one
// SSE connection. Browsers allow ~6 HTTP/1.1 connections per origin, so every
// stream a tab opens counts.
func (s *Server) streamState(w http.ResponseWriter, r *http.Request) {
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	s.activeSSE.Add(1)
	defer s.activeSSE.Add(-1)
	client, unsub := s.stateHub().subscribeWorkers(r.URL.Query().Get("workers") == "index")
	defer unsub()

	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		sup, st := client.take()
		if len(sup) > 0 {
			if sse.send("super", sup) != nil {
				return
			}
		}
		if len(st) > 0 {
			if sse.send("state", st) != nil {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			sse.comment()
		case <-client.notify:
		}
	}
}

// listDirs powers the hierarchical directory tree picker in the launcher.
func (s *Server) listDirs(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("path"))
	if raw == "" {
		raw = "~"
	}
	drives := windowsDrives()
	sep := string(filepath.Separator)
	if raw == "/" && len(drives) > 0 {
		writeJSON(w, 200, map[string]any{
			"path": "/", "display": "/", "parent": "/",
			"home": s.home, "sep": sep, "drives": drives, "dirs": drives,
		})
		return
	}
	dir := s.expand(raw)
	if secretPath(s.home, dir) {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	out := []string{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if e.IsDir() || (e.Type()&os.ModeSymlink != 0 && isDir(filepath.Join(dir, e.Name()))) {
			if !secretPath(s.home, filepath.Join(dir, e.Name())) {
				out = append(out, e.Name())
			}
		}
		if len(out) >= 300 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i]), strings.ToLower(out[j])
		if li != lj {
			return li < lj
		}
		return out[i] < out[j]
	})
	parent := filepath.Dir(dir)
	if isDriveRoot(dir) {
		parent = "/"
	}
	writeJSON(w, 200, map[string]any{
		"path": dir, "display": s.tilde(dir), "parent": parent,
		"home": s.home, "sep": sep, "drives": drives, "dirs": out,
	})
}

// makeDir creates a subdirectory inside parent from the launcher's file tree.
func (s *Server) makeDir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:*?"<>|`) {
		writeJSON(w, 400, map[string]any{"error": "文件夹名称不合法"})
		return
	}
	parentRaw := strings.TrimSpace(body.Parent)
	if parentRaw == "" {
		parentRaw = "~"
	}
	parent := s.expand(parentRaw)
	if secretPath(s.home, filepath.Join(parent, name)) {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	if !isDir(parent) {
		writeJSON(w, 400, map[string]any{"error": "上级目录不存在：" + parent})
		return
	}
	target := filepath.Join(parent, name)
	if err := os.MkdirAll(target, 0o755); err != nil {
		writeJSON(w, 400, map[string]any{"error": "创建文件夹失败：" + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": target, "display": s.tilde(target), "name": name})
}

// ---------------------------------------------------------------- helpers

func (s *Server) expand(p string) string { return expandIn(s.home, p) }

var mirrorAssetRe = regexp.MustCompile(`^(collie-[a-z0-9-]+(?:\.exe)?|checksums\.txt)$`)

// serveReleaseMirror serves locally cached release binaries from ~/.collie/releases/
// so China/intranet nodes can pull updates directly from the Hub at LAN/domestic speed.
func (s *Server) serveReleaseMirror(w http.ResponseWriter, r *http.Request) {
	asset := r.PathValue("asset")
	if !mirrorAssetRe.MatchString(asset) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.home, ".collie", "releases", asset)
	f, err := openBoundFile(p, []string{s.home}, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+asset+`"`)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, asset, info.ModTime(), f)
}

func (s *Server) serveInstallPS1(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(docs.InstallPS1)
}

func (s *Server) serveInstallSH(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(docs.InstallSH)
}

func (s *Server) tilde(p string) string { return tildeIn(s.home, p) }

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// An explicit coding overrides '*'. Identity is acceptable by default,
// but only an explicit identity preference competes with gzip's weight.
func staticEncodings(header string) (preferGzip, identityOK bool) {
	weights := make(map[string]float64)
	for _, part := range strings.Split(strings.ToLower(header), ",") {
		name, params, hasParams := strings.Cut(part, ";")
		q := 1.0
		if hasParams {
			key, value, _ := strings.Cut(params, "=")
			n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if strings.TrimSpace(key) != "q" || err != nil || !(n >= 0 && n <= 1) {
				n = 0
			}
			q = n
		}
		weights[strings.TrimSpace(name)] = q
	}
	wildcard, hasWildcard := weights["*"]
	gz, explicit := weights["gzip"]
	if !explicit {
		gz = wildcard
	}
	raw, explicitRaw := weights["identity"]
	identityOK = raw > 0 || (!explicitRaw && (!hasWildcard || wildcard > 0))
	return gz > 0 && gz >= raw, identityOK
}

func (s *Server) static() http.Handler {
	files := http.FileServerFS(s.web)
	cache := web.NewAssetCache(s.web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		asset := cache.Lookup(p)
		if asset == nil {
			files.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-cache")
		h.Add("Vary", "Accept-Encoding")
		gz, identityOK := staticEncodings(strings.Join(r.Header.Values("Accept-Encoding"), ","))
		// Keep byte ranges on the original representation where possible.
		if identityOK && (r.Header.Get("Range") != "" || filepath.Ext(p) == ".png") {
			gz = false
		}
		rep, encoded := asset.Select(gz)
		if !encoded && !identityOK {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		h.Set("ETag", rep.ETag)
		if encoded {
			h.Set("Content-Encoding", "gzip")
			if r.Header.Get("Range") == "" {
				h.Set("Content-Length", strconv.Itoa(len(rep.Data)))
			}
		}
		http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(rep.Data))
	})
}

// crossSite reports a request made by a page from another origin: another
// hub's web app showing this hub's sessions.
func crossSite(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err != nil || u.Host != r.Host
}

// cors lets another hub's page (the browser shows several hubs in one
// sidebar) call this hub's API. Such calls carry the token themselves. No
// Access-Control-Allow-Credentials: a page asking to send our cookie fails
// the preflight, so allowing any origin hands nothing to a page that doesn't
// already hold a token.
func cors(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if crossSite(r) && strings.HasPrefix(r.URL.Path, "/api/") {
			hd := w.Header()
			hd.Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			hd.Add("Vary", "Origin")
			hd.Set("Access-Control-Expose-Headers", "X-Collie-Web, X-File-Kind, X-File-Size, X-File-Path")
			if r.Method == http.MethodOptions {
				hd.Set("Access-Control-Allow-Methods", "GET, POST")
				hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				hd.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		h.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
		return false
	}
	return true
}

func fail(w http.ResponseWriter, err error) {
	code := 502
	var me *MachineError
	if errors.As(err, &me) {
		code = 409
		if strings.Contains(me.Code, "not_found") {
			code = 404
		}
	}
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

type sseWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func newSSE(w http.ResponseWriter) (*sseWriter, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	f.Flush()
	return &sseWriter{w, f}, true
}

func (s *sseWriter) send(event string, data []byte) error {
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func (s *sseWriter) comment() { fmt.Fprint(s.w, "event: ping\ndata: {}\n\n"); s.f.Flush() }
