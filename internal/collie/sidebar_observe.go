package collie

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The path stays on the receiving machine. A cursor is valid only on that
// pinned file, with the same bytes preceding its offset.
type sidebarCursor struct {
	Offset  int64
	Check   string
	Partial bool
}
type sidebarAnchor struct {
	Session, Kind, Title, Input, Turn string
	Cursor                            sidebarCursor
	PID                               int
	Birth                             time.Time
	path                              string
}
type sidebarRecord struct{ Kind, Value, Turn string }
type sidebarSample struct {
	Cursor  sidebarCursor
	Records []sidebarRecord
	Status  string
	More    bool
}

func inputDigest(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))))
	return hex.EncodeToString(sum[:])
}

func cursorAt(f *os.File, at int64) (sidebarCursor, error) {
	b := make([]byte, min(at, 128))
	if _, err := f.ReadAt(b, at-int64(len(b))); err != nil && len(b) > 0 {
		return sidebarCursor{}, err
	}
	sum := sha256.Sum256(b)
	return sidebarCursor{Offset: at, Check: hex.EncodeToString(sum[:12]), Partial: len(b) > 0 && b[len(b)-1] != '\n'}, nil
}

func (a *sidebarAnchor) bind(path string) {
	if path == "" {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	c, err := cursorAt(f, fi.Size())
	if err == nil {
		a.path, a.Cursor = path, c
	}
}

func externalAnchor(e *External, text string) sidebarAnchor {
	a := sidebarAnchor{Kind: e.Kind, Session: e.Session, Title: e.Title, Input: inputDigest(text), PID: e.PID}
	if !e.desktop {
		a.Birth = e.Started
	}
	a.bind(e.path)
	return a
}

func (s *Server) paneAnchor(ctx context.Context, id, text string) *sidebarAnchor {
	var out struct{ Agent agentDetail }
	a := &sidebarAnchor{Input: inputDigest(text), Title: id}
	if s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &out) != nil {
		return a
	}
	ag := out.Agent
	a.Kind = canonicalSessionKind(deref(ag.Agent))
	if ag.TerminalTitle != "" {
		a.Title = clip(ag.TerminalTitle, 160)
	}
	if ag.Session != nil {
		a.Session = sessionID(ag.Session.Kind, ag.Session.Value)
	}
	if a.Session == "" {
		a.Session = s.boundSessionFor(a.Kind, id)
	}
	if a.Session == "" && a.Kind == "agy" && s.herdr.SessionOf(id) == "" {
		return a
	}
	if t := s.transcriptFor("send:"+id, id, ag, map[string]*transcript{}); t != nil {
		a.Kind = t.format
		a.bind(t.path)
	}
	return a
}

func codexReplyTurn(b json.RawMessage) string {
	var v struct {
		Turn   struct{ ID string }
		TurnID string
	}
	_ = json.Unmarshal(b, &v)
	return firstNonEmpty(v.Turn.ID, v.TurnID)
}

func (s *Server) sidebarStatus(ctx context.Context, target string, a *sidebarAnchor) string {
	if strings.Contains(target, ":") {
		var out struct{ Agent agentDetail }
		err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": target}, &out)
		if err != nil || out.Agent.Agent == nil {
			if err != nil && !isHerdrNotFoundErr(err) {
				return ""
			}
			panes, e := s.herdr.PanesOnMachine(ctx, "")
			if e != nil {
				return ""
			}
			for _, p := range panes {
				if p.ID == target {
					if deref(p.Agent) != "" || deref(p.DisplayAgent) != "" || isActiveAgentStatus(p.AgentStatus) {
						return ""
					}
					screen, e := s.herdr.Read(ctx, target, "detection", "text", 0)
					if e == nil && screenLooksLikeBareShell(screen.Text) {
						return "missing"
					}
					return ""
				}
			}
			return "missing"
		}
		if a.Kind != "" && canonicalSessionKind(deref(out.Agent.Agent)) != a.Kind {
			return "missing"
		}
		if ref := out.Agent.Session; ref != nil && a.Session != "" {
			if current := sessionID(ref.Kind, ref.Value); current != "" && current != a.Session {
				return "missing"
			}
		}
		st := out.Agent.Status
		if st == "idle" || st == "done" {
			rr, e := s.herdr.Read(ctx, target, "detection", "text", 0)
			if e != nil {
				return ""
			}
			switch {
			case screenAsks(rr.Text):
				return "blocked"
			case hasBackground(rr.Text):
				return "waiting"
			case screenLooksActivelyWorking(rr.Text):
				return "working"
			}
		}
		return st
	}
	if a.PID > 0 {
		// The process owner must actually answer. A denied process handle alone is
		// insufficient evidence of exit; a reused PID cannot own this dispatch.
		birth, status := sidebarProcess(ctx, a.PID)
		if status != "present" {
			return status
		}
		if !a.Birth.IsZero() && !birth.IsZero() && birth.Sub(a.Birth).Abs() > 4*time.Second {
			return "missing"
		}
	}
	switch a.Kind {
	case "agy":
		db, err := sql.Open("sqlite", sqliteURI(filepath.Join(s.home, ".gemini", "antigravity", "conversation_summaries.db"), "mode=ro&_pragma=busy_timeout(1500)"))
		if err != nil {
			return ""
		}
		defer db.Close()
		var status string
		var waiting bool
		if db.QueryRowContext(ctx, "SELECT status,not_fully_idle FROM conversation_summaries WHERE conversation_id=? AND killed=0", a.Session).Scan(&status, &waiting) != nil {
			return ""
		}
		if status == "CASCADE_RUN_STATUS_RUNNING" {
			return "working"
		}
		if waiting || strings.Contains(status, "WAITING") {
			return "waiting"
		}
		if strings.Contains(status, "BLOCKED") {
			return "blocked"
		}
		switch status {
		case "CASCADE_RUN_STATUS_IDLE", "CASCADE_RUN_STATUS_DONE", "CASCADE_RUN_STATUS_COMPLETED":
			return "idle"
		}
		return ""
	case "claude":
		var reg claudeReg
		path := filepath.Join(envOr("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude")), "sessions", strconv.Itoa(a.PID)+".json")
		raw, err := os.ReadFile(path)
		if err == nil && json.Unmarshal(raw, &reg) == nil && reg.SessionID == a.Session {
			return reg.state()
		}
	case "codex":
		// End/abort records are authoritative even after the desktop has moved
		// on. Silence (including the UI's 20-minute heuristic) is unknown.
		if a.path != "" && codexHasOpenQuestion(a.path) {
			return "blocked"
		}
	}
	return ""
}

// Parse only complete records following the dispatch. The existing transcript
// decoders normalize Claude peer envelopes and Antigravity USER_REQUESTs.
func sidebarRecords(kind string, line []byte) []sidebarRecord {
	var e struct {
		Type, Status, Content string
		ToolCalls             []json.RawMessage `json:"tool_calls"`
		Payload               struct {
			Type, Role, Phase string
			Turn              string `json:"turn_id"`
			Last              string `json:"last_agent_message"`
		}
		Message struct {
			Stop string `json:"stop_reason"`
		}
	}
	if json.Unmarshal(line, &e) != nil {
		return nil
	}
	record := func(k, v, t string) []sidebarRecord { return []sidebarRecord{{k, v, t}} }
	if kind == "codex" && e.Type == "response_item" && e.Payload.Role == "assistant" && e.Payload.Phase == "reasoning" {
		return record("activity", "", "")
	}
	if kind == "codex" && e.Type == "event_msg" {
		switch e.Payload.Type {
		case "task_started":
			return record("start", "", e.Payload.Turn)
		case "task_complete":
			return record("end", clip(e.Payload.Last, 1200), e.Payload.Turn)
		case "turn_aborted":
			return record("abort", "", e.Payload.Turn)
		}
	}
	if kind == "agy" {
		if e.Type == "ERROR_MESSAGE" {
			return record("error", clip(e.Content, 1200), "")
		}
		if e.Type == "PLANNER_RESPONSE" {
			if len(e.ToolCalls) > 0 || slices.Contains([]string{"RUNNING", "IN_PROGRESS", "PENDING"}, strings.ToUpper(e.Status)) {
				return record("activity", "", "")
			}
			if strings.TrimSpace(e.Content) != "" {
				return record("final", clip(e.Content, 1200), "")
			}
		}
	}
	tr := transcriptAtPath("", kind)
	tr.line(line)
	var records []sidebarRecord
	for _, m := range tr.msgs {
		switch m.Kind {
		case "user":
			records = append(records, sidebarRecord{"user", inputDigest(m.Text), ""})
		case "ask":
			records = append(records, sidebarRecord{"ask", "", ""})
		case "tool":
			records = append(records, sidebarRecord{"activity", "", ""})
		case "assistant":
			if m.Phase == "reasoning" || m.Phase == "commentary" {
				records = append(records, sidebarRecord{"activity", "", ""})
				continue
			}
			if t := m.finalReply(); t != "" {
				records = append(records, sidebarRecord{"final", t, ""})
			}
		}
	}
	if kind == "claude" && e.Type == "assistant" && e.Message.Stop == "end_turn" {
		records = append(records, sidebarRecord{"end", "", ""})
	}
	return records
}

const sidebarPageBytes = 2 << 20

func readSidebarPage(a *sidebarAnchor, c sidebarCursor) sidebarSample {
	page := sidebarSample{Cursor: c, Status: "unavailable"}
	if a.path == "" {
		return page
	}
	f, err := os.Open(a.path)
	if err != nil {
		return page
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return page
	}
	if c.Offset < a.Cursor.Offset || c.Offset > fi.Size() {
		page.Status = "replaced"
		return page
	}
	prev, err := cursorAt(f, c.Offset)
	if err != nil {
		return page
	}
	if prev.Check != c.Check {
		page.Status = "replaced"
		return page
	}
	page.Status = ""
	available := fi.Size() - c.Offset
	if available == 0 {
		return page
	}
	r := bufio.NewReader(io.NewSectionReader(f, c.Offset, min(available, sidebarPageBytes)))
	at := c.Offset
	for len(page.Records) < 64 {
		b, err := r.ReadBytes('\n')
		if err != nil {
			if err != io.EOF {
				return sidebarSample{Cursor: c, Status: "unavailable"}
			}
			// A record bigger than our observation budget cannot be classified
			// safely: never skip an unknown record that could be another user input.
			if at == c.Offset && available >= sidebarPageBytes {
				page.Status = "ambiguous"
			}
			break
		}
		if !c.Partial || at != c.Offset {
			page.Records = append(page.Records, sidebarRecords(a.Kind, bytes.TrimSpace(b))...)
		}
		at += int64(len(b))
	}
	if at != c.Offset {
		page.Cursor, err = cursorAt(f, at)
		if err != nil {
			return sidebarSample{Cursor: c, Status: "unavailable"}
		}
	}
	page.More = at < fi.Size() && (available >= sidebarPageBytes || len(page.Records) >= 64)
	// A writer can have an unfinished user record. Defer idle settlement until
	// it is complete, even when a previous final has already been flushed.
	if at < fi.Size() && !page.More {
		page.Status = "partial"
	}
	return page
}

func (s *Server) sampleSidebar(ctx context.Context, target string, a *sidebarAnchor, c sidebarCursor) sidebarSample {
	p := readSidebarPage(a, c)
	if p.Status == "replaced" || p.Status == "ambiguous" {
		return p
	}
	status := s.sidebarStatus(ctx, target, a)
	if p.Status == "" || status == "missing" || status == "replaced" {
		p.Status = status
	}
	return p
}

func (s *Server) observeReceipt(w http.ResponseWriter, r *http.Request, id string) {
	a, err := s.receiptAnchor(id)
	if err != nil || a == nil {
		writeJSON(w, 404, map[string]string{"error": "no observation baseline"})
		return
	}
	var target string
	if err = s.receipts.QueryRow("SELECT target FROM send_receipts WHERE id=? AND status='accepted'", id).Scan(&target); err != nil {
		writeJSON(w, 404, map[string]string{"error": "no accepted receipt"})
		return
	}
	c := a.Cursor
	q := r.URL.Query()
	if q.Has("offset") {
		c.Offset, err = strconv.ParseInt(q.Get("offset"), 10, 64)
		c.Check = q.Get("check")
		c.Partial = q.Get("partial") == "true"
		if err != nil || c.Offset < a.Cursor.Offset || len(c.Check) > 64 {
			writeJSON(w, 400, map[string]string{"error": "invalid cursor"})
			return
		}
	}
	writeJSON(w, 200, s.sampleSidebar(r.Context(), target, a, c))
}
