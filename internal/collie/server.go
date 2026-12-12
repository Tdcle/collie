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
	// Optional quota source for isolated runtimes. Defaults to the Hub cache.
	dispatchQuota func(string) (MachineQuota, bool)

	engines *EngineManager
	seen    seenPanes // panes you have opened here since they finished
	herdr   *Herdr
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

// Agent kinds Collie offers in its launcher, mapped to herdr's --kind values.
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
	case "pi":
		return []string{"--session", session}
	}
	return nil
}

var kinds = map[string]string{
	"claude":      "claude",
	"codex":       "codex",
	"antigravity": "agy",
	"agy":         "agy",
	"pi":          "pi",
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
	mux.Handle("POST /api/agents", wrap(s.launchAgent))
	mux.Handle("POST /api/agents/{target}/prompt", wrap(s.promptAgent))
	mux.Handle("POST /api/panes/{id}/interrupt", wrap(s.interruptPane))
	mux.Handle("GET /api/panes/{id}/chat", wrap(s.streamChat))
	mux.Handle("GET /api/panes/{id}/earlier", wrap(s.paneEarlier))
	mux.Handle("GET /api/panes/{id}/last", wrap(s.lastMessage))
	mux.Handle("GET /api/panes/{id}/ask", wrap(s.paneAsk))
	mux.Handle("POST /api/panes/{id}/text", wrap(s.sendText))
	mux.Handle("POST /api/panes/{id}/keys", wrap(s.sendKeys))
	mux.Handle("POST /api/workspaces/{id}/close", wrap(s.closeWorkspace))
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
	mux.Handle("POST /api/external/{id}/takeover", wrap(s.takeOverExternal))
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
	mux.HandleFunc("PUT /api/node/attempts/{id}/{op}", s.nodeAttempt)
	mux.HandleFunc("GET /api/node/attempts/{id}/{op}", s.nodeAttempt)
	mux.HandleFunc("POST /api/node/pane-context", s.handleNodePaneContext)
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
	case "POST /api/super/report", "GET /api/super/eval", "GET /api/super/list",
		"GET /api/super/ledger/events", "POST /api/super/ledger/rework",
		"GET /api/super/project-memory/search", "GET /api/super/project-memory/show", "GET /api/super/project-memory/proposals":
		// Project memory enforces the attempt binding or review grant in its handlers.
		return true
	case "POST /api/super/tasks/{task}/{decision}":
		return r.PathValue("decision") == "accept" || r.PathValue("decision") == "rework"
	case "POST /api/super/project-memory/{action}":
		switch r.PathValue("action") {
		case "propose", "commit", "approve", "reject", "revert", "restore":
			return true
		}
	case "GET /api/super/ledger/pending", "POST /api/super/spawn", "POST /api/super/reply", "POST /api/super/send", "OPTIONS /api/super/send",
		"PUT /api/super/sends/{id}", "GET /api/super/sends/{id}", "POST /api/super/subscribe",
		"POST /api/super/stop", "POST /api/super/answer", "GET /api/super/show/{id}",
		"GET /api/super/timers", "POST /api/super/timers", "POST /api/super/timers/{id}/delete", "POST /api/super/exec":
		return s.activeRouterGrant(d.ID, "router/cli/", r.Header.Get("X-Collie-Router-CLI"))
	}
	return false
}

func (s *Server) auth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		master, d := s.identity(r)
		if !master && d == nil {
			writeJSON(w, 401, map[string]any{"error": "unauthorized"})
			return
		}
		if !ownerIdentity(master, d) && (d.Kind != "machine" || !s.machineAllowed(r, d)) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "credential does not permit this operation"})
			return
		}
		if d != nil && r.Method == http.MethodGet {
			life := s.auths.credentialContext(d.Hash)
			if life == nil {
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
	list := s.herdr.Machines()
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

func (s *Server) state(ctx context.Context) PaneState {
	return s.stateWithAgents(ctx, nil, false)
}

func (s *Server) stateWithAgents(ctx context.Context, preAgents []Agent, hasPreAgents bool) PaneState {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	machines := s.allMachines()
	ws, err := s.herdr.Workspaces(ctx)
	if err != nil {
		return PaneState{Error: err.Error(), Agents: []AgentView{}, Shells: []AgentView{}, Machines: machines, SessionMeta: s.sessionMetaSnapshot(), Projects: s.projectsSnapshot()}
	}
	panes, err := s.herdr.Panes(ctx)
	if err != nil {
		return PaneState{Error: err.Error(), Agents: []AgentView{}, Shells: []AgentView{}, Machines: machines, SessionMeta: s.sessionMetaSnapshot(), Projects: s.projectsSnapshot()}
	}
	var agents []Agent
	if hasPreAgents {
		agents = preAgents
	} else {
		agents, _ = s.herdr.Agents(ctx)
	}

	labels := map[string]string{}
	order := map[string]int{}
	for _, w := range ws {
		labels[w.ID] = w.Label
		order[w.ID] = w.Number
	}
	names := map[string]string{}
	for _, a := range agents {
		names[a.PaneID] = deref(a.Name)
	}

	st := PaneState{OK: true, Agents: []AgentView{}, Shells: []AgentView{}, Machines: machines, Projects: s.projectsSnapshot()}
	topics := map[string]map[string]paneSession{"": s.titlesFor("", ctx)}
	for _, m := range machines {
		if !m.Local && m.Online {
			topics[m.ID] = s.titlesFor(m.ID, ctx)
		}
	}
	for _, p := range panes {
		cwd := deref(p.ForegroundCwd)
		if cwd == "" {
			cwd = deref(p.Cwd)
		}
		v := AgentView{
			PaneID: p.ID, WorkspaceID: p.WorkspaceID, WorkspaceLabel: labels[p.WorkspaceID],
			Kind: deref(p.Agent), Status: p.AgentStatus, Cwd: cwd, Title: deref(p.Title),
			Name: names[p.ID], IsAgent: p.Agent != nil,
		}
		var local string
		local, v.Machine = split(p.ID)
		if v.IsAgent {
			ps := topics[v.Machine][local]
			v.Topic, v.Session = ps.Title, ps.Session
			if v.Session != "" {
				s.promotePaneProjectToSession(p.ID, v.Kind, v.Machine, v.Session)
			}
			if r, ok := s.herdr.Run(p.ID); ok {
				v.Run = r // started from here
			} else {
				v.Run = ps.Run // started by that machine's own node
			}
		}
		if v.Name == "" {
			v.Name = v.WorkspaceLabel
		}
		if v.IsAgent {
			prevSt := v.Status
			v.Status = s.seen.status(p.ID, v.Status)
			if prevSt == "done" && v.Status == "idle" && v.Kind == "codex" && v.Session != "" {
				go s.markCodexReadOn(context.Background(), v.Machine, v.Session)
			}
		}
		if v.IsAgent && s.waiting(p.ID, v.Status) {
			v.Status = "waiting"
		}
		if v.IsAgent {
			st.Agents = append(st.Agents, v)
		} else {
			v.Status = "shell"
			st.Shells = append(st.Shells, v)
		}
	}
	less := func(list []AgentView) func(i, j int) bool {
		return func(i, j int) bool {
			if list[i].Machine != list[j].Machine {
				return list[i].Machine < list[j].Machine
			}
			if order[list[i].WorkspaceID] != order[list[j].WorkspaceID] {
				return order[list[i].WorkspaceID] < order[list[j].WorkspaceID]
			}
			return list[i].PaneID < list[j].PaneID
		}
	}
	alive := map[string]bool{}
	for _, p := range panes { // shells too: an agent may not show as one yet
		alive[p.ID] = true
	}
	online := map[string]bool{"": true}
	for _, m := range machines {
		online[m.ID] = m.Local || m.Online
	}
	s.herdr.pruneRuns(alive, func(m string) bool { return online[m] })
	sort.SliceStable(st.Agents, less(st.Agents))
	sort.SliceStable(st.Shells, less(st.Shells))
	st.SessionMeta = s.sessionMetaSnapshot()
	return st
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

	mu        sync.Mutex
	clients   map[*sseClient]bool
	running   bool
	cancel    context.CancelFunc
	lastIndex []byte
	lastSuper []byte
	lastState []byte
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

	var agents []Agent
	var evidence agentListEvidence
	var agentErr error
	hasAgents := false
	if b.s.herdr != nil {
		agents, evidence, agentErr = b.s.herdr.AgentsWithEvidence(sampleCtx)
		hasAgents = agentErr == nil
	}
	// Collie's chat first: it is quick, and a message just sent should
	// show before the slower look across every computer's sessions.
	if b.s.sup != nil {
		var live map[string]liveAgent
		if hasAgents {
			live = b.s.sup.liveSnapshotFromList(agents, evidence).live
		}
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
				b.broadcast(ctx, "super", raw)
			}
		}
		if index {
			view.indexEndedWorkers()
			if raw, err := json.Marshal(view); err == nil {
				b.broadcast(ctx, "super-index", raw)
			}
		}
	}
	if b.s.herdr != nil {
		if raw, err := json.Marshal(b.s.stateWithAgents(sampleCtx, agents, hasAgents)); err == nil {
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

// streamState pushes the herdr session state and the super-agent view over one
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

// ---------------------------------------------------------------- actions

func (s *Server) sendText(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text  string `json:"text"`
		Enter bool   `json:"enter"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := r.PathValue("id")
	ctx := r.Context()
	if body.Text != "" {
		if err := s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": id, "text": body.Text}, nil); err != nil {
			fail(w, err)
			return
		}
	}
	if body.Enter {
		if err := s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": id, "keys": []string{"enter"}}, nil); err != nil {
			fail(w, err)
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) sendKeys(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Keys []string `json:"keys"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.Keys) == 0 || len(body.Keys) > 64 {
		writeJSON(w, 400, map[string]any{"error": "keys required"})
		return
	}
	if err := s.herdr.Call(r.Context(), "pane.send_keys", map[string]any{"pane_id": r.PathValue("id"), "keys": body.Keys}, nil); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) promptAgent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeJSON(w, 400, map[string]any{"error": "empty prompt"})
		return
	}
	if err := s.herdr.Prompt(r.Context(), r.PathValue("target"), body.Text); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// interruptPane stops the currently running turn inside a herdr pane without
// closing the workspace or losing conversation history.
func (s *Server) interruptPane(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	var info struct {
		Agent agentDetail `json:"agent"`
	}
	kind, sess := "", ""
	if s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &info) == nil && info.Agent.Agent != nil {
		kind = kinds[*info.Agent.Agent]
	}
	if ps := s.titlesFor("", ctx)[id]; ps.Session != "" {
		sess = ps.Session
	}
	if sess == "" {
		sess = s.herdr.SessionOf(id)
	}

	// Send Esc first (clean TUI turn cancel for Claude Code, Codex TUI, Agy).
	_ = s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": id, "keys": []string{"esc"}}, nil)
	if kind == "codex" && sess != "" {
		// Codex turns also live in the shared app-server daemon.
		_ = s.codexInterrupt(ctx, sess)
	}
	if kind == "" {
		// Plain shell pane: send Ctrl-C.
		_ = s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": id, "keys": []string{"ctrl+c"}}, nil)
	} else {
		time.Sleep(250 * time.Millisecond)
		var check struct {
			Agent agentDetail `json:"agent"`
		}
		if s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &check) == nil && check.Agent.Status == "working" {
			_ = s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": id, "keys": []string{"esc", "ctrl+c"}}, nil)
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// launchAgent opens a fresh herdr workspace in cwd and starts an agent in its
// shell pane, optionally handing it a first task.
func (s *Server) launchAgent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind      string   `json:"kind"`
		Name      string   `json:"name"`
		Cwd       string   `json:"cwd"`
		Prompt    string   `json:"prompt"`
		Label     string   `json:"label"`
		Args      []string `json:"args"`
		Model     string   `json:"model"`      // "" = the agent's own default
		Effort    string   `json:"effort"`     // likewise
		ProjectID string   `json:"project_id"` // optional project binding on Hub
	}
	if !decode(w, r, &body) {
		return
	}
	if !modelNameRe.MatchString(body.Model) || !modelNameRe.MatchString(body.Effort) {
		writeJSON(w, 400, map[string]any{"error": "invalid model or effort"})
		return
	}
	if body.Kind == "shell" {
		s.openShell(w, r, body.Cwd, body.Label)
		return
	}
	kind, ok := kinds[body.Kind]
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "unsupported agent kind"})
		return
	}
	if body.Name == "" {
		body.Name = s.freeName(r.Context(), body.Kind)
	}
	if !nameRe.MatchString(body.Name) || (body.Name == routerName && !s.node) {
		writeJSON(w, 400, map[string]any{"error": "name must be lowercase letters, digits, - or _ (max 32), starting with a letter; 'collie' is reserved"})
		return
	}
	cwd := s.expand(body.Cwd)
	if !isDir(cwd) {
		writeJSON(w, 400, map[string]any{"error": "directory not found: " + cwd})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	label := body.Label
	if label == "" {
		label = body.Name
	}
	extra := append([]string{}, body.Args...)
	if kind == "codex" && len(extra) == 2 && extra[0] == "resume" && s.codexThreadWriterLocked(extra[1]) {
		_ = s.tryClearCodexWriterLock(extra[1])
	}
	args := append(modelArgs(body.Kind, body.Model, body.Effort), extra...)
	paneID, wsID, err := s.startAgent(ctx, "", kind, body.Name, cwd, label, args)
	if paneID != "" {
		s.herdr.RememberRun(paneID, body.Model, body.Effort)
		if sess := resumedSessionArg(body.Kind, extra); sess != "" {
			local, _ := split(paneID)
			s.herdr.RememberSession(local, sess)
		}
		if body.ProjectID != "" {
			s.bindPaneProject(paneID, body.ProjectID)
		}
	}
	if err != nil {
		var he *HerdrError
		if errors.As(err, &he) && he.Code == "agent_not_ready" {
			writeJSON(w, 202, map[string]any{"pane_id": paneID, "workspace_id": wsID, "warning": "agent 启动时停在了一个对话框上，请在页面里处理"})
			return
		}
		writeJSON(w, 502, map[string]any{"error": err.Error(), "pane_id": paneID, "workspace_id": wsID})
		return
	}
	if p := strings.TrimSpace(body.Prompt); p != "" {
		if err := s.waitIdleAndPrompt(ctx, paneID, cwd, p, 25*time.Second); err != nil {
			writeJSON(w, 202, map[string]any{"pane_id": paneID, "workspace_id": wsID, "warning": "已启动，但第一个任务发送失败：" + err.Error()})
			return
		}
	}
	writeJSON(w, 200, map[string]any{"pane_id": paneID, "workspace_id": wsID})
}

// waitIdleAndPrompt waits for a freshly started herdr agent to finish its
// startup banner / MCP initialization (where TUI briefly reports "working")
// and settle into "idle" before submitting its very first prompt.
func (s *Server) waitIdleAndPrompt(ctx context.Context, paneID, cwd, prompt string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		var detail struct {
			Agent agentDetail `json:"agent"`
		}
		if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": paneID}, &detail); err == nil {
			st := detail.Agent.Status
			if st == "blocked" && s.sup != nil && cwd != "" {
				_ = s.sup.answerTrust(ctx, paneID, cwd)
			}
			if st != "" && st != "idle" && st != "done" {
				lastErr = fmt.Errorf("agent still %s during startup", st)
				if time.Now().After(deadline) || ctx.Err() != nil {
					break
				}
				time.Sleep(500 * time.Millisecond)
				continue
			}
		}
		err := s.herdr.Prompt(ctx, paneID, prompt)
		if err == nil {
			return nil
		}
		lastErr = err
		var he *HerdrError
		if !errors.As(err, &he) || (he.Code != "agent_not_ready" && he.Code != "agent_not_found" && he.Code != "agent_blocked") || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	return lastErr
}

func resumedSessionArg(kind string, extra []string) string {
	switch kind {
	case "codex":
		if len(extra) >= 2 && extra[0] == "resume" {
			return strings.TrimSpace(extra[1])
		}
	case "claude":
		for i := 0; i+1 < len(extra); i++ {
			if extra[i] == "-r" || extra[i] == "--resume" {
				return strings.TrimSpace(extra[i+1])
			}
		}
	case "pi":
		return piSessionArg(extra)
	}
	return ""
}

// openShell opens a plain terminal: a herdr workspace in cwd, no agent.
func (s *Server) openShell(w http.ResponseWriter, r *http.Request, dir, label string) {
	cwd := s.expand(dir)
	if !isDir(cwd) {
		writeJSON(w, 400, map[string]any{"error": "directory not found: " + cwd})
		return
	}
	if label == "" {
		label = baseOfPath(cwd)
		if samePath(cwd, s.home) {
			label = "~"
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	wsID, paneID, err := s.herdr.CreateWorkspace(ctx, "", cwd, label)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"pane_id": paneID, "workspace_id": wsID})
}

func ensureNonBlockingAgentArgs(herdrKind string, args []string) []string {
	if herdrKind != "codex" {
		return args
	}
	hasNoDaemon, hasUpdateCfg, hasProxyCfg, hasRemote := false, false, false, false
	for _, a := range args {
		switch {
		case a == "--no-daemon":
			hasNoDaemon = true
		case a == "--remote" || strings.HasPrefix(a, "--remote="):
			hasRemote = true
		case strings.Contains(a, "check_for_update_on_startup"):
			hasUpdateCfg = true
		case strings.Contains(a, "respect_system_proxy"):
			hasProxyCfg = true
		}
	}
	var prefix []string
	if !hasNoDaemon && !hasRemote {
		prefix = append(prefix, "--no-daemon")
	}
	if !hasUpdateCfg {
		prefix = append(prefix, "-c", "check_for_update_on_startup=false")
	}
	if !hasProxyCfg {
		prefix = append(prefix, "-c", "features.respect_system_proxy=true")
	}
	if len(prefix) == 0 {
		return args
	}
	out := make([]string, 0, len(prefix)+len(args))
	out = append(out, prefix...)
	out = append(out, args...)
	return out
}

// startAgent creates a workspace in cwd and starts a herdr agent in its pane.
// An "agent_not_ready" error means the agent is up but sitting on a dialog.
func (s *Server) startAgent(ctx context.Context, machine, herdrKind, name, cwd, label string, args []string) (paneID, wsID string, err error) {
	return s.startAgentWithAnchor(ctx, machine, herdrKind, name, cwd, label, args, nil)
}

func (s *Server) startAgentWithAnchor(ctx context.Context, machine, herdrKind, name, cwd, label string, args []string, worker *startAgentAnchor) (paneID, wsID string, err error) {
	if err := s.agentMissing(machine, herdrKind); err != nil {
		return "", "", err
	}
	args = ensureNonBlockingAgentArgs(herdrKind, args)
	s.trustForStart(ctx, machine, herdrKind, cwd, args)
	wsID, paneID, err = s.herdr.CreateWorkspace(ctx, machine, cwd, label)
	if err != nil {
		return "", "", err
	}
	if worker != nil && worker.onCreated != nil {
		if err := worker.onCreated(paneID, wsID); err != nil {
			return paneID, wsID, err
		}
	}
	// A brand-new shell needs a moment to reach its prompt; retry until herdr
	// accepts the pane or we run out of patience.
	params := map[string]any{"name": name, "kind": herdrKind, "pane_id": paneID, "timeout_ms": 60000}
	if len(args) > 0 {
		params["args"] = args
	}
	nameTakenRetried := false
	var anchor startAgentAnchor
	if worker != nil {
		anchor = *worker
	}
	closeNewShell := func() bool {
		return ctx.Err() == nil && paneID != anchor.paneID && wsID != anchor.wsID && s.closeEmptyLaunchWorkspace(ctx, machine, paneID, wsID)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err = s.herdr.Call(ctx, "agent.start", params, nil)
		var he *HerdrError
		if err != nil && errors.As(err, &he) && he.Code == "agent_name_taken" && !nameTakenRetried {
			nameTakenRetried = true
			rebindPane, rebindWS, rebound, retryStart := s.resolveAgentNameTaken(ctx, machine, herdrKind, name, cwd, paneID, wsID, anchor, he)
			if rebound {
				closeNewShell()
				s.markStarted(rebindPane)
				s.herdr.Remember(rebindPane, name)
				return rebindPane, rebindWS, nil
			}
			if retryStart {
				continue
			}
		}
		if err == nil || !errors.As(err, &he) || launchTimedOut(he) || he.Code == "agent_not_ready" || he.Code == "agent_blocked" ||
			he.Code == "agent_launch_pending" || he.Code == "agent_start_transport_failed" || ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		if rejectedAgentStart(he) && he.Code != "agent_pane_unavailable" {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	var he *HerdrError
	// These IDs still belong to workspace.create. A successful rebind has
	// already returned above, so it can never enter failed-launch cleanup.
	if worker != nil && errors.As(err, &he) && rejectedAgentStart(he) && closeNewShell() {
		return "", "", err
	}
	if err == nil || (errors.As(err, &he) && he.Code == "agent_not_ready") {
		s.markStarted(paneID)
		s.herdr.Remember(paneID, name)
		if sid := explicitSessionArg(herdrKind, args); sid != "" {
			s.rememberPaneSession(paneID, herdrKind, sid)
			if machine != "" {
				go s.syncRemotePaneContext(context.Background(), machine, nodePaneContext{
					PaneID:          paneID,
					Name:            name,
					Kind:            herdrKind,
					Cwd:             cwd,
					ExplicitSession: sid,
					MarkStarted:     true,
				})
			}
		} else if machine != "" {
			go s.syncRemotePaneContext(context.Background(), machine, nodePaneContext{
				PaneID:          paneID,
				Name:            name,
				Kind:            herdrKind,
				Cwd:             cwd,
				MarkStarted:     true,
				ExcludeSessions: s.collectRemoteExcludeSessions(machine),
			})
		}
	}
	return paneID, wsID, err
}

func (s *Server) closeWorkspace(w http.ResponseWriter, r *http.Request) {
	if err := s.herdr.Call(r.Context(), "workspace.close", map[string]any{"workspace_id": r.PathValue("id")}, nil); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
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
			out = append(out, e.Name())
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
	if !isFile(p) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+asset+`"`)
	http.ServeFile(w, r, p)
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
	var he *HerdrError
	if errors.As(err, &he) {
		code = 409
		if strings.Contains(he.Code, "not_found") {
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
