package collie

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// RouterSync lets Collie's Router run on any connected computer (node), not
// only on the Hub itself. The Hub stays the canonical store for router/
// (ROUTER.md, memory/, dreams/, .claude/settings.json); before launching or
// prompting on a remote machine it pushes router/ there, and after a Router or
// Dream turn settles it pulls back memory/ and dreams/ so Web UI edits,
// handovers, and machine failovers stay seamlessly in sync.

type routerSyncItem struct {
	Path string `json:"path"` // slash-separated path relative to routerDir()
	Text string `json:"text"`
}

const routerCLIGrantFile = ".collie-router-cli"

// Separate purposes keep a memory-review grant from authorizing dispatch.
func (s *Server) machineGrant(purpose, machine string) string {
	mac := hmac.New(sha256.New, []byte(s.token))
	mac.Write([]byte(purpose + machine))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) activeRouterGrant(machine, purpose, grant string) bool {
	if machine == "" || grant == "" || s.sup == nil || s.token == "" || !hmac.Equal([]byte(s.machineGrant(purpose, machine)), []byte(grant)) {
		return false
	}
	s.sup.mu.Lock()
	defer s.sup.mu.Unlock()
	return s.sup.routerActiveMachine == machine
}

func isSafeRouterRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean != rel || clean == "." || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return false
	}
	return true
}

func routerProjectRel(rel string) bool {
	first, rest, _ := strings.Cut(rel, "/")
	return strings.EqualFold(strings.TrimRight(first, " ."), "memory") && projectMemoryRel(rest)
}

func routerSyncFilter(allow func(string) bool) func(string) bool {
	return func(rel string) bool {
		return !routerProjectRel(rel) && (allow == nil || allow(rel))
	}
}

func routerEditableRel(rel string) bool {
	if rel == "memory/messages.md" || routerProjectRel(rel) {
		return false
	}
	return strings.HasPrefix(rel, "memory/") || strings.HasPrefix(rel, "dreams/") ||
		rel == "memory.md" || rel == "memory-archive.md" || routerSkillPullRel(rel)
}

func (s *Server) nodeRouterDir() string {
	return filepath.Join(collieDir(), "router")
}

// routerSync is the node-side endpoint (`GET/POST /api/router-sync`) used by
// the Hub when Router or Dream runs on this node.
func (s *Server) routerSync(w http.ResponseWriter, r *http.Request) {
	dir := s.nodeRouterDir()
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		files, err := scanTree(dir, routerEditableRel, routerProjectRel)
		if err != nil {
			fail(w, err)
			return
		}
		resp := map[string]any{"dir": dir}
		if q.Get("v") == "2" {
			resp["manifest"] = manifest("node", files, nil)
		} else {
			resp["files"] = files
		}
		if sess := q.Get("session"); sess != "" {
			kind := q.Get("kind")
			if kind == "antigravity" {
				kind = "agy"
			}
			var cwin int
			fmt.Sscanf(q.Get("window"), "%d", &cwin)
			if path, format := s.findTranscript(kind, "id", sess, q.Get("pane"), dir); path != "" {
				u := contextUsage(path, format, cwin)
				resp["usage"] = u
			}
		}
		writeJSON(w, 200, resp)
		return
	}
	var body struct {
		Files    []routerSyncItem
		Manifest treeManifest
	}
	if err := decodeSync(r.Body, &body); err != nil {
		fail(w, err)
		return
	}
	legacy := !strings.HasSuffix(r.URL.Path, "/v2")
	m := body.Manifest
	if legacy {
		m = manifest("hub", body.Files, nil)
	}
	if err := m.validate("hub", routerSyncFilter(nil)); err != nil {
		fail(w, err)
		return
	}
	if err := applyManifest(dir, filepath.Join(collieDir(), "sync", "router.json"), m, routerSyncFilter(nil), legacy); err != nil {
		fail(w, err)
		return
	}
	normalizeRouterSkills(dir)
	writeJSON(w, 200, map[string]any{"ok": true, "dir": dir, "hash": m.Hash})
}

func (sp *Super) routerDirOn(m *Machine) string {
	if m == nil || m.Local {
		return sp.routerDir()
	}
	return expandIn(m.Home, "~/.collie/router")
}

func (sp *Super) routerBinOn(m *Machine) string {
	if m == nil || m.Local {
		return sp.bin
	}
	if m.Bin != "" {
		return m.Bin
	}
	return "collie"
}

func (sp *Super) pushRouterToNode(ctx context.Context, machine string) (string, error) {
	if machine == "" {
		normalizeRouterSkills(sp.routerDir())
		return sp.routerDir(), nil
	}
	sp.seedMissingSkillsFromNode(ctx, machine)
	normalizeRouterSkills(sp.routerDir())
	client, err := sp.s.herdr.Client(machine)
	if err != nil {
		return "", err
	}
	// Old POST prunes files even if its client omits the cleanup list.
	if !sp.s.nodeSupports(machine, treeCap) {
		mc, e := sp.s.herdr.machine(machine)
		if e != nil {
			return "", e
		}
		return sp.routerDirOn(mc), nil
	}
	files, err := scanTree(sp.routerDir(), routerSyncFilter(nil), routerProjectRel)
	if err != nil {
		return "", err
	}
	if sp.s.token != "" {
		files = append(files, routerSyncItem{reviewGrantFile, sp.s.reviewGrant(machine)})
		files = append(files, routerSyncItem{routerCLIGrantFile, sp.s.machineGrant("router/cli/", machine)})
	}
	m, err := sp.outbound(files, false)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]any{"manifest": m})
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, "POST", "http://node/api/router-sync/v2", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	var ack struct {
		Dir, Hash string
		OK        bool
	}
	if e := syncReply(resp, &ack); e != nil {
		return "", e
	}
	if !ack.OK || ack.Hash != m.Hash || ack.Dir == "" {
		return "", fmt.Errorf("unverified router sync")
	}
	base := hashes{}
	for _, f := range files {
		if routerEditableRel(f.Path) {
			base[f.Path] = hashToken(f.Text)
		}
	}
	if err = saveHashes(sp.syncState("router/"+machine), base); err != nil {
		return "", err
	}
	return ack.Dir, nil
}

func (sp *Super) pullRouterFromNode(ctx context.Context, machine, kind, session, pane string, window int) (ctxUsage, error) {
	if machine == "" {
		return ctxUsage{}, nil
	}
	client, err := sp.s.herdr.Client(machine)
	if err != nil {
		return ctxUsage{}, err
	}
	q := url.Values{}
	legacy := !sp.s.nodeSupports(machine, treeCap)
	if !legacy {
		q.Set("v", "2")
	}
	if session != "" {
		q.Set("session", session)
		q.Set("kind", kind)
		q.Set("pane", pane)
		if window > 0 {
			q.Set("window", fmt.Sprint(window))
		}
	}
	u := "http://node/api/router-sync"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, "GET", u, nil)
	resp, err := client.Do(req)
	if err != nil {
		return ctxUsage{}, err
	}
	var out struct {
		Files    []routerSyncItem
		Manifest treeManifest
		Usage    ctxUsage
	}
	if e := syncReply(resp, &out); e != nil {
		return ctxUsage{}, e
	}
	m := out.Manifest
	if legacy {
		m = manifest("node", out.Files, nil)
	}
	if err = m.validate("node", routerEditableRel); err != nil {
		return ctxUsage{}, err
	}
	if err = applyManifest(sp.routerDir(), sp.syncState("router/"+machine), m, routerEditableRel, legacy); err != nil {
		return ctxUsage{}, err
	}
	normalizeRouterSkills(sp.routerDir())
	sp.writeMessages()
	go sp.syncSharedSkillsAllNodes()
	return out.Usage, nil
}

// The router stays pinned to the operator's configured machine and engine.
func (sp *Super) resolveRouterTarget(st Settings) (*Machine, string, error) {
	kind := st.RouterKind
	id := routerMachineID(st)
	if sp.s == nil || sp.s.herdr == nil {
		if id == "" && st.RouterEngine && engineDriverName(kinds[kind]) != "" {
			return &Machine{ID: "", Name: "hub", Local: true, Online: true}, kind, nil
		}
		return nil, kind, fmt.Errorf("herdr unavailable")
	}
	m, err := sp.s.herdr.machine(id)
	if err != nil {
		return nil, kind, err
	}
	have := m.Agents
	if m.Local {
		have = localAgents(m.Home, true)
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if _, err := m.conn.call(ctx, "workspace.list", nil); err != nil {
			return nil, kind, err
		}
	}
	if kinds[kind] == "" || (have != nil && !slices.Contains(have, kinds[kind])) {
		return nil, kind, fmt.Errorf("selected router %s @ %s unavailable", kind, firstNonEmpty(id, "hub"))
	}
	if bad, why := sp.s.isAgentUnusableForDispatch(id, kinds[kind]); bad {
		return nil, kind, fmt.Errorf("selected router unavailable: %s", why)
	}
	return m, kind, nil
}

func routerMachineID(st Settings) string {
	if st.RouterMachine == "hub" || st.RouterMachine == "local" {
		return ""
	}
	return st.RouterMachine
}
