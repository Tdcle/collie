package collie

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// paneBoundSession remembers an explicit session ID associated with a pane
// (e.g. from --resume, --conversation, codex resume, or claude --session-id)
// so transcript lookup resolves that exact conversation without guessing.
type paneBoundSession struct {
	Kind    string
	Session string
}

// nodePaneContext is the internal hub-to-node tunnel payload used to keep a
// remote node's local transcript-guard state (launch clock, worker name,
// initial prompt fingerprint, explicit session binding, and claimed/historical
// session exclusions) synchronized with the hub.
type nodePaneContext struct {
	PaneID          string            `json:"pane_id,omitempty"`
	Name            string            `json:"name,omitempty"`
	Kind            string            `json:"kind,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	Prompt          string            `json:"prompt,omitempty"`
	ExplicitSession string            `json:"explicit_session,omitempty"`
	MarkStarted     bool              `json:"mark_started,omitempty"`
	ExcludeSessions []string          `json:"exclude_sessions,omitempty"`
	Panes           []nodePaneContext `json:"panes,omitempty"`
}

func sessionExcludeKey(kind, session string) string {
	kind = canonicalSessionKind(kind)
	session = strings.TrimSpace(session)
	if kind == "" || session == "" {
		return ""
	}
	return kind + ":" + session
}

// normGuardPath normalizes a filesystem path for cross-platform session-guard
// comparisons. Windows paths (drive letters, UNC, extended \\?\ prefixes) are
// normalized via winClean() and lowercased so case/slash differences never
// defeat exclusion or claim tables.
func normGuardPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if isWindowsPath(p) {
		return strings.ToLower(winClean(p))
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

// newUUIDv4 generates a random RFC 4122 version-4 UUID string.
func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		now := uint64(time.Now().UnixNano())
		for i := 0; i < 8; i++ {
			b[i] = byte(now >> (i * 8))
		}
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func hasClaudeSessionFlag(args []string) bool {
	for _, a := range args {
		switch {
		case a == "--resume" || a == "-r" || a == "--continue" || a == "-c" || a == "--session-id":
			return true
		case strings.HasPrefix(a, "--resume=") || strings.HasPrefix(a, "-r=") || strings.HasPrefix(a, "--session-id="):
			return true
		}
	}
	return false
}

func claudeSessionArg(args []string) string {
	for i, a := range args {
		switch {
		case a == "--session-id" || a == "--resume" || a == "-r":
			if i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "/*?[") {
					return v
				}
			}
		case strings.HasPrefix(a, "--session-id="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "--session-id="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		case strings.HasPrefix(a, "--resume="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "--resume="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		case strings.HasPrefix(a, "-r="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "-r="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		}
	}
	return ""
}

func agyConversationArg(args []string) string {
	for i, a := range args {
		switch {
		case a == "--conversation" || a == "-c":
			if i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "/*?[") {
					return v
				}
			}
		case strings.HasPrefix(a, "--conversation="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "--conversation="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		}
	}
	return ""
}

func piSessionArg(args []string) string {
	for i, a := range args {
		switch {
		case a == "--session" || a == "--session-id":
			if i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") {
					if strings.ContainsAny(v, `/\`) {
						if id := sessionID("path", v); id != "" {
							return id
						}
					}
					if !strings.ContainsAny(v, "/*?[") {
						return v
					}
				}
			}
		case strings.HasPrefix(a, "--session="), strings.HasPrefix(a, "--session-id="):
			_, v, _ := strings.Cut(a, "=")
			v = strings.TrimSpace(v)
			if strings.ContainsAny(v, `/\`) {
				if id := sessionID("path", v); id != "" {
					return id
				}
			}
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		}
	}
	return ""
}

// explicitSessionArg extracts any explicit session/conversation ID from CLI
// arguments for claude, codex, agy, or pi.
func explicitSessionArg(kind string, args []string) string {
	switch canonicalSessionKind(kind) {
	case "claude":
		return claudeSessionArg(args)
	case "codex":
		for i := 0; i < len(args); i++ {
			if args[i] == "resume" && i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "/*?[") {
					return v
				}
			}
		}
		return ""
	case "agy":
		return agyConversationArg(args)
	case "pi":
		return piSessionArg(args)
	}
	return ""
}

func (s *Server) rememberPaneSession(pane, kind, session string) {
	if s == nil || pane == "" || session == "" {
		return
	}
	kind = canonicalSessionKind(kind)
	if kind == "" {
		return
	}
	local, _ := split(pane)
	s.startMu.Lock()
	if s.paneSessions == nil {
		s.paneSessions = map[string]paneBoundSession{}
	}
	b := paneBoundSession{Kind: kind, Session: session}
	s.paneSessions[local] = b
	if pane != local {
		s.paneSessions[pane] = b
	}
	if s.excludedSessions != nil {
		delete(s.excludedSessions, sessionExcludeKey(kind, session))
	}
	s.startMu.Unlock()
}

func (s *Server) forgetPaneSession(pane string) {
	if s == nil || pane == "" {
		return
	}
	local, _ := split(pane)
	s.startMu.Lock()
	if s.paneSessions != nil {
		delete(s.paneSessions, pane)
		delete(s.paneSessions, local)
	}
	s.startMu.Unlock()
}

func (s *Server) boundSessionFor(kind, pane string) string {
	if s == nil || pane == "" {
		return ""
	}
	kind = canonicalSessionKind(kind)
	local, machine := split(pane)
	s.startMu.Lock()
	if b, ok := s.paneSessions[pane]; ok && b.Kind == kind && b.Session != "" {
		s.startMu.Unlock()
		return b.Session
	}
	if b, ok := s.paneSessions[local]; ok && b.Kind == kind && b.Session != "" {
		s.startMu.Unlock()
		return b.Session
	}
	s.startMu.Unlock()
	if machine == "" && s.sup != nil {
		s.sup.mu.Lock()
		for _, w := range s.sup.st.Workers {
			if w == nil || w.Ended || w.Session == "" || w.Machine != "" || w.PaneID == "" {
				continue
			}
			wLocal, _ := split(w.PaneID)
			if (w.PaneID == pane || wLocal == local) && canonicalSessionKind(w.Kind) == kind {
				sess := w.Session
				s.sup.mu.Unlock()
				return sess
			}
		}
		s.sup.mu.Unlock()
	}
	return ""
}

func (s *Server) rememberPanePrompt(pane, prompt string) {
	if s == nil || pane == "" {
		return
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	local, _ := split(pane)
	s.startMu.Lock()
	if s.panePrompts == nil {
		s.panePrompts = map[string]string{}
	}
	s.panePrompts[local] = prompt
	if pane != local {
		s.panePrompts[pane] = prompt
	}
	s.startMu.Unlock()
}

func (s *Server) excludeSession(kind, session string) {
	if s == nil {
		return
	}
	key := sessionExcludeKey(kind, session)
	if key == "" {
		return
	}
	s.startMu.Lock()
	if s.excludedSessions == nil {
		s.excludedSessions = map[string]bool{}
	}
	s.excludedSessions[key] = true
	s.startMu.Unlock()
}

func (s *Server) unexcludeSession(kind, session string) {
	if s == nil {
		return
	}
	key := sessionExcludeKey(kind, session)
	if key == "" {
		return
	}
	s.startMu.Lock()
	if s.excludedSessions != nil {
		delete(s.excludedSessions, key)
	}
	s.startMu.Unlock()
}

func (s *Server) observePaneName(pane, name string) {
	if s == nil || pane == "" || name == "" {
		return
	}
	local, _ := split(pane)
	s.startMu.Lock()
	if s.observedNames == nil {
		s.observedNames = map[string]string{}
	}
	prev := s.observedNames[local]
	reused := prev != "" && prev != name
	s.observedNames[local] = name
	if pane != local {
		s.observedNames[pane] = name
	}
	s.startMu.Unlock()
	if reused {
		s.markStarted(pane)
	}
}

// collectExcludedSessions gathers every session ID of kind that already belongs
// to another pane, another worker, or archived ended history on this machine so
// guessing panes never cross-wire into another session's transcript.
func (s *Server) collectExcludedSessions(kind, pane string) map[string]bool {
	kind = canonicalSessionKind(kind)
	local, _ := split(pane)
	out := map[string]bool{}
	if s == nil || kind == "" {
		return out
	}
	prefix := kind + ":"

	s.startMu.Lock()
	for k := range s.excludedSessions {
		if strings.HasPrefix(k, prefix) {
			if sid := strings.TrimPrefix(k, prefix); sid != "" {
				out[sid] = true
			}
		}
	}
	for p, b := range s.paneSessions {
		pLocal, _ := split(p)
		if p != pane && pLocal != local && b.Kind == kind && b.Session != "" {
			out[b.Session] = true
		}
	}
	s.startMu.Unlock()

	if s.sup != nil {
		s.sup.mu.Lock()
		for _, w := range s.sup.st.Workers {
			if w == nil || w.Session == "" || w.Machine != "" {
				continue
			}
			if canonicalSessionKind(w.Kind) != kind {
				continue
			}
			if !w.Ended && w.PaneID != "" {
				wLocal, _ := split(w.PaneID)
				if w.PaneID == pane || wLocal == local {
					continue
				}
			}
			out[w.Session] = true
		}
		s.sup.mu.Unlock()

		history.Lock()
		s.loadHistory()
		for _, e := range history.list {
			if e == nil || e.Session == "" || e.Machine != "" {
				continue
			}
			if canonicalSessionKind(e.Kind) == kind {
				out[e.Session] = true
			}
		}
		history.Unlock()
	}

	return out
}

// claimedSnapshot holds a point-in-time copy of claimed.m taken under a short
// lock so transcript scanning and path normalization execute outside claimed.Lock().
type claimedSnapshot struct {
	pane       string
	owned      []string        // paths currently owned by pane matching predicate
	deadOwned  map[string]bool // owned paths already verified missing on disk
	otherExact map[string]bool // exact paths owned by other panes
	otherCanon map[string]bool // lazily computed normGuardPath() of otherExact
	canonReady bool
}

func takeClaimedSnapshot(pane string, matchKind func(string) bool) *claimedSnapshot {
	snap := &claimedSnapshot{
		pane:       pane,
		otherExact: map[string]bool{},
	}
	claimed.Lock()
	for p, owner := range claimed.m {
		if owner == pane {
			if matchKind == nil || matchKind(p) {
				snap.owned = append(snap.owned, p)
			}
		} else {
			snap.otherExact[p] = true
		}
	}
	claimed.Unlock()
	if len(snap.owned) > 1 {
		sort.Strings(snap.owned)
	}
	return snap
}

func (cs *claimedSnapshot) existingOwnedFile() string {
	for _, p := range cs.owned {
		if isFile(p) {
			return p
		}
		if cs.deadOwned == nil {
			cs.deadOwned = map[string]bool{}
		}
		cs.deadOwned[p] = true
	}
	return ""
}

func (cs *claimedSnapshot) ensureCanon() {
	if cs.canonReady {
		return
	}
	cs.canonReady = true
	if len(cs.otherExact) == 0 {
		return
	}
	cs.otherCanon = make(map[string]bool, len(cs.otherExact))
	for p := range cs.otherExact {
		if c := normGuardPath(p); c != "" {
			cs.otherCanon[c] = true
		}
	}
}

func (cs *claimedSnapshot) isClaimedByOther(path string) bool {
	if path == "" {
		return false
	}
	if cs.otherExact[path] {
		return true
	}
	if len(cs.otherExact) == 0 {
		return false
	}
	cs.ensureCanon()
	if c := normGuardPath(path); c != "" && cs.otherCanon[c] {
		return true
	}
	return false
}

// claimBestCandidate atomically validates and claims the highest-ranked
// candidate path for pane under a short claimed.Lock() with zero disk I/O
// inside the lock. If a concurrent goroutine claimed candidates[0] first, it
// falls through to the next available candidate (or returns an existing valid
// claim for the same pane).
func claimBestCandidate(pane string, matchKind func(string) bool, candidates []string, snap *claimedSnapshot) string {
	if pane == "" || len(candidates) == 0 {
		return ""
	}
	if snap == nil {
		snap = &claimedSnapshot{pane: pane, otherExact: map[string]bool{}}
	}
	candCanon := make([]string, len(candidates))
	for i, p := range candidates {
		candCanon[i] = normGuardPath(p)
	}
	if len(snap.otherExact) > 0 {
		snap.ensureCanon()
	}

	const maxAttempts = 8
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var ownedCheck []string
		var newOthers []string

		claimed.Lock()
		for p, owner := range claimed.m {
			if owner == pane {
				if (matchKind == nil || matchKind(p)) && !snap.deadOwned[p] {
					ownedCheck = append(ownedCheck, p)
				}
			} else if !snap.otherExact[p] {
				newOthers = append(newOthers, p)
			}
		}
		if len(ownedCheck) == 0 && len(newOthers) == 0 {
			for i, p := range candidates {
				if owner, taken := claimed.m[p]; taken && owner != pane {
					continue
				}
				if c := candCanon[i]; c != "" && snap.otherCanon[c] {
					continue
				}
				claimed.m[p] = pane
				claimed.Unlock()
				return p
			}
			claimed.Unlock()
			return ""
		}
		claimed.Unlock()

		if len(ownedCheck) > 0 {
			sort.Strings(ownedCheck)
			for _, p := range ownedCheck {
				if isFile(p) {
					return p
				}
				if snap.deadOwned == nil {
					snap.deadOwned = map[string]bool{}
				}
				snap.deadOwned[p] = true
			}
		}
		if len(newOthers) > 0 {
			if snap.otherCanon == nil {
				snap.otherCanon = make(map[string]bool, len(newOthers))
			}
			for _, p := range newOthers {
				snap.otherExact[p] = true
				if c := normGuardPath(p); c != "" {
					snap.otherCanon[c] = true
				}
			}
			snap.canonReady = true
		}
	}
	return ""
}

// isPathClaimedByOtherLocked reports whether path (or its normalized Windows /
// symlink-resolved equivalent) is already claimed by another pane.
// Caller must hold claimed.Lock().
func isPathClaimedByOtherLocked(path, pane string) bool {
	if owner, taken := claimed.m[path]; taken && owner != pane {
		return true
	}
	canon := normGuardPath(path)
	for p, owner := range claimed.m {
		if owner == pane {
			continue
		}
		if p == path || (canon != "" && normGuardPath(p) == canon) {
			return true
		}
	}
	return false
}

// claimTranscript binds a transcript path exclusively to pane using normalized
// path keys so Windows case/separator variants cannot double-claim a file.
func claimTranscript(path, pane string) {
	if path == "" || pane == "" {
		return
	}
	canon := normGuardPath(path)
	claimed.Lock()
	defer claimed.Unlock()
	for p, owner := range claimed.m {
		if owner == pane && normGuardPath(p) != canon {
			delete(claimed.m, p)
		}
	}
	claimed.m[path] = pane
}

// findTranscriptByExplicitID resolves a known session ID directly without
// invoking any guess* fallback.
func (s *Server) findTranscriptByExplicitID(kind, id string) (path, format string) {
	if s == nil || id == "" || strings.ContainsAny(id, "/*?[") {
		return "", ""
	}
	kind = canonicalSessionKind(kind)
	switch kind {
	case "claude":
		if m, _ := filepath.Glob(filepath.Join(s.home, ".claude", "projects", "*", id+".jsonl")); len(m) > 0 {
			return m[0], "claude"
		}
	case "codex":
		root := envOr("CODEX_HOME", filepath.Join(s.home, ".codex"))
		if m, _ := filepath.Glob(filepath.Join(root, "sessions", "*", "*", "*", "rollout-*"+id+".jsonl")); len(m) > 0 {
			return m[len(m)-1], "codex"
		}
	case "agy":
		brain := filepath.Join(s.agyCLIHome(), "brain")
		if p := s.agyTranscriptByID(brain, id); p != "" {
			return p, "agy"
		}
	case "pi":
		if p := s.findPiTranscriptByID(id); p != "" {
			return p, "pi"
		}
	}
	return "", ""
}

// collectRemoteExcludeSessions gathers all "kind:session" pairs known by the
// hub for machine so a remote node enforces the same exclusive claimed set.
func (s *Server) collectRemoteExcludeSessions(machine string) []string {
	if s == nil || machine == "" {
		return nil
	}
	seen := map[string]bool{}
	add := func(kind, sid string) {
		if k := sessionExcludeKey(kind, sid); k != "" {
			seen[k] = true
		}
	}
	if s.sup != nil {
		s.sup.mu.Lock()
		for _, w := range s.sup.st.Workers {
			if w != nil && w.Machine == machine && w.Session != "" {
				add(w.Kind, w.Session)
			}
		}
		s.sup.mu.Unlock()

		history.Lock()
		s.loadHistory()
		for _, e := range history.list {
			if e != nil && e.Machine == machine && e.Session != "" {
				add(e.Kind, e.Session)
			}
		}
		history.Unlock()
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// syncRemotePaneContext pushes launch/session/exclusion metadata to a remote
// node over its yamux tunnel.
func (s *Server) syncRemotePaneContext(ctx context.Context, machine string, payload nodePaneContext) {
	if s == nil || machine == "" || s.herdr == nil {
		return
	}
	client, err := s.herdr.Client(machine)
	if err != nil {
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, "http://node/api/node/pane-context", bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}

func (s *Server) applyNodePaneContext(pc nodePaneContext) {
	for _, entry := range pc.ExcludeSessions {
		if k, sid, ok := strings.Cut(entry, ":"); ok {
			s.excludeSession(k, sid)
		}
	}
	if pc.PaneID != "" {
		local, _ := split(pc.PaneID)
		if pc.MarkStarted {
			s.markStarted(local)
		}
		if pc.Name != "" {
			s.observePaneName(local, pc.Name)
			if s.herdr != nil {
				s.herdr.Remember(local, pc.Name)
			}
		}
		if pc.ExplicitSession != "" && pc.Kind != "" {
			kind := canonicalSessionKind(pc.Kind)
			s.rememberPaneSession(local, kind, pc.ExplicitSession)
			if p, _ := s.findTranscriptByExplicitID(kind, pc.ExplicitSession); p != "" {
				claimTranscript(p, local)
			}
		} else if pc.Prompt != "" {
			s.rememberPanePrompt(local, pc.Prompt)
		}
	}
	for _, sub := range pc.Panes {
		s.applyNodePaneContext(sub)
	}
}

// handleNodePaneContext is served only on NodeRoutes() inside the authenticated
// hub-to-node tunnel.
func (s *Server) handleNodePaneContext(w http.ResponseWriter, r *http.Request) {
	var pc nodePaneContext
	if !decode(w, r, &pc) {
		return
	}
	s.applyNodePaneContext(pc)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// sessionOwnedByOtherWorkerLocked reports whether session on machine/kind is
// already assigned to another worker or archived in ended history.
func (sp *Super) sessionOwnedByOtherWorkerLocked(machine, kind, session, selfName string) bool {
	kind = canonicalSessionKind(kind)
	if kind == "" || session == "" {
		return false
	}
	for _, other := range sp.st.Workers {
		if other == nil || other.Name == selfName || other.Session == "" {
			continue
		}
		if other.Machine == machine && canonicalSessionKind(other.Kind) == kind && other.Session == session {
			return true
		}
	}
	if sp.s != nil {
		history.Lock()
		sp.s.loadHistory()
		for _, e := range history.list {
			if e != nil && e.Machine == machine && canonicalSessionKind(e.Kind) == kind && e.Session == session {
				history.Unlock()
				return true
			}
		}
		history.Unlock()
	}
	return false
}
