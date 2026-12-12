package collie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// A Machine is one computer whose herdr Collie can drive: the hub's own
// machine, or a computer whose node has dialed in (see node.go).
type Machine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	OS   string `json:"os,omitempty"`
	// Version of collie it runs; "" for nodes from before v0.2.5.
	Version string `json:"version,omitempty"`
	// Agents it has installed (herdr kinds); nil when not known.
	Agents []string  `json:"agents"`
	Home   string    `json:"home,omitempty"`
	Bin    string    `json:"-"`
	Local  bool      `json:"local"`
	Online bool      `json:"online"`
	Since  time.Time `json:"since,omitempty"`

	EngineCaps      []string `json:"engine_caps,omitempty"`
	attemptReceipts bool
	sendReceipts    bool // advertised by the node for this tunnel
	conn            *herdrConn
	client          *http.Client // remote only: the node's own API, through the tunnel
	ip              string       // remote only: where it connects from
	ui              string       // remote only: its local web UI (http://127.0.0.1:port), if any
	close           func()
}

// Herdr is the herdr API across every connected machine. It speaks herdr's
// own protocol, so callers never care where a pane lives:
//
//   - IDs on remote machines carry a suffix: pane "w1:p1" on machine "mac"
//     is "w1:p1@mac". IDs on the hub's own machine stay bare.
//   - Calls that name a pane, workspace or agent go to that machine, with the
//     suffix removed; IDs in the result get the suffix added back.
//   - List calls fan out to every machine and merge.
//   - workspace.create takes an extra "_machine" parameter.
type Herdr struct {
	mu             sync.RWMutex
	local          *Machine
	remote         map[string]*Machine
	winConnections tunnelHistory     // protected by mu
	names          map[string]string // agent name → its pane id, suffixed on remote machines
	onChange       func()

	// named remembers the names Collie gave the agents it started. herdr 0.8
	// drops an agent's name once the launch is confirmed; newer versions keep
	// it, and their answer wins.
	named     map[string]string // pane id → name
	saveNames func(map[string]string)

	// runs: the model and effort Collie started an agent with ("" = the
	// agent's own default), by pane id. What it runs now may differ if the
	// human switched models inside the agent.
	runs     map[string][2]string
	saveRuns func(map[string][2]string)

	// sessions: the agent session ID Collie resumed or started in a pane,
	// used when herdr omits agent_session (e.g. on Windows ConPTY).
	sessions map[string]string
	// forked: when a read-only Codex TUI pane forks into a new thread ID,
	// herdr keeps reporting the original launch session ID; map pane -> forked ID.
	forked map[string]string
	asks   map[string]askCheck // pane → recent look at an "idle" screen
}

func newHerdr(socket, hostname, home string) *Herdr {
	return &Herdr{
		local:    &Machine{ID: "", Name: hostname, Home: home, Local: true, conn: &herdrConn{dial: unixDialer(socket)}},
		remote:   map[string]*Machine{},
		names:    map[string]string{},
		named:    map[string]string{},
		runs:     map[string][2]string{},
		sessions: map[string]string{},
		forked:   map[string]string{},
		asks:     map[string]askCheck{},
	}
}

type askCheck struct {
	at   time.Time
	asks bool
}

// idleButAsking corrects herdr's "idle" for a pane whose screen shows a
// question (herdr 0.8 misses some dialogs, like claude's folder trust).
func (h *Herdr) idleButAsking(ctx context.Context, pane string) bool {
	h.mu.RLock()
	c, ok := h.asks[pane]
	h.mu.RUnlock()
	if ok && time.Since(c.at) < 3*time.Second {
		return c.asks
	}
	asks := h.ScreenAsks(ctx, pane)
	h.mu.Lock()
	h.asks[pane] = askCheck{time.Now(), asks}
	h.mu.Unlock()
	return asks
}

// fixStatus rewrites agent_status "idle" to "blocked" where the screen asks.
func (h *Herdr) fixStatus(ctx context.Context, item map[string]any) bool {
	pane, _ := item["pane_id"].(string)
	if st, _ := item["agent_status"].(string); st != "idle" || pane == "" || item["agent"] == nil {
		return false
	}
	if h.idleButAsking(ctx, pane) {
		item["agent_status"] = "blocked"
		return true
	}
	return false
}

// LoadNames restores remembered agent names and sets how to persist them.
func (h *Herdr) LoadNames(m map[string]string, save func(map[string]string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range m {
		h.named[k] = v
	}
	h.saveNames = save
}

// Remember records the name of an agent Collie started in pane.
func (h *Herdr) Remember(pane, name string) {
	if pane == "" || name == "" {
		return
	}
	h.mu.Lock()
	h.named[pane] = name
	h.names[name] = pane
	save, cp := h.snapshotNamesLocked()
	h.mu.Unlock()
	if save != nil {
		save(cp)
	}
}

// LoadRuns restores the recorded launch models and sets how to persist them.
func (h *Herdr) LoadRuns(m map[string][2]string, save func(map[string][2]string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range m {
		h.runs[k] = v
	}
	h.saveRuns = save
}

// RememberRun records what model and effort an agent in pane was started with.
func (h *Herdr) RememberRun(pane, model, effort string) {
	if pane == "" {
		return
	}
	h.mu.Lock()
	h.runs[pane] = [2]string{model, effort}
	save, cp := h.snapshotRunsLocked()
	h.mu.Unlock()
	if save != nil {
		save(cp)
	}
}

// Run returns what RememberRun recorded for pane.
func (h *Herdr) Run(pane string) (*[2]string, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.runs[pane]
	if !ok {
		return nil, false
	}
	return &r, true
}

// RememberSession records the resumed session ID for pane.
func (h *Herdr) RememberSession(pane, session string) {
	if pane == "" || session == "" {
		return
	}
	h.mu.Lock()
	h.sessions[pane] = session
	h.mu.Unlock()
}

// SessionOf returns the recorded session ID for pane, if any.
func (h *Herdr) SessionOf(pane string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[pane]
}

// RememberFork records a forked session ID for a pane whose TUI forked in-place.
func (h *Herdr) RememberFork(pane, session string) {
	if pane == "" || session == "" {
		return
	}
	h.mu.Lock()
	h.forked[pane] = session
	h.mu.Unlock()
}

// Forked returns the forked session ID recorded for pane, if any.
func (h *Herdr) Forked(pane string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.forked[pane]
}

// pruneRuns forgets panes that are gone (herdr reuses pane ids), on the
// machines it has a full list from.
func (h *Herdr) pruneRuns(alive map[string]bool, listed func(machine string) bool) {
	h.mu.Lock()
	n := len(h.runs)
	for p := range h.runs {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(h.runs, p)
		}
	}
	for p := range h.sessions {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(h.sessions, p)
		}
	}
	for p := range h.forked {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(h.forked, p)
		}
	}
	var save func(map[string][2]string)
	var cp map[string][2]string
	if len(h.runs) != n {
		save, cp = h.snapshotRunsLocked()
	}
	h.mu.Unlock()
	if save != nil {
		save(cp)
	}
}

func (h *Herdr) snapshotRunsLocked() (func(map[string][2]string), map[string][2]string) {
	if h.saveRuns == nil {
		return nil, nil
	}
	cp := make(map[string][2]string, len(h.runs))
	for k, v := range h.runs {
		cp[k] = v
	}
	return h.saveRuns, cp
}

func (h *Herdr) snapshotNamesLocked() (func(map[string]string), map[string]string) {
	if h.saveNames == nil {
		return nil, nil
	}
	cp := make(map[string]string, len(h.named))
	for k, v := range h.named {
		cp[k] = v
	}
	return h.saveNames, cp
}

// split turns "w1:p1@mac" into ("w1:p1", "mac").
func split(id string) (local, machine string) {
	if i := strings.LastIndexByte(id, '@'); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

func join(id, machine string) string {
	if machine == "" || id == "" {
		return id
	}
	return id + "@" + machine
}

func cloneMachine(m *Machine) Machine {
	cp := *m
	cp.EngineCaps = append([]string(nil), m.EngineCaps...)
	if m.Agents != nil {
		cp.Agents = append([]string(nil), m.Agents...)
	}
	return cp
}

func (h *Herdr) machine(id string) (*Machine, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if id == "" {
		cp := cloneMachine(h.local)
		return &cp, nil
	}
	m := h.remote[id]
	if m == nil || !m.Online {
		return nil, &HerdrError{Code: "machine_offline", Message: fmt.Sprintf("machine %q is not connected", id)}
	}
	cp := cloneMachine(m)
	return &cp, nil
}

// Machines lists the hub's machine first, then the others by name.
func (h *Herdr) Machines() []Machine {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := []Machine{cloneMachine(h.local)}
	out[0].Agents = localAgents(h.local.Home, false)
	var rs []Machine
	for _, m := range h.remote {
		rs = append(rs, cloneMachine(m))
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	return append(out, rs...)
}

// Nodes advertise GOOS/GOARCH on the tunnel. Older machine records can
// contain a short OS label or only a home directory.
func (m *Machine) isWindows() bool {
	osName, _, _ := strings.Cut(strings.TrimSpace(m.OS), "/")
	if osName == "" {
		return isWindowsPath(m.Home)
	}
	return strings.EqualFold(osName, "win") || strings.EqualFold(osName, "windows")
}

func (h *Herdr) attach(m *Machine) {
	h.mu.Lock()
	if m.isWindows() {
		h.winConnections.record(time.Now(), h.remote[m.ID] != nil)
	}
	if old := h.remote[m.ID]; old != nil && old.close != nil {
		old.close()
	}
	h.remote[m.ID] = m
	cb := h.onChange
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (h *Herdr) RenameMachine(id, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	h.mu.Lock()
	if id == "" || id == "hub" {
		h.local.Name = name
	} else if m := h.remote[id]; m != nil {
		m.Name = name
	}
	cb := h.onChange
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (h *Herdr) detach(id string, m *Machine) {
	h.mu.Lock()
	if cur := h.remote[id]; cur == m || m == nil {
		if cur != nil {
			cur.Online = false
			if cur.close != nil && m == nil {
				cur.close()
			}
		}
		if m == nil {
			delete(h.remote, id)
		}
	}
	cb := h.onChange
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (h *Herdr) purgeMachine(id string) {
	if id == "" {
		return
	}
	h.mu.Lock()
	if cur := h.remote[id]; cur != nil {
		cur.Online = false
		if cur.close != nil {
			cur.close()
		}
		delete(h.remote, id)
	}
	runsChanged := false
	for p := range h.runs {
		if _, m := split(p); m == id {
			delete(h.runs, p)
			runsChanged = true
		}
	}
	namesChanged := false
	for p, n := range h.named {
		if _, m := split(p); m == id {
			delete(h.named, p)
			if h.names[n] == p {
				delete(h.names, n)
			}
			namesChanged = true
		}
	}
	for p := range h.sessions {
		if _, m := split(p); m == id {
			delete(h.sessions, p)
		}
	}
	for p := range h.forked {
		if _, m := split(p); m == id {
			delete(h.forked, p)
		}
	}
	for p := range h.asks {
		if _, m := split(p); m == id {
			delete(h.asks, p)
		}
	}
	var saveRuns func(map[string][2]string)
	var runsCP map[string][2]string
	if runsChanged {
		saveRuns, runsCP = h.snapshotRunsLocked()
	}
	var saveNames func(map[string]string)
	var namesCP map[string]string
	if namesChanged {
		saveNames, namesCP = h.snapshotNamesLocked()
	}
	cb := h.onChange
	h.mu.Unlock()
	if saveRuns != nil {
		saveRuns(runsCP)
	}
	if saveNames != nil {
		saveNames(namesCP)
	}
	if cb != nil {
		cb()
	}
}

// Client returns the HTTP client for a remote machine's node API.
func (h *Herdr) Client(machine string) (*http.Client, error) {
	m, err := h.machine(machine)
	if err != nil {
		return nil, err
	}
	if m.client == nil {
		return nil, fmt.Errorf("machine %q has no node API", machine)
	}
	return m.client, nil
}

var routeKeys = []string{"pane_id", "workspace_id", "tab_id", "target"}

// Call routes one herdr request and decodes its result into out.
func (h *Herdr) Call(ctx context.Context, method string, params any, out any) error {
	raw, err := h.call(ctx, method, params)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (h *Herdr) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case "workspace.list", "pane.list", "agent.list":
		return h.fanOut(ctx, method, nil)
	}
	p := map[string]any{}
	if params != nil {
		b, _ := json.Marshal(params)
		json.Unmarshal(b, &p)
	}
	target, found := "", false
	if v, ok := p["_machine"].(string); ok {
		target, found = v, true
		delete(p, "_machine")
	}
	for _, k := range routeKeys {
		v, ok := p[k].(string)
		if !ok || v == "" {
			continue
		}
		if k == "target" && !strings.Contains(v, ":") {
			// An agent name. Older herdr (0.8) only resolves pane ids, and
			// the name may live on another machine: resolve it here.
			if pane := h.paneOfName(ctx, v); pane != "" {
				v = pane
			}
		}
		id, m := split(v)
		if found && m != target {
			return nil, &HerdrError{Code: "cross_machine", Message: "ids from different machines in one call"}
		}
		target, found = m, true
		p[k] = id
	}
	mc, err := h.machine(target)
	if err != nil {
		return nil, &herdrUnsent{err}
	}
	raw, err := mc.conn.call(ctx, method, p)
	if err != nil {
		return raw, err
	}
	if method == "pane.send_keys" || method == "pane.send_text" {
		if pid, _ := p["pane_id"].(string); pid != "" {
			full := pid
			if target != "" {
				full = join(pid, target)
			}
			h.mu.Lock()
			delete(h.asks, full)
			h.mu.Unlock()
		}
	}
	if target != "" {
		raw = suffixIDs(raw, target)
	}
	if method == "agent.get" || method == "pane.get" {
		key := map[string]string{"agent.get": "agent", "pane.get": "pane"}[method]
		var body map[string]map[string]any
		if json.Unmarshal(raw, &body) == nil && body[key] != nil {
			changed := h.fixStatus(ctx, body[key])
			if pane, _ := body[key]["pane_id"].(string); body[key]["name"] == nil && h.namedFor(pane) != "" {
				body[key]["name"], changed = h.namedFor(pane), true
			}
			if changed {
				raw, _ = json.Marshal(body)
			}
		}
	}
	return raw, nil
}

func (h *Herdr) namedFor(pane string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.named[pane]
}

func (h *Herdr) paneOfName(ctx context.Context, name string) string {
	h.mu.RLock()
	p, ok := h.names[name]
	h.mu.RUnlock()
	if ok {
		return p
	}
	h.Agents(ctx) // refreshes the name index
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.names[name]
}

// agentListEvidence preserves the source of names and the machines that
// actually answered this particular poll, before lists and caches are merged.
type agentListEvidence struct {
	answered map[string]bool
	inferred map[string]bool // pane name supplied by the launch cache
}

// fanOut runs a list call on every online machine and merges the results.
// The hub's machine failing is reported only when nothing else answered.
func (h *Herdr) fanOut(ctx context.Context, method string, evidence *agentListEvidence) (json.RawMessage, error) {
	key := map[string]string{"workspace.list": "workspaces", "pane.list": "panes", "agent.list": "agents"}[method]
	ms := h.Machines()
	type res struct {
		id    string
		items []json.RawMessage
		err   error
	}
	ch := make(chan res, len(ms))
	n := 0
	for _, m := range ms {
		if !m.Local && !m.Online {
			continue
		}
		n++
		go func(m Machine) {
			mc, err := h.machine(m.ID)
			if err != nil {
				ch <- res{id: m.ID, err: err}
				return
			}
			raw, err := mc.conn.call(ctx, method, nil)
			if err != nil {
				ch <- res{id: m.ID, err: err}
				return
			}
			if m.ID != "" {
				raw = suffixIDs(raw, m.ID)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				ch <- res{id: m.ID, err: err}
				return
			}
			var items []json.RawMessage
			if err := json.Unmarshal(body[key], &items); err != nil || items == nil {
				ch <- res{id: m.ID, err: fmt.Errorf("%s response missing valid %s array", method, key)}
				return
			}
			ch <- res{id: m.ID, items: items}
		}(m)
	}
	merged := []json.RawMessage{}
	var localErr error
	ok := 0
	byMachine := map[string][]json.RawMessage{}
	for i := 0; i < n; i++ {
		r := <-ch
		if r.err != nil {
			if r.id == "" {
				localErr = r.err
			}
			continue
		}
		ok++
		if evidence != nil {
			evidence.answered[r.id] = true
		}
		byMachine[r.id] = r.items
	}
	h.mu.Lock()
	h.local.Online = localErr == nil
	h.mu.Unlock()
	if ok == 0 && localErr != nil {
		return nil, localErr
	}
	for _, m := range ms { // stable order: hub machine first
		merged = append(merged, byMachine[m.ID]...)
	}
	if method == "agent.list" || method == "pane.list" {
		for i, it := range merged {
			var a map[string]any
			if json.Unmarshal(it, &a) == nil && h.fixStatus(ctx, a) {
				merged[i], _ = json.Marshal(a)
			}
		}
	}
	if method == "agent.list" {
		h.mu.Lock()
		if h.names == nil {
			h.names = map[string]string{}
		}
		for name, pane := range h.names {
			if _, answered := byMachine[machineOf(pane)]; answered {
				delete(h.names, name)
			}
		}
		for i, it := range merged {
			var a map[string]any
			if json.Unmarshal(it, &a) != nil {
				continue
			}
			pane, _ := a["pane_id"].(string)
			name, _ := a["name"].(string)
			if name == "" && h.named[pane] != "" {
				if evidence != nil {
					evidence.inferred[pane] = true
				}
				name = h.named[pane]
				a["name"] = name
				merged[i], _ = json.Marshal(a)
			}
			if name != "" && pane != "" {
				h.names[name] = pane
			}
		}
		h.mu.Unlock()
	}
	if method == "pane.list" {
		// Forget names of panes that are gone, on machines that answered.
		live := map[string]bool{}
		for _, it := range merged {
			var p struct {
				ID string `json:"pane_id"`
			}
			if json.Unmarshal(it, &p) == nil {
				live[p.ID] = true
			}
		}
		h.mu.Lock()
		changed := false
		for pane := range h.named {
			if _, ok := byMachine[machineOf(pane)]; ok && !live[pane] {
				delete(h.named, pane)
				changed = true
			}
		}
		var saveNames func(map[string]string)
		var namesCP map[string]string
		if changed {
			saveNames, namesCP = h.snapshotNamesLocked()
		}
		h.mu.Unlock()
		if saveNames != nil {
			saveNames(namesCP)
		}
	}
	return json.Marshal(map[string]any{key: merged})
}

func machineOf(id string) string { _, m := split(id); return m }

// suffixIDs appends "@machine" to every id-like string in a herdr result.
func suffixIDs(raw json.RawMessage, machine string) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if s, ok := val.(string); ok && s != "" && (k == "pane_id" || k == "workspace_id" || k == "tab_id") {
					t[k] = join(s, machine)
				} else {
					t[k] = walk(val)
				}
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		}
		return x
	}
	b, _ := json.Marshal(walk(v))
	return b
}

// AgentsWithEvidence fetches agent.list across all connected machines once,
// returning both the decoded agents and the per-machine evidence map.
func (h *Herdr) AgentsWithEvidence(ctx context.Context) ([]Agent, agentListEvidence, error) {
	evidence := agentListEvidence{answered: map[string]bool{}, inferred: map[string]bool{}}
	raw, err := h.fanOut(ctx, "agent.list", &evidence)
	if err != nil {
		return nil, evidence, err
	}
	var list struct {
		Agents []Agent `json:"agents"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, evidence, err
	}
	return list.Agents, evidence, nil
}

// streamDialer opens a fresh multiplexed stream for one purpose on a node.
func streamDialer(open func() (net.Conn, error), kind string) func(ctx context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, err := open()
		if err != nil {
			return nil, err
		}
		dl := time.Now().Add(5 * time.Second)
		if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
			dl = ctxDL
		}
		_ = c.SetWriteDeadline(dl)
		stop := context.AfterFunc(ctx, func() {
			_ = c.SetWriteDeadline(time.Now())
		})
		_, err = c.Write([]byte(kind + "\n"))
		if !stop() {
			c.Close()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		if err != nil {
			c.Close()
			return nil, err
		}
		_ = c.SetWriteDeadline(time.Time{})
		return c, nil
	}
}

func codexScreenLocked(screen string) bool {
	return strings.Contains(screen, "This conversation is open in another app")
}

func codexHerdrHookReview(screen string) bool {
	return strings.Contains(screen, "herdr-agent-state") &&
		(strings.Contains(screen, "t trust") || strings.Contains(screen, "hook needs review before it can run"))
}

func codexDismissibleOverlay(screen string) bool {
	low := strings.ToLower(screen)
	return strings.Contains(low, "space/enter toggle") && strings.Contains(low, "esc back") ||
		strings.Contains(low, "enter details") && strings.Contains(low, "esc close")
}

// unlockCodexPane clears Codex TUI's "This conversation is open in another app"
// banner and auto-trusts/dismisses herdr's own SessionStart hook review overlay
// before submitting a prompt. It presses 'r' (retry) in case the desktop app
// already switched away, without ever pressing 'f' (fork), and rejects sending
// if a genuine user approval dialog is currently open on screen.
func (h *Herdr) unlockCodexPane(ctx context.Context, pane string) error {
	vis, err := h.Read(ctx, pane, "visible", "text", 0)
	if err != nil {
		return nil
	}
	if codexHerdrHookReview(vis.Text) {
		_ = h.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"t"}}, nil)
		time.Sleep(280 * time.Millisecond)
		vis, _ = h.Read(ctx, pane, "visible", "text", 0)
	}
	for i := 0; i < 4 && codexDismissibleOverlay(vis.Text); i++ {
		_ = h.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"esc"}}, nil)
		time.Sleep(220 * time.Millisecond)
		vis, _ = h.Read(ctx, pane, "visible", "text", 0)
	}
	if codexScreenLocked(vis.Text) {
		_ = h.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"r"}}, nil)
		cleared := false
		for i := 0; i < 6; i++ {
			time.Sleep(350 * time.Millisecond)
			if v, e := h.Read(ctx, pane, "visible", "text", 0); e == nil {
				vis = v
				if !codexScreenLocked(v.Text) {
					cleared = true
					break
				}
			}
		}
		if !cleared {
			return errors.New("这个对话正被电脑上的 Codex 桌面端窗口打开占用，请先在桌面端切到别的对话再发，以继续在同一个会话中对话")
		}
	}
	if screenAsks(vis.Text) {
		return &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}
	}
	return nil
}

// Prompt submits text to an agent. herdr 0.8 refuses agent.prompt while it
// still marks the agent launch_pending, which can stick for good; once herdr
// reports the agent idle the terminal is ready, so paste into the pane and
// press enter instead. Also checks before sending whether Codex TUI is sitting
// on a read-only lock banner, because herdr 0.9+ reports idle/interactive_ready
// even when Codex TUI rejects keystrokes as read-only.
func (h *Herdr) Prompt(ctx context.Context, target, text string) error {
	return h.prompt(ctx, target, text, true)
}

func (h *Herdr) prompt(ctx context.Context, target, text string, retryLocked bool) error {
	pane := target
	if !strings.Contains(pane, ":") {
		pane = h.paneOfName(ctx, target)
	}
	if pane != "" {
		if err := h.unlockCodexPane(ctx, pane); err != nil {
			return err
		}
	}
	err := h.Call(ctx, "agent.prompt", map[string]any{"target": target, "text": text}, nil)
	if err == nil {
		// Double-check that Codex TUI didn't reject the submission with a read-only banner.
		if pane != "" {
			time.Sleep(180 * time.Millisecond)
			if vis, e := h.Read(ctx, pane, "visible", "text", 0); e == nil && codexScreenLocked(vis.Text) {
				if !retryLocked {
					return errors.New("提交后终端显示只读提示，无法确认会话是否收下消息")
				}
				if uerr := h.unlockCodexPane(ctx, pane); uerr != nil {
					return uerr
				}
				return h.Call(ctx, "agent.prompt", map[string]any{"target": target, "text": text}, nil)
			}
		}
		return nil
	}
	var he *HerdrError
	if !errors.As(err, &he) || (he.Code != "agent_not_found" && he.Code != "agent_not_ready" && he.Code != "agent_blocked") {
		return err
	}
	if pane == "" {
		if pane = h.paneOfName(ctx, target); pane == "" {
			return err
		}
	}
	var info struct {
		Agent struct {
			Status string `json:"agent_status"`
		} `json:"agent"`
	}
	if h.Call(ctx, "agent.get", map[string]any{"target": pane}, &info) != nil {
		return err
	}
	switch info.Agent.Status {
	case "idle", "done":
	case "working":
		// Allow mid-turn steering / follow-up queueing inside interactive TUI panes
		// (Codex TUI steers active turns, Claude Code queues the human's
		// follow-up prompt) as long as no modal approval menu is currently up.
	case "blocked":
		return &HerdrError{Code: "agent_blocked", Message: "agent is " + info.Agent.Status}
	default:
		return err // still starting: let the caller retry
	}
	// herdr 0.8 also says "idle" while a dialog (folder trust, a permission
	// question) is up; pasting there would answer it. Look first.
	if h.ScreenAsks(ctx, pane) {
		return &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}
	}
	if uerr := h.unlockCodexPane(ctx, pane); uerr != nil {
		return uerr
	}
	// Bracketed paste keeps multi-line text in one message.
	if e := h.Call(ctx, "pane.send_text", map[string]any{"pane_id": pane, "text": "\x1b[200~" + text + "\x1b[201~"}, nil); e != nil {
		return e
	}
	time.Sleep(300 * time.Millisecond)
	return h.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"enter"}}, nil)
}

// ScreenAsks reports whether a pane's screen shows a question with choices.
func (h *Herdr) ScreenAsks(ctx context.Context, pane string) bool {
	res, err := h.Read(ctx, pane, "detection", "text", 0)
	if err != nil {
		return false
	}
	return screenAsks(res.Text)
}

// screenAsks: a menu with a key hint ("Enter to confirm · Esc to cancel") or
// numbered options, at the bottom of the screen. An idle prompt ("❯ Try …")
// over a status line is neither, and nor is a dialog an agent quoted in its
// transcript, which has more conversation and the input box below it.
func screenAsks(screen string) bool {
	return liveApproval(screen) != nil
}

func liveApproval(screen string) *Approval {
	a := parseApproval(screen)
	if len(a.Choices) >= 2 && (a.Hint != "" || a.Choices[0].Text != "") && a.after <= maxBelowMenu {
		return &a
	}
	return nil
}

// maxBelowMenu: a live dialog has at most a footer or status line or two
// under its options (agy: "auto · Gemini 4 Carbon · high").
const maxBelowMenu = 4

// PanesOnMachine lists panes on one machine ("" for local hub) with IDs
// already suffixed by "@machine" for remote nodes. Unlike Panes/fanOut, it
// queries only the target machine and returns an error when that machine fails
// or is offline so callers never mistake a transient timeout for an empty pane
// list.
func (h *Herdr) PanesOnMachine(ctx context.Context, machine string) ([]Pane, error) {
	mc, err := h.machine(machine)
	if err != nil {
		return nil, err
	}
	raw, err := mc.conn.call(ctx, "pane.list", nil)
	if err != nil {
		return nil, err
	}
	if machine != "" {
		raw = suffixIDs(raw, machine)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(body["panes"], &items); err != nil || items == nil {
		return nil, fmt.Errorf("pane.list response missing valid panes array")
	}
	out := make([]Pane, 0, len(items))
	for _, it := range items {
		var a map[string]any
		if json.Unmarshal(it, &a) == nil && h.fixStatus(ctx, a) {
			it, _ = json.Marshal(a)
		}
		var p Pane
		if err := json.Unmarshal(it, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ForgetName removes a cached agent-name -> pane binding after closing stale
// workspaces so subsequent lookups or restarts re-resolve cleanly.
func (h *Herdr) ForgetName(name string) {
	if h == nil || name == "" {
		return
	}
	h.mu.Lock()
	if pane, ok := h.names[name]; ok {
		delete(h.names, name)
		if h.named[pane] == name {
			delete(h.named, pane)
		}
	}
	for pane, n := range h.named {
		if n == name {
			delete(h.named, pane)
		}
	}
	h.mu.Unlock()
}
