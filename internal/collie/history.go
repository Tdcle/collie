package collie

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// When an agent exits (its pane closes, or the program quits back to the
// shell) its conversation is still on disk. The hub remembers those sessions
// so they can be read and continued later.

type Ended struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"` // claude | codex | agy
	Machine      string    `json:"machine,omitempty"`
	Cwd          string    `json:"cwd"`
	Title        string    `json:"title,omitempty"`
	Name         string    `json:"name,omitempty"`
	Session      string    `json:"session"`
	CollieWorker bool      `json:"collie_worker,omitempty"`
	Unflushed    bool      `json:"unflushed,omitempty"`
	Ended        time.Time `json:"ended"`
}

const maxEnded = 40

var history = struct {
	sync.Mutex
	list   []*Ended
	loaded bool
}{}

func (s *Server) loadHistory() {
	if history.loaded {
		return
	}
	history.loaded = true
	var raw string
	if rdb := s.sup.readDB(); rdb != nil {
		if rdb.QueryRow(`SELECT v FROM kv WHERE k='ended_sessions'`).Scan(&raw) == nil {
			json.Unmarshal([]byte(raw), &history.list)
		}
	}
}

func (s *Server) saveHistory() {
	if s.sup == nil {
		return
	}
	b, _ := json.Marshal(history.list)
	if _, err := s.sup.db.Exec(`INSERT INTO kv(k,v) VALUES('ended_sessions',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b)); err != nil {
		log.Printf("save ended sessions: %v", err)
	}
}

func (s *Server) remember(e *Ended) {
	if s.isSessionDeleted(e.Kind, e.Machine, e.Session) {
		return
	}
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	kept := history.list[:0]
	for _, x := range history.list {
		if !(x.Kind == e.Kind && x.Session == e.Session && x.Machine == e.Machine) {
			kept = append(kept, x)
		}
	}
	e.ID = randomToken()[:10]
	history.list = append([]*Ended{e}, kept...)
	if len(history.list) > maxEnded {
		history.list = history.list[:maxEnded]
	}
	s.saveHistory()
}

// forgetSession drops a session that is live again (it was continued).
func (s *Server) forgetSession(kind, machine, session string) {
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	kept := history.list[:0]
	for _, x := range history.list {
		if !(x.Kind == kind && x.Session == session && x.Machine == machine) {
			kept = append(kept, x)
		}
	}
	if len(kept) != len(history.list) {
		history.list = kept
		s.saveHistory()
	}
}

func (s *Server) listHistory(w http.ResponseWriter, r *http.Request) {
	history.Lock()
	s.loadHistory()
	list := append([]*Ended{}, history.list...)
	history.Unlock()
	if list == nil {
		list = []*Ended{}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Ended.After(list[j].Ended) })
	raw, _ := json.Marshal(list)
	sum := sha256.Sum256(raw)
	etag := hex.EncodeToString(sum[:8])
	want := strings.Trim(r.URL.Query().Get("etag"), `"`)
	if want == "" {
		want = strings.Trim(r.URL.Query().Get("hash"), `"`)
	}
	if want != "" && want == etag {
		writeJSON(w, 200, map[string]any{"unchanged": true, "etag": etag, "hash": etag})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(`{"etag":"` + etag + `","hash":"` + etag + `","sessions":`))
	_, _ = w.Write(raw)
	_, _ = w.Write([]byte(`}`))
}

func (s *Server) deleteHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	history.Lock()
	s.loadHistory()
	kept := history.list[:0]
	for _, x := range history.list {
		if x.ID != id {
			kept = append(kept, x)
		}
	}
	history.list = kept
	s.saveHistory()
	history.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// getTranscript reads a finished conversation on this machine.
func (s *Server) getTranscript(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, session := q.Get("kind"), q.Get("session")
	if kind == "antigravity" {
		kind = "agy"
	}
	if session == "" || strings.ContainsAny(session, "/\\*?[") {
		writeJSON(w, 400, map[string]any{"error": "bad session"})
		return
	}
	path, format := s.findTranscript(kind, "id", session, "", s.expand(q.Get("cwd")))
	if path == "" {
		writeJSON(w, 404, map[string]any{"error": "这台电脑上找不到这个会话的记录了"})
		return
	}
	if before := queryOffset(r); before > 0 {
		writeEarlier(w, path, format, before)
		return
	}
	tr := s.newChainedTranscript(path, format)
	tr.openTail()
	writeJSON(w, 200, map[string]any{"messages": tr.view(), "earlier": tr.earlierCursor()})
}

// earlierPage is how many older messages one "load earlier" brings.
const earlierPage = 120

func queryOffset(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	return n
}

func writeEarlier(w http.ResponseWriter, path, format string, before int64) {
	msgs, cursor := earlierMessages(path, format, before, earlierPage)
	if msgs == nil {
		msgs = []*Message{}
	}
	writeJSON(w, 200, map[string]any{"messages": msgs, "earlier": cursor})
}

// externalEarlier: older messages of a session running elsewhere on this computer.
func (s *Server) externalEarlier(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "这个会话没有记录"})
		return
	}
	writeEarlier(w, e.path, e.format, queryOffset(r))
}
