package collie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

func conversationLine(e *Entry) bool {
	return e != nil && e.Thread == mainThread && !e.Interim && (e.Role == "user" || e.Role == "collie")
}

func historyLine(e Entry, limit int) string {
	prefix := fmt.Sprintf("[%s %s] ", e.ID, e.Role)
	text := redactEngineCredentials(cleanInline(e.Text))
	// Escape line breaks and inline delimiters before the byte cut.
	quoted, _ := json.Marshal(text)
	if len(prefix)+len(quoted)+1 > limit {
		return utf8TruncateBytes(prefix+string(quoted), limit-4) + "…\n"
	}
	return prefix + string(quoted) + "\n"
}

// Use the messages slot only on automatic rotation. History is ephemeral,
// never added to messages.md or replayed as a fresh human instruction.
func (sp *Super) rotationHistory(limit int) string {
	if limit < 256 {
		return ""
	}
	sp.mu.Lock()
	if sp.routerEngine == nil || !sp.routerEngine.rotated {
		sp.mu.Unlock()
		return ""
	}
	queued := map[string]bool{}
	for _, t := range sp.st.Triggers {
		if t.Source == "chat" && t.Status == "queued" {
			queued[t.Ref] = true
		}
	}
	var recent []Entry
	users := 0
	for i := len(sp.st.Entries) - 1; i >= 0 && len(recent) < 10 && users < 5; i-- {
		e := sp.st.Entries[i]
		if !conversationLine(e) || queued[e.ID] {
			continue
		}
		if e.Role == "user" {
			users++
		}
		recent = append(recent, *e)
	}
	var anchors []string
	for _, w := range sp.st.Workers {
		if !w.Ended && !w.Stopped && structuredDriver(w.Driver) {
			anchors = append(anchors, w.Name+"("+w.Status+")")
		}
	}
	pending := sp.pendingLocked(sp.now())
	sp.mu.Unlock()
	slices.Sort(anchors)
	for _, p := range pending {
		anchors = append(anchors, "pending="+p.ID)
	}
	var b strings.Builder
	for _, a := range anchors {
		if b.Len()+len(a)+2 > min(512, limit/4) {
			break
		}
		b.WriteString(a + " ")
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	budget := limit - b.Len()
	lines := make([]string, len(recent))
	// Keep the latest human instruction even after several long replies.
	latest := slices.IndexFunc(recent, func(e Entry) bool { return e.Role == "user" })
	if latest >= 0 {
		lines[latest] = historyLine(recent[latest], min(1600, budget/2))
		budget -= len(lines[latest])
	}
	for i, e := range recent {
		if i == latest {
			continue
		}
		if budget < 64 {
			break
		}
		size := min(1600, budget)
		lines[i] = historyLine(e, size)
		budget -= len(lines[i])
	}
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
	}
	return b.String()
}

// Resolve both a quoted entry and its original chat trigger, including
// anchors that have been trimmed from the in-memory working set.
func (sp *Super) chatContext(ctx context.Context, id string, n int) (string, error) {
	missing := errors.New("expected a main chat entry or chat trigger")
	db := sp.readDB()
	if strings.HasPrefix(id, "t") {
		var t Trigger
		sp.mu.Lock()
		if live := sp.st.trigger(id); live != nil {
			t = *live
		}
		sp.mu.Unlock()
		if t.ID == "" && db != nil {
			var raw []byte
			if db.QueryRowContext(ctx, "SELECT data FROM triggers WHERE id=?", id).Scan(&raw) != nil || json.Unmarshal(raw, &t) != nil {
				return "", missing
			}
		}
		if t.Source != "chat" || t.Thread != mainThread {
			return "", missing
		}
		id = t.Ref
	}
	if !strings.HasPrefix(id, "e") || idNum(id) <= 0 {
		return "", missing
	}
	anchor := sp.chatEntry(ctx, id)
	if !conversationLine(anchor) {
		return "", missing
	}
	entries := map[string]Entry{}
	if db != nil {
		for _, order := range []string{"n<? ORDER BY n DESC", "n>? ORDER BY n ASC"} {
			err := loadRowsContext(ctx, db, `SELECT data FROM entries WHERE thread=? AND json_extract(data,'$.role') IN ('user','collie') AND coalesce(json_extract(data,'$.interim'),0)=0 AND `+order+" LIMIT ?", func(e *Entry) { entries[e.ID] = *e }, mainThread, idNum(id), n)
			if err != nil {
				return "", err
			}
		}
	}
	sp.mu.Lock()
	for _, e := range sp.st.Entries {
		if conversationLine(e) {
			entries[e.ID] = *e
		}
	}
	sp.mu.Unlock()
	entries[id] = *anchor
	var ids []string
	for k := range entries {
		ids = append(ids, k)
	}
	slices.SortFunc(ids, idNumCmp)
	i := slices.Index(ids, id)
	window := ids[max(0, i-n):min(len(ids), i+n+1)]
	main := "> " + historyLine(*anchor, (16<<10)-2)
	budget := ((24 << 10) - len(main)) / max(1, len(window)-1)
	var b strings.Builder
	for _, k := range window {
		if k == id {
			b.WriteString(main)
		} else {
			b.WriteString(historyLine(entries[k], budget))
		}
	}
	return b.String(), nil
}
