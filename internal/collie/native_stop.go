package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

var nativeLoginTimeout = regexp.MustCompile(`(?i)^(?:(?:error|fatal)[:：] *)?(?:login reached its time limit|(?:login|authentication|oauth) (?:timed out|expired)|(?:your )?(?:login session|session|oauth token|access token|refresh token) (?:has )?expired|登录(?:已)?(?:超时|过期)|登录会话已过期)(?:[ .。·,:：-]+(?:please (?:run /login|log in again|sign in again)|请重新登录))?[.!。！]?$`)

var exhaustedCodexRetry = regexp.MustCompile(`(?i)^exceeded retry limit(?:, last status: [1-5][0-9]{2}(?: [a-z ]+)?)?\.?$`)
var codexContextLimit = regexp.MustCompile(`(?i)^(?:your input exceeds the context window\b|context_(?:length|window)_exceeded\b|this model['’]s maximum context length is \d+)`)

func nativeStopMessage(kind, msg string) string {
	kind = canonicalSessionKind(kind)
	if kind != "codex" && kind != "agy" {
		return ""
	}
	if nativeLoginTimeout.MatchString(msg) {
		return clip(msg, 120) + " · 请在这台电脑上重新登录 " + kind
	}
	if kind == "codex" {
		if exhaustedCodexRetry.MatchString(msg) || codexContextLimit.MatchString(msg) {
			return clip(msg, 200)
		}
		var v struct {
			Error struct{ Code, Message string }
		}
		if json.Unmarshal([]byte(msg), &v) == nil && (strings.EqualFold(v.Error.Code, "context_length_exceeded") || strings.EqualFold(v.Error.Code, "context_window_exceeded") || (v.Error.Code == "InvalidParameter" && strings.Contains(strings.ToLower(v.Error.Message), "exceeds the context window"))) {
			return clip(v.Error.Code+": "+v.Error.Message, 200)
		}
	}
	return ""
}

// Read only an explicit CLI banner, or an exact login-expiry line at the prompt.
// A prompt, quoted response or tool output that discusses a stop is not a stop.
func nativeScreenStop(kind, screen string) string {
	lines := scanWorkerScreenLines(strings.Split(screen, "\n"))
	for _, ln := range slices.Backward(lines) {
		l := ln.trimmed
		if strings.HasPrefix(l, "? for shortcuts") || liveWorkedEnd.MatchString(l) {
			continue
		}
		if ln.isTool || strings.HasPrefix(l, "• ") || strings.HasPrefix(l, "⏺ ") || strings.HasPrefix(l, "● ") {
			return ""
		}
		if strings.HasPrefix(l, "›") || strings.HasPrefix(l, "❯") {
			if strings.TrimSpace(strings.TrimLeft(l, "›❯")) == "" || strings.HasPrefix(l, "› Ask Codex") {
				continue
			}
			return ""
		}
		banner := hasExplicitErrorPrefix(l)
		if banner {
			l = trimWorkerErrorLine(l)
		}
		if prefix, rest, ok := strings.Cut(l, ":"); ok && strings.EqualFold(prefix, "error") {
			l, banner = strings.TrimSpace(rest), true
		}
		if banner || nativeLoginTimeout.MatchString(l) {
			return nativeStopMessage(kind, l)
		}
		if !strings.Contains(l, " · ") && !strings.HasPrefix(l, "─") {
			return ""
		}
	}
	return ""
}

// The rollout is chosen by the verified pane session. Bound the read and stop
// at a later turn or assistant response so an old failure cannot be replayed.
func codexRolloutStop(path string, since time.Time) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const window = 256 << 10
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return ""
	}
	b, err := io.ReadAll(io.NewSectionReader(f, max(0, size-window), min(size, window)))
	if err != nil {
		return ""
	}
	// Do not interpret a record until its newline has been written, even
	// when its JSON body already parses.
	last := bytes.LastIndexByte(b, '\n')
	if last < 0 {
		return ""
	}
	lines := bytes.Split(b[:last], []byte{'\n'})
	if size > window {
		lines = lines[1:] // the first record may start outside the window
	}
	var stop, turn string
	for _, line := range lines {
		var v struct {
			Timestamp time.Time
			Type      string
			Payload   struct {
				Type, Role, Message string
				Turn                string          `json:"turn_id"`
				LastMessage         string          `json:"last_agent_message"`
				ErrorInfo           json.RawMessage `json:"codex_error_info"`
			}
		}
		if json.Unmarshal(line, &v) != nil || v.Timestamp.IsZero() || v.Timestamp.Before(since) {
			continue
		}
		if v.Type == "event_msg" {
			switch v.Payload.Type {
			case "task_started":
				turn, stop = v.Payload.Turn, ""
			case "user_message", "agent_message":
				stop = ""
			case "task_complete":
				if v.Payload.LastMessage != "" && (v.Payload.Turn == "" || turn == "" || v.Payload.Turn == turn) {
					stop = ""
				}
			case "error":
				if v.Payload.Turn != "" && turn != "" && v.Payload.Turn != turn {
					continue
				}
				stop = nativeStopMessage("codex", strings.TrimSpace(v.Payload.Message))
				if stop == "" && (string(v.Payload.ErrorInfo) == `"contextWindowExceeded"` || string(v.Payload.ErrorInfo) == `"context_window_exceeded"`) {
					stop = "Codex context window exceeded"
				}
			}
		}
		if v.Type == "response_item" && v.Payload.Type == "message" {
			stop = ""
		}
	}
	return stop
}

func (s *Server) paneNativeStop(ctx context.Context, pane, kind, expected string, since time.Time) string {
	var info struct{ Agent agentDetail }
	if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info); err != nil || canonicalSessionKind(deref(info.Agent.Agent)) != kind {
		return ""
	}
	sid := ""
	if ss := info.Agent.Session; ss != nil {
		sid = sessionID(ss.Kind, ss.Value)
	}
	if sid == "" {
		sid = s.herdr.SessionOf(pane)
	}
	if expected != "" && expected != sid {
		return ""
	}
	if rr, err := s.herdr.Read(ctx, pane, "recent_unwrapped", "text", 24); err == nil {
		if msg := nativeScreenStop(kind, rr.Text); msg != "" {
			return msg
		}
	}
	if kind == "codex" && expected != "" && uuidRe.FindString(expected) == expected && !since.IsZero() {
		path, _ := s.findTranscriptByExplicitID(kind, expected)
		return codexRolloutStop(path, since)
	}
	return ""
}

func (sp *Super) nativeWorkerStop(ctx context.Context, w *Worker) string {
	if w == nil || w.PaneID == "" || sp.s == nil || sp.s.herdr == nil {
		return ""
	}
	kind := canonicalSessionKind(w.Kind)
	if kind != "codex" && kind != "agy" {
		return ""
	}
	sp.mu.Lock()
	since := w.CreatedAt
	for _, ts := range []time.Time{sp.workerTurnAt[w.Name], sp.workerAskedAt[w.Name], w.ReportAt} {
		if ts.After(since) {
			since = ts
		}
	}
	sp.mu.Unlock()
	pane, machine := split(w.PaneID)
	if machine == "" {
		return sp.s.paneNativeStop(ctx, pane, kind, w.Session, since)
	}
	client, err := sp.s.herdr.Client(machine)
	if err != nil {
		return ""
	}
	query := url.Values{"stop_kind": {kind}, "session": {w.Session}, "since": {since.Format(time.RFC3339Nano)}}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://node/api/panes/"+url.PathEscape(pane)+"/last?"+query.Encode(), nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var out struct{ Stop string }
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil {
		return ""
	}
	return out.Stop
}
