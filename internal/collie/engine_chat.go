package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (w Worker) engineExternalID() string {
	return join(engineSessionPrefix(w.Driver)+w.Session, w.Machine)
}

func engineSessionPrefix(driver string) string {
	switch driver {
	case acpDriver:
		return "ag-cli-"
	default:
		return "cx-"
	}
}

func nativeResumeTarget(target string) (kind, session, machine string) {
	local, m := split(target)
	for _, kind := range []string{"codex", "agy"} {
		if id, ok := strings.CutPrefix(local, engineSessionPrefix(engineDriverName(kind))); ok && len(id) == 36 && uuidRe.MatchString(id) {
			return kind, id, m
		}
	}
	return "", "", ""
}

// A native conversation has an existing sidebar identity, even with no pane.
func (s *Server) engineWorker(id string) (Worker, bool) {
	if s.sup == nil || !(strings.HasPrefix(id, "cx-") || strings.HasPrefix(id, "ag-cli-")) {
		return Worker{}, false
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, w := range sp.st.Workers {
		if structuredDriver(w.Driver) && w.HandleID != "" && !w.Ended && !w.Stopped && w.engineExternalID() == id {
			return *w, true
		}
	}
	return Worker{}, false
}
func (sp *Super) engineSessions(list []*External) []*External {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, w := range sp.st.Workers {
		if !structuredDriver(w.Driver) || w.HandleID == "" || w.Ended || w.Stopped {
			continue
		}
		e := &External{ID: w.engineExternalID(), Machine: w.Machine, Session: w.Session, Kind: kinds[w.Kind], Cwd: w.Cwd, Title: w.Name, Started: w.CreatedAt, Run: w.Run, Status: w.Status, CanSend: true, Live: true}
		found := false
		for i, old := range list {
			if old.ID == e.ID || (e.Session != "" && old.Machine == e.Machine && old.Session == e.Session && normSessionKind(old.Kind) == normSessionKind(e.Kind)) {
				list[i] = e
				found = true
				break
			}
		}
		if !found {
			list = append(list, e)
		}
	}
	return list
}

type engineChat struct {
	tr         transcript
	growing    *Message
	text       strings.Builder
	items      map[string]*Message
	cursor     uint64
	turn       string
	run        RunInfo
	usage      *Usage
	status     string
	plan       []PlanStep
	startedAt  int64
	activity   string
	incomplete bool
	gapAt      uint64
}

func (c *engineChat) finishItem(phase string) {
	if c.growing != nil {
		c.growing.Streaming = false
		c.growing.Phase = phase
		c.growing = nil
		c.text.Reset()
	}
}

// Start near the tail, but never cut through the first retained turn. A
// reconnect in the middle of a long answer must include its leading deltas.
func (c *engineChat) seekTail(ctx context.Context, db *sql.DB, handle string) error {
	return db.QueryRowContext(ctx, `WITH edge AS (
 SELECT cursor,json_extract(event,'$.header.turnId') AS turn FROM engine_events
 WHERE handle_id=? ORDER BY cursor DESC LIMIT 1 OFFSET 511)
 SELECT coalesce((SELECT cursor FROM engine_events WHERE handle_id=?
 AND cursor<(SELECT cursor FROM edge)
 AND json_extract(event,'$.header.turnId') IS NOT (SELECT turn FROM edge)
 ORDER BY cursor DESC LIMIT 1),0)`, handle, handle).Scan(&c.cursor)
}

// Coalesce all pages already committed before diffing the transcript.
// A notification racing the final read remains pending in the one-slot channel.
func (c *engineChat) catchUp(ctx context.Context, db *sql.DB, w Worker) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		prev := c.cursor
		if err := c.load(db, w); err != nil {
			return err
		}
		var end uint64
		if err := db.QueryRowContext(ctx, "SELECT coalesce(max(cursor),0) FROM engine_events WHERE handle_id=?", w.HandleID).Scan(&end); err != nil {
			return err
		}
		if c.cursor >= end || c.cursor == prev {
			return nil
		}
	}
}

func (c *engineChat) load(db *sql.DB, w Worker) error {
	if c.items == nil {
		c.items = map[string]*Message{}
		c.tr.path = w.HandleID
	}
	rows, err := db.Query(`SELECT e.cursor,e.event,coalesce(p.text,'') FROM engine_events e
 LEFT JOIN engine_prompts p ON p.handle_id=e.handle_id AND p.turn_id=json_extract(e.event,'$.header.turnId')
 WHERE e.handle_id=? AND e.cursor>? ORDER BY e.cursor LIMIT 512`, w.HandleID, c.cursor)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var cursor uint64
		var prompt string
		if err = rows.Scan(&cursor, &raw, &prompt); err != nil {
			return err
		}
		e, err := UnmarshalEngineEvent(raw)
		if err != nil {
			return err
		}
		if cursor != c.cursor+1 {
			c.incomplete = true
			c.gapAt = cursor
		}
		c.cursor = cursor
		h := e.Header()
		if h.TurnID != "" && c.turn != h.TurnID {
			c.finishItem("commentary")
			c.turn = h.TurnID
			c.items = map[string]*Message{}
			c.status = "working"
			c.usage = nil
			c.plan = nil
			c.activity = ""
			c.startedAt = time.Now().UnixMilli()
			if prompt != "" {
				c.tr.msgs = append(c.tr.msgs, &Message{Kind: "user", Text: prompt})
			}
		}
		item := func(kind, id string) *Message {
			key := kind + "/" + id
			m := c.items[key]
			if m == nil {
				m = &Message{Kind: kind}
				c.items[key] = m
				c.tr.msgs = append(c.tr.msgs, m)
			}
			return m
		}
		switch v := e.(type) {
		case *Ready:
			c.run = v.RunInfo
		case *Delta:
			m := item("assistant", v.ItemID)
			if m != c.growing {
				c.finishItem("commentary")
				c.growing = m
				c.text.WriteString(m.Text)
			}
			c.text.WriteString(v.Text)
			m.Text, m.Phase, m.Streaming = c.text.String(), "", true
		case *InputRequest:
			c.finishItem("commentary")
		case *ToolActivity:
			c.finishItem("commentary")
			m := item("tool", v.ItemID)
			m.Name = v.Type
			var tool struct{ Command, AggregatedOutput string }
			json.Unmarshal(v.Item, &tool)
			m.Input = firstNonEmpty(tool.Command, string(v.Item))
			switch v.Phase {
			case "started", "updated":
				m.Error = false
				m.Output = ""
			case "completed", "failed":
				m.Error = v.Phase == "failed" || toolOutputIndicatesFailure(v.Item)
				m.Output = firstNonEmpty(tool.AggregatedOutput, v.Phase)
			}
			if step := routerStepFromToolActivity(v); step != "" {
				c.activity = step
			}
		case *PlanUpdate:
			c.plan = clonePlanSteps(v.Steps)
			if c.startedAt == 0 {
				c.startedAt = time.Now().UnixMilli()
			}
			if v.Summary != "" && c.activity == "" {
				c.activity = clip(v.Summary, 140)
			}
		case *TurnCompleted:
			c.run = v.RunInfo
			c.usage = v.Usage
			c.status = v.Status
			c.plan = nil
			c.startedAt = 0
			c.activity = ""
			if v.Status == "completed" {
				if v.FinalText != "" {
					if c.growing == nil {
						c.growing = item("assistant", "recovered/"+h.TurnID)
					}
					c.growing.Text = v.FinalText
				}
				c.finishItem("final_answer")
			} else {
				c.finishItem("commentary")
			}
			if v.Status == "failed" || v.Status == "interrupted" {
				p := turnIncident(v)
				m := item("tool", fmt.Sprint(h.Sequence))
				m.Name, m.Output, m.Error = p.Code, p.Message, true
			}
		case *Fault:
			c.finishItem("commentary")
			m := item("tool", fmt.Sprint(h.Sequence))
			m.Name = v.Code
			m.Output = engineDiagnostic(v.Message)
			m.Error = true
		}
	}
	return rows.Err()
}

type engineCard struct {
	ID       string
	ButtonID int64
	Input    *InputRequest
}

func engineCards(db *sql.DB, w Worker) ([]engineCard, error) {
	rows, err := db.Query(`SELECT r.request_id,i.button_id,i.event FROM task_requests r JOIN engine_inputs i USING(request_id)
 WHERE i.handle_id=? AND r.status='open' ORDER BY r.created_at,r.rowid`, w.HandleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []engineCard
	for rows.Next() {
		var id string
		var buttonID int64
		var raw []byte
		if err = rows.Scan(&id, &buttonID, &raw); err != nil {
			return nil, err
		}
		e, err := UnmarshalEngineEvent(raw)
		if err != nil {
			return nil, err
		}
		v, ok := e.(*InputRequest)
		if !ok {
			return nil, ErrRequestVersion
		}
		result = append(result, engineCard{id, buttonID, v})
	}
	return result, rows.Err()
}
func (c engineCard) optionLabel(text string) string {
	return fmt.Sprintf("%s [q-%d]", text, c.ButtonID)
}
func (s *Server) streamEngineChat(out http.ResponseWriter, r *http.Request, w Worker) {
	stream, ok := newSSERequest(out, r)
	if !ok {
		return
	}
	defer stream.Close()
	s.activeSSE.Add(1)
	defer s.activeSSE.Add(-1)
	send := func(name string, v any) bool {
		data, err := json.Marshal(v)
		return err == nil && stream.send(name, data) == nil
	}
	var c engineChat
	roDB := s.sup.readDB()
	eventsCh, unsubEvents := s.sup.ledger.subscribeEngineEvents(w.HandleID)
	defer unsubEvents()
	if r.URL.Query().Get("foreground") != "0" {
		defer s.sup.watchEngineChat(w)()
	}
	if err := c.seekTail(r.Context(), roDB, w.HandleID); err != nil {
		return
	}
	var ms msgSync
	if !send("reset", map[string]any{}) || !send("meta", map[string]any{"structured": true, "kind": kinds[w.Kind]}) {
		return
	}
	fallback := time.NewTicker(3 * time.Second)
	defer fallback.Stop()
	beat := time.Now()
	last := ""
	for {
		beforeGap := c.gapAt
		if err := c.catchUp(r.Context(), roDB, w); err != nil {
			return
		}
		if c.gapAt != beforeGap {
			if !send("reset", map[string]any{"truncated": true}) {
				return
			}
			ms = msgSync{}
		}
		cards, err := engineCards(roDB, w)
		if err != nil {
			return
		}
		s.sup.mu.Lock()
		cur := s.sup.st.Workers[w.Name]
		ended := cur == nil || cur.HandleID != w.HandleID || cur.Ended || cur.Stopped
		status := "gone"
		var askedAt time.Time
		if !ended {
			status = cur.Status
			askedAt = s.sup.workerAskedAt[w.Name]
		}
		s.sup.mu.Unlock()
		if ended {
			c.finishItem("commentary")
		}
		tr := c.tr
		if len(cards) > 0 {
			tr.msgs = append([]*Message(nil), tr.msgs...)
		}
		for _, card := range cards {
			m := &Message{Kind: "ask", Name: "request_user_input_async", Text: enginePrompt(card.Input)}
			for _, o := range engineOptions(card.Input) {
				m.Options = append(m.Options, card.optionLabel(o))
			}
			tr.msgs = append(tr.msgs, m)
		}
		if patch := ms.patch(&tr); patch != nil {
			if !send("patch", patch) {
				return
			}
			beat = time.Now()
		}
		live := map[string]any{"status": status, "kind": kinds[w.Kind], "structured": true, "runInfo": c.run, "usage": c.usage, "turn_status": c.status, "truncated": c.incomplete, "can_send": !ended, "live": !ended}
		turnActive := !ended && (status == "working" || c.status == "working") && c.status != "completed" && c.status != "failed" && c.status != "interrupted"
		if turnActive {
			if len(c.plan) > 0 {
				live["plan"] = clonePlanSteps(c.plan)
			}
			startedAt := c.startedAt
			if !askedAt.IsZero() {
				startedAt = askedAt.UnixMilli()
			}
			if startedAt > 0 {
				live["started_at"] = startedAt
			}
			if c.activity != "" {
				live["tail"] = c.activity
			}
		}
		if len(cards) > 0 {
			card := cards[0]
			a := Approval{Title: kinds[w.Kind], Question: enginePrompt(card.Input)}
			for _, v := range engineOptions(card.Input) {
				a.Choices = append(a.Choices, Choice{Label: v, Text: card.optionLabel(v)})
			}
			live["approval"] = a
		}
		raw, _ := json.Marshal(live)
		if string(raw) != last {
			if stream.send("status", raw) != nil {
				return
			}
			last = string(raw)
			beat = time.Now()
		}
		if ended {
			return
		}
		if time.Since(beat) > 12*time.Second {
			if !send("ping", map[string]any{}) {
				return
			}
			beat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-eventsCh:
		case <-fallback.C:
		}
	}
}

func (sp *Super) showEngine(w Worker) string {
	return sp.showEngineMode(w, true)
}

func (sp *Super) showEngineMode(w Worker, full bool) string {
	var c engineChat
	roDB := sp.readDB()
	for {
		prev := c.cursor
		if err := c.load(roDB, w); err != nil {
			return err.Error()
		}
		if prev == c.cursor {
			break
		}
	}
	var b strings.Builder
	if full {
		fmt.Fprintf(&b, "\ndriver: %s  handle: %s  epoch: %d  session: %s\nmodel: %s  effort: %s  tier: %s  turn: %s\n", w.Driver, w.HandleID, w.Epoch, w.Session, c.run.Model, c.run.ReasoningEffort, c.run.ServiceTier, c.status)
	} else {
		fmt.Fprintf(&b, "\ndriver: %s  model: %s  effort: %s  turn: %s\n", w.Driver, firstNonEmpty(c.run.Model, firstNonEmpty(w.ActualModel, w.Model)), firstNonEmpty(c.run.ReasoningEffort, firstNonEmpty(w.ActualEffort, w.Effort)), c.status)
	}
	if c.usage != nil {
		fmt.Fprintf(&b, "tokens: %d\n", c.usage.Total.TotalTokens)
	}
	view := c.tr.view()
	if full {
		for _, m := range view {
			fmt.Fprintf(&b, "%s %s: %s\n", m.Kind, m.Name, clip(firstNonEmpty(m.Text, firstNonEmpty(m.Output, m.Input)), 2000))
		}
	} else if len(view) > 0 {
		fmt.Fprintf(&b, "trace: %d item(s) (show --full to expand)\n", len(view))
	}
	cards, err := engineCards(roDB, w)
	if err != nil {
		fmt.Fprintln(&b, err)
	}
	for _, card := range cards {
		fmt.Fprintf(&b, "input %s: %s  %s\n", card.ID, enginePrompt(card.Input), strings.Join(engineOptions(card.Input), ", "))
	}
	return b.String()
}

func (s *Server) engineExternal(out http.ResponseWriter, r *http.Request, w Worker) bool {
	switch {
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/chat"):
		s.streamEngineChat(out, r, w)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/send"):
		var body struct{ Text, Model, Effort string }
		if !decode(out, r, &body) {
			return true
		}
		if body.Model != "" && (w.Run == nil || w.Run[0] != body.Model) || body.Effort != "" && (w.Run == nil || w.Run[1] != body.Effort) {
			runtimeHTTPError(out, errors.New("resume with the requested model and effort"))
			return true
		}
		text := strings.TrimSpace(body.Text)
		if text == "" {
			runtimeHTTPError(out, errors.New("empty message"))
			return true
		}
		// The existing sidebar composer posts the option label. Its suffix binds
		// the button to the exact request even after a redraw or epoch change.
		if before, suffix, ok := strings.Cut(text, " [q-"); ok && strings.HasSuffix(suffix, "]") {
			cards, err := engineCards(s.sup.readDB(), w)
			if err != nil {
				runtimeHTTPError(out, err)
				return true
			}
			for _, card := range cards {
				if text == card.optionLabel(before) {
					s.answerWorker(out, r, workerAnswer{Worker: w.Name, Choice: before, RequestID: card.ID, Version: 1}, "human")
					return true
				}
			}
			runtimeHTTPError(out, ErrRequestVersion)
			return true
		}
		cards, err := engineCards(s.sup.readDB(), w)
		if err != nil {
			runtimeHTTPError(out, err)
			return true
		}
		if len(cards) == 1 && isEngineQuestion(cards[0].Input) {
			s.answerWorker(out, r, workerAnswer{Worker: w.Name, Choice: text, RequestID: cards[0].ID, Version: 1}, "human")
			return true
		}
		id, err := s.sup.queueWorker(w.Name, text, w.Thread)
		if err != nil {
			runtimeHTTPError(out, err)
			return true
		}
		if id == "" {
			runtimeHTTPError(out, ErrTaskTransition)
			return true
		}
		writeJSON(out, 202, map[string]any{"ok": true, "trigger": id})
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/interrupt"):
		var snap SessionSnapshot
		err := s.engineCall(r.Context(), w, "snapshot", "", nil, &snap, nil)
		if err == nil && snap.ActiveTurn != nil {
			err = s.engineCall(r.Context(), w, "interrupt", "interrupt/"+w.HandleID+"/"+snap.ActiveTurn.TurnID, *snap.ActiveTurn, nil, nil)
		}
		if err != nil {
			runtimeHTTPError(out, err)
		} else {
			writeJSON(out, 200, map[string]bool{"ok": true})
		}
	default:
		return false
	}
	return true
}
