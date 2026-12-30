package collie

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Desktop imports CLI conversations, sometimes without a transcript. Merge
// before counting either bucket. Prefer an active desktop turn over its log.
func mergeAgyRows(desktop, cli []desktopRow) []desktopRow {
	byID := make(map[string]int, len(desktop))
	for i, d := range desktop {
		byID[d.session] = i
	}
	for _, d := range cli {
		i, ok := byID[d.session]
		if !ok {
			desktop = append(desktop, d)
			continue
		}
		app := desktop[i]
		if !app.running && !app.waiting && (app.path == "" || !app.updated.After(d.updated)) {
			desktop[i] = d
		}
	}
	return desktop
}

// Only successful worker opens are evidence. A sidebar send, router-open,
// failed claim or explicit resume is not. Older nodes only stored response.
type workerOpen struct {
	SessionRef
	Resumed   bool  `json:"resumed,omitempty"`
	claimedAt int64 // zero for migrated receipts with no reliable clock
}

func (s *Server) workerOpens() (map[string]workerOpen, map[string]bool) {
	db := s.receiptReader
	if s.sup != nil {
		db = s.sup.readDB()
	}
	if db == nil {
		return nil, nil
	}
	rows, err := db.Query(`SELECT op_id, coalesce(nullif(session_ref,''),response), CASE WHEN boot_id<>'' THEN claimed_at ELSE 0 END
		FROM engine_ops
		WHERE (op_id GLOB 'open/*' OR op_id GLOB 'router-open/*' OR op_id GLOB 'dream-open/*') AND status=200
		ORDER BY rowid`)
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	opens := make(map[string]workerOpen)
	internal := make(map[string]bool)
	for rows.Next() {
		var opID string
		var raw []byte
		var ref workerOpen
		if rows.Scan(&opID, &raw, &ref.claimedAt) != nil || json.Unmarshal(raw, &ref) != nil || ref.ThreadID == "" {
			continue
		}
		if strings.HasPrefix(opID, "router-open/") || strings.HasPrefix(opID, "dream-open/") {
			internal[ref.ThreadID] = true
			continue
		}
		if ref.HandleID == "" {
			continue
		}
		if prev, ok := opens[ref.ThreadID]; ok && !prev.Resumed {
			ref.Resumed, ref.claimedAt = false, prev.claimedAt // keep the original open time
		}
		opens[ref.ThreadID] = ref
	}
	return opens, internal
}

func isInternalRouterCwd(cwd string) bool {
	p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(cwd), `\`, "/"))
	for _, marker := range []string{"/.collie/router", "/.collie/dream"} {
		idx := 0
		for {
			i := strings.Index(p[idx:], marker)
			if i < 0 {
				break
			}
			end := idx + i + len(marker)
			if end == len(p) || p[end] == '/' {
				return true
			}
			idx += i + 1
		}
	}
	return false
}

func (s *Server) classifyDesktopRows(rows []desktopRow) {
	opens, internal := s.workerOpens()
	active := map[string]bool{}
	if m := s.engines; m != nil {
		m.mu.Lock()
		for _, h := range m.active {
			active[h.identity.HandleID] = true
		}
		m.mu.Unlock()
	}
	for i := range rows {
		d := &rows[i]
		if isInternalRouterCwd(d.cwd) {
			d.internal = true
			continue
		}
		if d.kind != "agy" && d.kind != "codex" {
			continue
		}
		if internal[d.session] {
			d.internal = true
			continue
		}
		ref, ok := opens[d.session]
		d.managedLive = ok && active[ref.HandleID]
		if s.sup != nil || s.sessionMeta != nil {
			d.worker = d.worker || s.isCollieWorkerSession(d.kind, "", d.session, "x:"+d.id)
		}
		// The Codex originator records who created the thread, even if
		// another client resumed it later. ACP has no equivalent field.
		if d.kind != "agy" {
			continue
		}
		if d.app == appAgyCLI {
			first, created := agyFirstInput(d.path)
			if d.title == "" {
				d.title = messageTitle(first)
			}
			d.created = created
			d.worker = d.worker || legacyWorkerBrief(first)
		}
		// Older receipts lack the resume bit. An existing first input
		// before the claim (timestamps are whole seconds) rules out creation.
		if ok && !ref.Resumed && (d.created.IsZero() || d.created.Unix() >= ref.claimedAt/1000) {
			d.worker = true
		}
	}
}

// Older CLI workers predate open receipts and have a generated first line.
// Neither workspace paths, the CLI source nor an editable title prove ownership.
func legacyWorkerBrief(first string) bool {
	return strings.HasPrefix(first, "You are worker \"") && strings.Contains(firstLine(first), "\", managed by Collie (thread ")
}

type agyFirstEntry struct {
	text    string
	created time.Time
}

var agyFirstCache = struct {
	sync.Mutex
	m map[string]agyFirstEntry
}{m: map[string]agyFirstEntry{}}

func forgetAgyFirstCache() {
	agyFirstCache.Lock()
	agyFirstCache.m = map[string]agyFirstEntry{}
	agyFirstCache.Unlock()
}

func agyFirstInput(path string) (string, time.Time) {
	if path == "" {
		return "", time.Time{}
	}
	agyFirstCache.Lock()
	cached, hit := agyFirstCache.m[path]
	agyFirstCache.Unlock()
	if hit {
		return cached.text, cached.created
	}
	f, err := os.Open(path)
	if err != nil {
		return "", time.Time{}
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(io.LimitReader(f, 2<<20), 64<<10).ReadBytes('\n')
	var event struct {
		Type, Content string
		Created       string `json:"created_at"`
		Timestamp     string `json:"timestamp"`
	}
	if json.Unmarshal(line, &event) != nil || event.Type != "USER_INPUT" {
		return "", time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, firstNonEmpty(event.Created, event.Timestamp))
	text := strings.TrimSpace(event.Content)
	if _, after, ok := strings.Cut(text, "<USER_REQUEST>"); ok {
		text, _, _ = strings.Cut(after, "</USER_REQUEST>")
	}
	text = strings.TrimSpace(text)
	if text != "" || !t.IsZero() {
		agyFirstCache.Lock()
		if len(agyFirstCache.m) > 4000 {
			agyFirstCache.m = map[string]agyFirstEntry{}
		}
		agyFirstCache.m[path] = agyFirstEntry{text: text, created: t}
		agyFirstCache.Unlock()
	}
	return text, t
}

// rows are cached, newest first. Do not consume a history slot for a live
// process, an active engine handle or an already listed terminal session.
func quotaRows(rows []desktopRow, listed map[string]bool, regs map[string]*claudeReg) []desktopRow {
	type bucket struct {
		kind   string
		worker bool
	}
	counts := map[bucket]int{}
	var kept []desktopRow
	for _, d := range rows {
		if d.internal || listed[sessionExcludeKey(d.kind, d.session)] {
			continue
		}
		live := d.running || d.asking || d.waiting || d.managedLive || (d.kind == "claude" && regs[d.session] != nil)
		if !live {
			key := bucket{d.kind, d.worker}
			limit := desktopPersonalMax
			if d.worker {
				limit = desktopWorkerMax
			}
			if counts[key] >= limit {
				continue
			}
			counts[key]++
		}
		kept = append(kept, d)
	}
	return kept
}
