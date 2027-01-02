package collie

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// SessionMeta stores user-defined metadata (custom title, archived flag,
// deleted tombstone) for any session across external CLI/App and history.
// sessions, and ended history entries.
type SessionMeta struct {
	Title        string    `json:"title,omitempty"`
	ProjectID    string    `json:"project_id,omitempty"`
	Pinned       bool      `json:"pinned,omitempty"`
	PinnedAt     int64     `json:"pinned_at,omitempty"`
	CollieWorker bool      `json:"collie_worker,omitempty"`
	Archived     bool      `json:"archived,omitempty"`
	Deleted      bool      `json:"deleted,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type sessionMetadata struct {
	sync.Mutex
	byKey  map[string]*SessionMeta
	loaded bool
}

var sessionMetaStore sessionMetadata

func (s *Server) sessionStore() *sessionMetadata {
	if s != nil && s.sessionMeta != nil {
		return s.sessionMeta
	}
	return &sessionMetaStore
}

func normSessionKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "antigravity" {
		return "agy"
	}
	return k
}

func canonicalSessionKey(kind, machine, session string) string {
	session = strings.TrimSpace(session)
	if session == "" {
		return ""
	}
	return "s:" + normSessionKind(kind) + ":" + strings.TrimSpace(machine) + ":" + session
}

func (s *Server) loadSessionMetaLocked() {
	sessionMetaStore := s.sessionStore()
	if sessionMetaStore.loaded {
		return
	}
	sessionMetaStore.loaded = true
	sessionMetaStore.byKey = map[string]*SessionMeta{}
	rdb := s.sup.readDB()
	if s.sup == nil || rdb == nil {
		return
	}
	var raw string
	if rdb.QueryRow(`SELECT v FROM kv WHERE k='session_meta'`).Scan(&raw) == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &sessionMetaStore.byKey)
		if sessionMetaStore.byKey == nil {
			sessionMetaStore.byKey = map[string]*SessionMeta{}
		}
	}
}

func (s *Server) saveSessionMetaLocked() {
	sessionMetaStore := s.sessionStore()
	if s.sup == nil || s.sup.db == nil {
		return
	}
	b, _ := json.Marshal(sessionMetaStore.byKey)
	if _, err := s.sup.db.Exec(`INSERT INTO kv(k,v) VALUES('session_meta',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b)); err != nil {
		log.Printf("save session_meta: %v", err)
	}
}

func hasUserSessionMeta(m *SessionMeta) bool {
	return m != nil && (m.Title != "" || m.ProjectID != "" || m.Pinned || m.Archived || m.Deleted)
}

func (s *Server) activeSessionMetaKeys() map[string]bool {
	active := map[string]bool{}
	add := func(k string) {
		if k != "" {
			active[k] = true
		}
	}
	if s.sup != nil {
		s.sup.mu.Lock()
		if s.sup.st != nil {
			for _, w := range s.sup.st.Workers {
				if w == nil {
					continue
				}
				add(canonicalSessionKey(w.Kind, w.Machine, w.Session))
				add(prefixKey("p:", w.PaneID))
				add(prefixKey("x:", w.HandleID))
				if w.Session != "" && structuredDriver(w.Driver) {
					add(prefixKey("x:", w.engineExternalID()))
				}
			}
		}
		s.sup.mu.Unlock()
	}
	history.Lock()
	if s.sup != nil && s.sup.db != nil {
		s.loadHistory()
	}
	for _, h := range history.list {
		if h == nil {
			continue
		}
		add(canonicalSessionKey(h.Kind, h.Machine, h.Session))
		add(prefixKey("h:", h.ID))
	}
	history.Unlock()
	externalCache.Lock()
	for _, e := range externalCache.list {
		if e == nil {
			continue
		}
		add(canonicalSessionKey(e.Kind, e.Machine, e.Session))
		add(prefixKey("x:", e.ID))
	}
	externalCache.Unlock()
	remoteExternal.Lock()
	for _, c := range remoteExternal.m {
		if c == nil {
			continue
		}
		for _, e := range c.list {
			if e == nil {
				continue
			}
			add(canonicalSessionKey(e.Kind, e.Machine, e.Session))
			add(prefixKey("x:", e.ID))
		}
	}
	remoteExternal.Unlock()
	return active
}

func (s *Server) sessionMetaEntry(key string) *SessionMeta {
	if s == nil || s.node || key == "" {
		return nil
	}
	sessionMetaStore := s.sessionStore()
	sessionMetaStore.Lock()
	defer sessionMetaStore.Unlock()
	s.loadSessionMetaLocked()
	v := sessionMetaStore.byKey[key]
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func (s *Server) sessionMetaSnapshot() map[string]*SessionMeta {
	sessionMetaStore := s.sessionStore()
	if s.node {
		return nil
	}
	active := s.activeSessionMetaKeys()
	sessionMetaStore.Lock()
	defer sessionMetaStore.Unlock()
	s.loadSessionMetaLocked()
	if len(sessionMetaStore.byKey) == 0 {
		return nil
	}
	out := make(map[string]*SessionMeta, len(sessionMetaStore.byKey))
	for k, v := range sessionMetaStore.byKey {
		if v == nil || (!hasUserSessionMeta(v) && !v.CollieWorker) {
			continue
		}
		if !hasUserSessionMeta(v) && !active[k] {
			continue
		}
		cp := *v
		out[k] = &cp
	}
	return out
}

func (s *Server) isSessionDeleted(kind, machine, session string) bool {
	sessionMetaStore := s.sessionStore()
	key := canonicalSessionKey(kind, machine, session)
	if key == "" {
		return false
	}
	sessionMetaStore.Lock()
	defer sessionMetaStore.Unlock()
	s.loadSessionMetaLocked()
	m := sessionMetaStore.byKey[key]
	return m != nil && m.Deleted
}

func (s *Server) clearSessionArchivedOrDeleted(kind, machine, session string) {
	sessionMetaStore := s.sessionStore()
	key := canonicalSessionKey(kind, machine, session)
	if key == "" {
		return
	}
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	m := sessionMetaStore.byKey[key]
	changed := false
	if m != nil && (m.Archived || m.Deleted) {
		m.Archived = false
		m.Deleted = false
		m.UpdatedAt = time.Now()
		changed = true
	}
	if changed {
		s.saveSessionMetaLocked()
	}
	sessionMetaStore.Unlock()
	if changed && s.sup != nil {
		s.sup.wakeSubscribers()
	}
}

func (sessionMetaStore *sessionMetadata) upsertMetaKey(key string, fn func(m *SessionMeta)) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	m := sessionMetaStore.byKey[key]
	if m == nil {
		m = &SessionMeta{}
		sessionMetaStore.byKey[key] = m
	}
	fn(m)
	m.UpdatedAt = time.Now()
	if m.Title == "" && m.ProjectID == "" && !m.Pinned && !m.CollieWorker && !m.Archived && !m.Deleted {
		delete(sessionMetaStore.byKey, key)
	}
}

func (s *Server) isCollieWorkerSession(kind, machine, session, fallbackKey string) bool {
	sessionMetaStore := s.sessionStore()
	if s == nil || s.node {
		return false
	}
	ckey := canonicalSessionKey(kind, machine, session)
	fkey := strings.TrimSpace(fallbackKey)
	if ckey == "" && fkey == "" {
		return false
	}
	sessionMetaStore.Lock()
	defer sessionMetaStore.Unlock()
	s.loadSessionMetaLocked()
	if ckey != "" {
		if m := sessionMetaStore.byKey[ckey]; m != nil && m.CollieWorker {
			return true
		}
	}
	if fkey != "" {
		if m := sessionMetaStore.byKey[fkey]; m != nil && m.CollieWorker {
			return true
		}
	}
	return false
}

func (s *Server) markCollieWorkerSession(kind, machine, session, fallbackKey string) {
	sessionMetaStore := s.sessionStore()
	if s == nil || s.node {
		return
	}
	ckey := canonicalSessionKey(kind, machine, session)
	fkey := strings.TrimSpace(fallbackKey)
	if ckey == "" && fkey == "" {
		return
	}
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	changed := false
	for _, k := range []string{ckey, fkey} {
		if k == "" {
			continue
		}
		if existing := sessionMetaStore.byKey[k]; existing != nil && existing.CollieWorker {
			continue
		}
		sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) {
			m.CollieWorker = true
		})
		changed = true
	}
	if changed {
		s.saveSessionMetaLocked()
	}
	sessionMetaStore.Unlock()
}

// backfillCollieWorkers permanently stamps CollieWorker metadata for historical
// Collie-spawned workers in SQLite and ended_sessions so "Collie 派出" badges
// and sidebar filters never expire with worker runtime TTLs.
func (s *Server) backfillCollieWorkers() {
	sessionMetaStore := s.sessionStore()
	if s == nil || s.node || s.sup == nil {
		return
	}
	type workerSeed struct {
		kind, machine, session, pane string
	}
	knownNames := map[string]bool{}
	var seeds []workerSeed

	s.sup.mu.Lock()
	for name, w := range s.sup.st.Workers {
		if w == nil || name == routerName || name == dreamName {
			continue
		}
		knownNames[name] = true
		if w.Session != "" || w.PaneID != "" {
			seeds = append(seeds, workerSeed{
				kind:    w.Kind,
				machine: w.Machine,
				session: w.Session,
				pane:    prefixKey("p:", w.PaneID),
			})
		}
	}
	for _, e := range s.sup.st.Entries {
		if e != nil && e.Role == "event" && e.Tone == "spawn" && e.Ref != "" && !strings.Contains(e.Ref, ":") && e.Ref != routerName && e.Ref != dreamName {
			knownNames[e.Ref] = true
		}
	}
	s.sup.mu.Unlock()

	if rdb := s.sup.readDB(); rdb != nil {
		_ = loadRows(rdb, `SELECT data FROM entries WHERE data LIKE '%"tone":"spawn"%'`, func(e *Entry) {
			if e != nil && e.Role == "event" && e.Tone == "spawn" && e.Ref != "" && !strings.Contains(e.Ref, ":") && e.Ref != routerName && e.Ref != dreamName {
				knownNames[e.Ref] = true
			}
		})
	}

	history.Lock()
	s.loadHistory()
	histChanged := false
	for _, h := range history.list {
		if h == nil || h.Name == routerName || h.Name == dreamName {
			continue
		}
		if h.CollieWorker || (h.Name != "" && knownNames[h.Name]) {
			if !h.CollieWorker {
				h.CollieWorker = true
				histChanged = true
			}
			if h.Session != "" {
				seeds = append(seeds, workerSeed{
					kind:    h.Kind,
					machine: h.Machine,
					session: h.Session,
					pane:    prefixKey("h:", h.ID),
				})
			}
		}
	}
	if histChanged {
		s.saveHistory()
	}
	history.Unlock()

	if len(seeds) == 0 {
		return
	}
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	metaChanged := false
	for _, sd := range seeds {
		for _, k := range []string{canonicalSessionKey(sd.kind, sd.machine, sd.session), sd.pane} {
			if k == "" {
				continue
			}
			if m := sessionMetaStore.byKey[k]; m != nil && m.CollieWorker {
				continue
			}
			sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) {
				m.CollieWorker = true
			})
			metaChanged = true
		}
	}
	if metaChanged {
		s.saveSessionMetaLocked()
	}
	sessionMetaStore.Unlock()
}

// pinSession pins or unpins a standalone session at the top of the sidebar.
func (s *Server) pinSession(w http.ResponseWriter, r *http.Request) {
	sessionMetaStore := s.sessionStore()
	var body struct {
		Key     string `json:"key"`
		PaneID  string `json:"pane_id"`
		ExtID   string `json:"ext_id"`
		HistID  string `json:"hist_id"`
		Kind    string `json:"kind"`
		Machine string `json:"machine"`
		Session string `json:"session"`
		Pinned  bool   `json:"pinned"`
	}
	if !decode(w, r, &body) {
		return
	}
	nowMS := time.Now().UnixMilli()
	ckey := canonicalSessionKey(body.Kind, body.Machine, body.Session)
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	for _, k := range []string{body.Key, ckey, prefixKey("p:", body.PaneID), prefixKey("x:", body.ExtID), prefixKey("h:", body.HistID)} {
		sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) {
			m.Pinned = body.Pinned
			if body.Pinned {
				m.PinnedAt = nowMS
				m.Archived = false
				m.Deleted = false
			} else {
				m.PinnedAt = 0
			}
		})
	}
	s.saveSessionMetaLocked()
	sessionMetaStore.Unlock()
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "pinned": body.Pinned, "pinned_at": nowMS})
}

// renameSession sets or clears a custom display title for any session.
func (s *Server) renameSession(w http.ResponseWriter, r *http.Request) {
	sessionMetaStore := s.sessionStore()
	var body struct {
		Key         string `json:"key"`
		PaneID      string `json:"pane_id"`
		WorkspaceID string `json:"workspace_id"`
		ExtID       string `json:"ext_id"`
		HistID      string `json:"hist_id"`
		Kind        string `json:"kind"`
		Machine     string `json:"machine"`
		Session     string `json:"session"`
		Title       string `json:"title"`
	}
	if !decode(w, r, &body) {
		return
	}
	title := strings.TrimSpace(body.Title)
	if len([]rune(title)) > 80 {
		title = string([]rune(title)[:80])
	}
	ckey := canonicalSessionKey(body.Kind, body.Machine, body.Session)
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	for _, k := range []string{body.Key, ckey, prefixKey("p:", body.PaneID), prefixKey("x:", body.ExtID), prefixKey("h:", body.HistID)} {
		sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) { m.Title = title })
	}
	s.saveSessionMetaLocked()
	sessionMetaStore.Unlock()

	if body.HistID != "" && title != "" {
		history.Lock()
		s.loadHistory()
		for _, h := range history.list {
			if h.ID == body.HistID {
				h.Title = title
				s.saveHistory()
				break
			}
		}
		history.Unlock()
	}
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "title": title})
}

// archiveSession archives or unarchives a session.
func (s *Server) archiveSession(w http.ResponseWriter, r *http.Request) {
	sessionMetaStore := s.sessionStore()
	var body struct {
		Key         string `json:"key"`
		PaneID      string `json:"pane_id"`
		WorkspaceID string `json:"workspace_id"`
		ExtID       string `json:"ext_id"`
		HistID      string `json:"hist_id"`
		Kind        string `json:"kind"`
		Machine     string `json:"machine"`
		Session     string `json:"session"`
		Cwd         string `json:"cwd"`
		Title       string `json:"title"`
		Name        string `json:"name"`
		Archived    bool   `json:"archived"`
	}
	if !decode(w, r, &body) {
		return
	}
	ckey := canonicalSessionKey(body.Kind, body.Machine, body.Session)
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	for _, k := range []string{body.Key, ckey, prefixKey("x:", body.ExtID), prefixKey("h:", body.HistID)} {
		sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) {
			m.Archived = body.Archived
			if body.Archived {
				m.Deleted = false
				m.Pinned = false
				m.PinnedAt = 0
			}
			if body.Title != "" && m.Title == "" {
				m.Title = strings.TrimSpace(body.Title)
			}
		})
	}
	s.saveSessionMetaLocked()
	sessionMetaStore.Unlock()

	if body.Archived && body.Session != "" && body.Kind != "" {
		s.remember(&Ended{
			Kind: normSessionKind(body.Kind), Machine: body.Machine, Cwd: body.Cwd,
			Title: body.Title, Name: body.Name, Session: body.Session, Ended: time.Now(),
		})
	}
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "archived": body.Archived})
}

// deleteSession closes any live workspace, drops history records, and writes a
// deleted tombstone so disk-backed external conversations stay hidden.
func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	sessionMetaStore := s.sessionStore()
	var body struct {
		Key         string `json:"key"`
		PaneID      string `json:"pane_id"`
		WorkspaceID string `json:"workspace_id"`
		ExtID       string `json:"ext_id"`
		HistID      string `json:"hist_id"`
		Kind        string `json:"kind"`
		Machine     string `json:"machine"`
		Session     string `json:"session"`
	}
	if !decode(w, r, &body) {
		return
	}
	ckey := canonicalSessionKey(body.Kind, body.Machine, body.Session)
	sessionMetaStore.Lock()
	s.loadSessionMetaLocked()
	for _, k := range []string{body.Key, ckey, prefixKey("p:", body.PaneID), prefixKey("x:", body.ExtID), prefixKey("h:", body.HistID)} {
		sessionMetaStore.upsertMetaKey(k, func(m *SessionMeta) {
			m.Deleted = true
			m.Archived = false
		})
	}
	s.saveSessionMetaLocked()
	sessionMetaStore.Unlock()

	if body.Session != "" && body.Kind != "" {
		s.forgetSession(normSessionKind(body.Kind), body.Machine, body.Session)
	}
	if body.HistID != "" {
		history.Lock()
		s.loadHistory()
		kept := history.list[:0]
		for _, x := range history.list {
			if x.ID != body.HistID {
				kept = append(kept, x)
			}
		}
		history.list = kept
		s.saveHistory()
		history.Unlock()
	}
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func prefixKey(prefix, v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	return prefix + v
}
