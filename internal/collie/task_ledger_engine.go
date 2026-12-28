package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const engineLedgerSchema = watchSchema + `
CREATE TABLE IF NOT EXISTS engine_events(
 machine TEXT NOT NULL,attempt_id TEXT NOT NULL,handle_id TEXT NOT NULL,epoch INTEGER NOT NULL,seq INTEGER NOT NULL,
 cursor INTEGER NOT NULL,event BLOB NOT NULL,
 PRIMARY KEY(machine,attempt_id,epoch,seq),UNIQUE(handle_id,cursor));
CREATE TABLE IF NOT EXISTS engine_watermarks(
 handle_id TEXT PRIMARY KEY,machine TEXT NOT NULL,epoch INTEGER NOT NULL,cursor INTEGER NOT NULL,seq INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS engine_advance AFTER INSERT ON engine_events BEGIN
 INSERT INTO engine_watermarks VALUES(new.handle_id,new.machine,new.epoch,new.cursor,new.seq)
 ON CONFLICT(handle_id) DO UPDATE SET cursor=max(cursor,excluded.cursor),seq=max(seq,excluded.seq);
END;
CREATE TABLE IF NOT EXISTS engine_inputs(
 button_id INTEGER PRIMARY KEY AUTOINCREMENT, request_id TEXT NOT NULL UNIQUE REFERENCES task_requests(request_id),handle_id TEXT NOT NULL,epoch INTEGER NOT NULL,
 turn_id TEXT NOT NULL,native_id TEXT NOT NULL,event BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS engine_native_input ON engine_inputs(handle_id,epoch,turn_id,native_id);
-- Capture the report sequence before sending, including retries after a lost ACK.
CREATE TABLE IF NOT EXISTS engine_deliveries(
 op_id TEXT PRIMARY KEY,attempt_id TEXT NOT NULL,trigger_id TEXT NOT NULL,after_seq INTEGER NOT NULL,report_seq INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS engine_deliveries_attempt ON engine_deliveries(attempt_id,after_seq);
CREATE TABLE IF NOT EXISTS engine_delivery_triggers(
 op_id TEXT NOT NULL,trigger_id TEXT NOT NULL,pos INTEGER NOT NULL,PRIMARY KEY(op_id,trigger_id));
CREATE INDEX IF NOT EXISTS engine_delivery_triggers_tid ON engine_delivery_triggers(trigger_id);
CREATE TABLE IF NOT EXISTS engine_prompts(handle_id TEXT NOT NULL,turn_id TEXT NOT NULL,text TEXT NOT NULL,PRIMARY KEY(handle_id,turn_id));
`

const maxToolActivityEventBytes = 16 * 1024

func utf8TruncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut]
}

// truncateOversizedToolActivity caps a single raw toolActivity event to 16 KB
// before inserting into engine_events, preserving valid ToolActivity JSON and
// attaching explicit truncation markers.
func truncateOversizedToolActivity(raw json.RawMessage, event EngineEvent) json.RawMessage {
	if len(raw) <= maxToolActivityEventBytes {
		return raw
	}
	ta, ok := event.(*ToolActivity)
	if !ok {
		return raw
	}
	origBytes := len(raw)
	const marker = "\n...[truncated]"
	var tool struct {
		Command          string `json:"command,omitempty"`
		AggregatedOutput string `json:"aggregatedOutput,omitempty"`
	}
	var item json.RawMessage
	if err := json.Unmarshal(ta.Item, &tool); err == nil && (tool.Command != "" || tool.AggregatedOutput != "") {
		cmd := tool.Command
		if len(cmd) > 3072 {
			cmd = utf8TruncateBytes(cmd, 3072) + marker
		}
		out := tool.AggregatedOutput
		if len(out) > 8192 {
			out = utf8TruncateBytes(out, 8192) + marker
		}
		item, _ = json.Marshal(struct {
			Command          string `json:"command,omitempty"`
			AggregatedOutput string `json:"aggregatedOutput,omitempty"`
			Truncated        bool   `json:"truncated"`
			OriginalBytes    int    `json:"originalBytes"`
		}{
			Command:          cmd,
			AggregatedOutput: out,
			Truncated:        true,
			OriginalBytes:    origBytes,
		})
	} else {
		preview := utf8TruncateBytes(string(ta.Item), 8192) + marker
		item, _ = json.Marshal(struct {
			AggregatedOutput string `json:"aggregatedOutput"`
			Truncated        bool   `json:"truncated"`
			OriginalBytes    int    `json:"originalBytes"`
		}{
			AggregatedOutput: preview,
			Truncated:        true,
			OriginalBytes:    origBytes,
		})
	}
	cp := *ta
	cp.Item = item
	encoded, err := MarshalEngineEvent(&cp)
	if err != nil || len(encoded) > maxToolActivityEventBytes {
		fallbackItem, _ := json.Marshal(struct {
			AggregatedOutput string `json:"aggregatedOutput"`
			Truncated        bool   `json:"truncated"`
			OriginalBytes    int    `json:"originalBytes"`
		}{
			AggregatedOutput: "[truncated]",
			Truncated:        true,
			OriginalBytes:    origBytes,
		})
		cp.Item = fallbackItem
		if encoded, err = MarshalEngineEvent(&cp); err != nil {
			return raw
		}
	}
	return encoded
}

type decodedEngineRecord struct {
	tool  *memoryTool
	rec   EngineRecord
	event EngineEvent
	hdr   EventHeader
}

// The cursor, raw typed event, input binding and its task projection are
// committed together. Rollback leaves the previous cursor safe to replay.
func (l *TaskLedger) consumeEnginePage(w Worker, page EngineEventPage, snap SessionSnapshot) (string, error) {
	if len(page.Records) == 0 && !page.Truncated && !page.Done {
		return "", nil
	}
	// Decode and validate all events before opening the SQLite write transaction
	// so CPU-bound JSON parsing never holds the single writer connection.
	decoded := make([]decodedEngineRecord, 0, len(page.Records))
	wantRef := w.engineRef()
	for _, r := range page.Records {
		e, err := UnmarshalEngineEvent(r.Event)
		if err != nil {
			return "", err
		}
		h := e.Header()
		if h.SessionRef != wantRef || h.Sequence == 0 || r.Cursor == 0 {
			return "", errors.New("foreign engine event")
		}
		var tool *memoryTool
		if v, ok := e.(*ToolActivity); ok {
			tool = extractMemoryTool(v)
		}
		r.Event = truncateOversizedToolActivity(r.Event, e)
		decoded = append(decoded, decodedEngineRecord{rec: r, event: e, hdr: h, tool: tool})
	}
	tx, err := l.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if page.after != nil {
		var cursor uint64
		if err = tx.QueryRow(engineCursorSQL, w.Machine, w.HandleID, w.Epoch).Scan(&cursor); err != nil {
			return "", err
		}
		if cursor != *page.after {
			return "", ErrTaskTransition
		}
	}
	m, err := engineMutation(tx, w)
	if err != nil {
		return "", err
	}
	var insertStmt *sql.Stmt
	if len(decoded) > 0 {
		insertStmt, err = tx.Prepare("INSERT INTO engine_events(machine,attempt_id,handle_id,epoch,seq,cursor,event) VALUES(?,?,?,?,?,?,?) ON CONFLICT(machine,attempt_id,epoch,seq) DO NOTHING")
		if err != nil {
			return "", err
		}
		defer insertStmt.Close()
	}
	turns := map[string]turnActivity{}
	var observed []decodedEngineRecord
	var fatal *Fault
	var report string
	changed := false
	for _, d := range decoded {
		r, e, h := d.rec, d.event, d.hdr
		res, err := insertStmt.Exec(w.Machine, w.AttemptID, w.HandleID, w.Epoch, h.Sequence, r.Cursor, []byte(r.Event))
		if err != nil {
			return "", err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return "", err
		}
		if n == 0 {
			continue
		}
		if _, end := e.(*TurnCompleted); end || d.tool != nil {
			observed = append(observed, d)
		}
		if _, ready := e.(*Ready); !ready {
			a := turns[h.TurnID]
			a.seq = h.Sequence
			if tool, ok := e.(*ToolActivity); ok {
				running := tool.Phase != "completed" && tool.Phase != "failed"
				a.tool = &running
				if !running {
					kind := strings.ToLower(strings.TrimSpace(tool.Type))
					if kind == "" {
						kind = "tool"
					}
					failed := tool.Phase == "failed" || toolOutputIndicatesFailure(tool.Item)
					a.outcomes = append(a.outcomes, toolOutcome{kind: kind, failed: failed})
				}
			}
			turns[h.TurnID] = a
		}
		switch v := e.(type) {
		case *Ready:
			err = m.engineRun(w, v.RunInfo)
		case *TurnCompleted:
			err = m.engineRun(w, v.RunInfo)
			if err == nil {
				var summary string
				summary, err = m.completeEngineTurn(w, v)
				if summary != "" {
					report = summary
				}
			}
			if err == nil {
				err = m.engineAudit(w, r.Event, h.Sequence, "engine_turn_completed", "")
			}
		case *Fault:
			// interrupt_failed is diagnostic only. An encoding fault can
			// concern a single delta and is not evidence of process exit.
			if v.Code == "transport_closed" || v.Code == "event_overflow" || v.Code == "session_corrupted" {
				fatal = v
			}
		case *InputRequest:
			if m.currentAttempt(w.AttemptID) {
				err = m.engineInput(w, v)
				changed = true
			}
		}
		if err != nil {
			return "", err
		}
	}
	// Drain the whole page first. A real completion takes precedence
	// over a fault or EOF in the same batch.
	if (fatal != nil || page.Done) && m.currentAttempt(w.AttemptID) && !w.Stopped {
		p := engineIncident{Status: "failed", Code: "engine_exited", Message: "engine exited without a result"}
		if fatal != nil {
			p.Code, p.TurnID, p.Message = fatal.Code, fatal.TurnID, firstNonEmpty(engineDiagnostic(fatal.Message), fatal.Code)
		}
		// A simultaneous EOF cannot classify an unknown native stop.
		var uncertain bool
		if err := tx.QueryRow(`SELECT coalesce((SELECT json_extract(payload_json,'$.payload.status') NOT IN ('completed','failed','interrupted') FROM task_events WHERE attempt_id=? AND kind='engine_turn_completed' ORDER BY rowid DESC LIMIT 1),0)`, w.AttemptID).Scan(&uncertain); err != nil {
			return "", err
		}
		if !uncertain {
			if err := m.failEngineAttempt(w, p); err != nil {
				return "", err
			}
		}
	}
	if !page.more && (page.Truncated || page.Done) && m.currentAttempt(w.AttemptID) {
		if err = m.engineRun(w, snap.RunInfo); err != nil {
			return "", err
		}
		if err = m.reconcileEngineInputs(w, snap); err != nil {
			return "", err
		}
		changed = true
	}
	if changed && m.currentAttempt(w.AttemptID) {
		if err = m.refreshSchedule(); err != nil {
			return "", err
		}
		if _, err = tx.Exec("UPDATE tasks SET schedule_state=?,revision=revision+1,updated_at=? WHERE task_id=?", m.task.ScheduleState, m.now, w.TaskID); err != nil {
			return "", err
		}
	}
	if err := m.recordActivity(w, turns); err != nil {
		return "", err
	}
	if err := m.observeWorker(w, observed, page.Truncated); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	// Count committed pages only. A retry after rollback is not another gap.
	l.pages.Lock()
	l.pages.committed++
	if page.Truncated {
		l.pages.truncated++
	}
	l.pages.Unlock()
	l.notifyEngineEvents(w.HandleID)
	return report, nil
}

// seq orders formal reports. A delivery remembers the sequence before its native
// send so a progress report from a previous turn cannot suppress this turn.
func (m *ledgerMutation) completeEngineTurn(w Worker, v *TurnCompleted) (string, error) {
	if !m.currentAttempt(w.AttemptID) {
		return "", nil
	}
	if v.TurnID != "" {
		// Follow-ups can share a handle. A repeated turn boundary with
		// a new sequence must not settle the next attempt.
		var seen bool
		err := m.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_events e JOIN task_attempts a USING(attempt_id)
 WHERE a.handle_id=? AND a.instance_epoch=? AND e.kind='engine_turn_completed'
 AND json_extract(e.payload_json,'$.header.turnId')=?)`, w.HandleID, epochText(w.Epoch), v.TurnID).Scan(&seen)
		if err != nil || seen {
			return "", err
		}
	}
	switch v.Status {
	case "failed", "interrupted":
		// A progress report suppresses auto-submission, never a failure.
		// A formal result already made currentAttempt false.
		return "", m.failEngineAttempt(w, turnIncident(v))
	case "completed":
		if strings.TrimSpace(v.FinalText) == "" {
			return "", m.emptyBoundary(w, v)
		}
		if v.TurnID == "" {
			return "", nil
		}
	default:
		if w.Stopped {
			return "", nil
		}
		key := "attention/native/" + w.AttemptID + "/" + v.TurnID
		msg := fmt.Sprintf("%s 待核（任务 %s）%s", w.Name, w.TaskID, turnIncident(v).Message)
		raw, _ := json.Marshal(map[string]string{"summary": msg, "turn_id": v.TurnID, "code": "unknown_stop"})
		if err := m.engineAudit(w, raw, v.Sequence, "attempt_attention", ""); err != nil {
			return "", err
		}
		_, err := m.tx.Exec(`INSERT INTO task_outbox(outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,payload_json,status,created_at)
 VALUES(?,?,?,'',?,'attempt_attention',?,'pending',?) ON CONFLICT DO NOTHING`, key, w.TaskID, w.AttemptID, w.Thread, string(raw), m.now)
		return "", err
	}
	var reported bool
	err := m.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_events WHERE attempt_id=?1 AND audit_only=0 AND seq >
 coalesce((SELECT report_seq FROM engine_deliveries WHERE attempt_id=?1 AND after_seq<?2 ORDER BY after_seq DESC,rowid DESC LIMIT 1),0))`, w.AttemptID, v.Sequence).Scan(&reported)
	if err != nil || reported {
		return "", err
	}
	id := fmt.Sprintf("native-%s/%d/%s", w.HandleID, w.Epoch, v.TurnID)
	_, _, err = appendReportInTx(m.tx, ReportPayloadV1{TaskID: w.TaskID, AttemptID: w.AttemptID, EventID: id, Kind: "result", Summary: v.FinalText})
	if err != nil {
		return "", err
	}
	m.task.ScheduleState, m.task.ReviewState = ScheduleTerminal, ReviewSubmitted
	return v.FinalText, nil
}

// High-volume deltas live in engine_events. Turn boundaries and input cards
// are also visible in the normal task audit without allocating report sequences.
func (m *ledgerMutation) engineAudit(w Worker, raw []byte, seq uint64, kind, id string) error {
	key := fmt.Sprintf("engine/%s/%s/%d/%d/%s", w.Machine, w.AttemptID, w.Epoch, seq, kind)
	_, err := m.tx.Exec(`INSERT INTO task_events(scope_key,event_id,task_id,attempt_id,request_id,seq,kind,audit_only,payload_json,created_at)
 VALUES(?,?,?,?,?,0,?,1,?,?) ON CONFLICT(scope_key) DO NOTHING`, key, key, w.TaskID, w.AttemptID, id, kind, string(raw), m.now)
	return err
}
func (m *ledgerMutation) engineRun(w Worker, r RunInfo) error {
	_, err := m.tx.Exec("UPDATE task_attempts SET actual_model=coalesce(nullif(?,''),actual_model),actual_effort=coalesce(nullif(?,''),actual_effort) WHERE attempt_id=?", r.Model, r.ReasoningEffort, w.AttemptID)
	return err
}
func inputCardID(w Worker, h EventHeader) string {
	return "q-" + hashToken(fmt.Sprintf("%s/%s/%d/%d", w.AttemptID, w.HandleID, h.Epoch, h.Sequence))
}
func (m *ledgerMutation) engineInput(w Worker, e *InputRequest) error {
	if e.Phase != "requested" && e.Phase != "opened" {
		if e.Phase != "resolved" && e.Phase != "withdrawn" {
			return errors.New("invalid input phase")
		}
		var id string
		err := m.tx.QueryRow(`SELECT i.request_id FROM engine_inputs i JOIN task_requests r USING(request_id)
  WHERE handle_id=? AND epoch=? AND turn_id=? AND native_id=? AND r.status='open' AND r.attempt_id=? AND json_extract(i.event,'$.header.sequence')<?`, w.HandleID, w.Epoch, e.TurnID, string(e.NativeID), w.AttemptID, e.Sequence).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = m.endEngineInput(id, e.Phase); err != nil {
			return err
		}
		raw, err := MarshalEngineEvent(e)
		if err != nil {
			return err
		}
		return m.engineAudit(w, raw, e.Sequence, "request_"+e.Phase, id)
	}
	id := inputCardID(w, e.EventHeader)
	var exists bool
	if err := m.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM engine_inputs WHERE request_id=?)", id).Scan(&exists); err != nil || exists {
		return err
	}
	kind := "approval"
	if isEngineQuestion(e) {
		kind = "question"
	}
	card := RequestSpec{RequestID: id, TaskID: w.TaskID, AttemptID: w.AttemptID, Kind: kind, Blocking: true, Prompt: enginePrompt(e), NativeRequestID: string(e.NativeID), DialogFingerprint: w.HandleID + "/" + epochText(w.Epoch)}
	if err := m.insertRequest(card); err != nil {
		return err
	}
	raw, err := MarshalEngineEvent(e)
	if err != nil {
		return err
	}
	if err = m.engineAudit(w, raw, e.Sequence, "request_opened", id); err != nil {
		return err
	}
	if _, err = m.tx.Exec("INSERT INTO engine_inputs(request_id,handle_id,epoch,turn_id,native_id,event) VALUES(?,?,?,?,?,?)", id, w.HandleID, w.Epoch, e.TurnID, string(e.NativeID), raw); err != nil {
		return err
	}
	payload, err := json.Marshal(card)
	if err != nil {
		return err
	}
	_, err = m.tx.Exec(`INSERT INTO task_outbox(outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,payload_json,status,created_at)
 VALUES(?,?,?,?,?,'request_opened',?,'pending',?)`, "open/"+id, w.TaskID, w.AttemptID, id, w.Thread, string(payload), m.now)
	return err
}
func (m *ledgerMutation) endEngineInput(id, phase string) error {
	state := "cancelled"
	if phase == "resolved" {
		state = "resolved"
	}
	if _, err := m.tx.Exec("UPDATE task_requests SET status=?,resolution=?,resolved_by='engine',version=version+1,resolved_at=? WHERE request_id=? AND status='open'", state, phase, m.now, id); err != nil {
		return err
	}
	_, err := m.tx.Exec("UPDATE task_outbox SET status='cancelled' WHERE request_id=? AND status='pending'", id)
	return err
}

func (m *ledgerMutation) reconcileEngineInputs(w Worker, s SessionSnapshot) error {
	pending := map[string]bool{}
	for _, p := range s.Pending {
		if p.SessionRef != w.engineRef() {
			return ErrRequestVersion
		}
		pending[inputCardID(w, p.EventHeader)] = true
		if err := m.engineInput(w, &InputRequest{p.EventHeader, p.InputDetails, "requested"}); err != nil {
			return err
		}
	}
	rows, err := m.tx.Query("SELECT i.request_id FROM engine_inputs i JOIN task_requests r USING(request_id) WHERE handle_id=? AND epoch=? AND attempt_id=? AND status='open'", w.HandleID, w.Epoch, w.AttemptID)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !pending[id] {
			gone = append(gone, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range gone {
		if err = m.endEngineInput(id, "withdrawn"); err != nil {
			return err
		}
	}
	return nil
}

type engineQuestion struct {
	ID, Header, Question string
	Options              []struct{ Label string }
}
type inputParams struct {
	Command, Reason string
	Questions       []engineQuestion
}

func isEngineQuestion(e *InputRequest) bool {
	if e.Method == codexQuestion || e.Method == acpForm || strings.HasPrefix(e.Method, acpInteractionPrefix) {
		return true
	}
	return e.Method == acpPermission && isACPInteractionParams(e.Params)
}
func enginePrompt(e *InputRequest) string {
	switch {
	case e.Method == acpForm || e.Method == acpPermission || strings.HasPrefix(e.Method, acpInteractionPrefix):
		var p acpInputParams
		json.Unmarshal(e.Params, &p)
		if e.Method == acpForm {
			return fmt.Sprintf("%s (%s)", p.Message, strings.Join(p.RequestedSchema.Required, ", "))
		}
		return firstNonEmpty(firstNonEmpty(p.Question, p.Message), firstNonEmpty(p.ToolCall.Title, "Approve tool call?"))
	}
	var p inputParams
	json.Unmarshal(e.Params, &p)
	if e.Method == codexApproval {
		return strings.TrimSpace("Approve command? " + p.Command + " " + p.Reason)
	}
	var lines []string
	for _, q := range p.Questions {
		line := q.Question
		if len(p.Questions) > 1 {
			line = q.ID + ": " + line
			var opts []string
			for _, o := range q.Options {
				opts = append(opts, o.Label)
			}
			if len(opts) > 0 {
				line += " (" + strings.Join(opts, ", ") + ")"
			}
		}
		lines = append(lines, line)
	}
	return firstNonEmpty(strings.Join(lines, "\n"), "Input requested")
}
func engineOptions(e *InputRequest) []string {
	return engineOptionsFor(e, false)
}

func engineOptionsFor(e *InputRequest, allowPersistent bool) []string {
	switch {
	case e.Method == acpPermission || strings.HasPrefix(e.Method, acpInteractionPrefix):
		var p acpInputParams
		json.Unmarshal(e.Params, &p)
		var opts []string
		for _, o := range p.Options {
			if o.OptionID == "" {
				continue
			}
			if o.Kind == "allow_once" || o.Kind == "reject_once" ||
				(allowPersistent && (o.Kind == "allow_always" || o.Kind == "allow_for_session")) ||
				strings.HasPrefix(e.Method, acpInteractionPrefix) ||
				isACPInteractionOption(p.ToolCall.ToolCallID, o.OptionID, o.Kind) {
				opts = append(opts, o.OptionID)
			}
		}
		return append(opts, "cancel")
	case e.Method == acpForm:
		var p acpInputParams
		json.Unmarshal(e.Params, &p)
		var opts []string
		if len(p.RequestedSchema.Properties) == 1 {
			for _, field := range p.RequestedSchema.Properties {
				opts = append(opts, field.Enum...)
			}
		}
		return append(opts, "decline", "cancel")
	}
	if e.Method == codexApproval {
		opts := []string{"decline", "cancel"}
		if allowsCommandAccept(e.Params) {
			if allowPersistent {
				opts = append([]string{"accept", "acceptForSession"}, opts...)
			} else {
				opts = append([]string{"accept"}, opts...)
			}
		}
		return opts
	}
	var p inputParams
	json.Unmarshal(e.Params, &p)
	var opts []string
	if len(p.Questions) == 1 {
		for _, opt := range p.Questions[0].Options {
			opts = append(opts, opt.Label)
		}
	}
	return opts
}

func isPersistentApprovalChoice(e *InputRequest, choice string) bool {
	c := strings.TrimSpace(choice)
	low := strings.ToLower(c)
	switch low {
	case "allow_always", "allow-always", "acceptforsession", "accept_for_session", "allow_for_session", "allow-for-session", "always", "session":
		return true
	}
	if e != nil && e.Method == acpPermission {
		var p acpInputParams
		if json.Unmarshal(e.Params, &p) == nil {
			for _, o := range p.Options {
				if (o.OptionID == c || strings.EqualFold(o.OptionID, c)) && (o.Kind == "allow_always" || o.Kind == "allow_for_session") {
					return true
				}
			}
		}
	}
	return false
}

func isRejectionApprovalChoice(e *InputRequest, choice string) bool {
	c := strings.TrimSpace(choice)
	if e != nil {
		opts := engineOptionsFor(e, false)
		if i, err := strconv.Atoi(c); err == nil && i > 0 && i <= len(opts) && e.Method != acpForm && !contains(opts, c) {
			c = opts[i-1]
		}
	}
	low := strings.ToLower(c)
	switch low {
	case "decline", "cancel", "esc", "reject", "reject_once", "reject_always", "deny", "no":
		return true
	}
	if e != nil && e.Method == acpPermission {
		var p acpInputParams
		if json.Unmarshal(e.Params, &p) == nil {
			for _, o := range p.Options {
				if o.OptionID == c && strings.HasPrefix(strings.ToLower(o.Kind), "reject") {
					return true
				}
			}
		}
	}
	return false
}

func engineChoice(e *InputRequest, choice string) (AnswerSpec, error) {
	return engineChoiceFor(e, choice, false)
}

func engineChoiceFor(e *InputRequest, choice string, allowPersistent bool) (AnswerSpec, error) {
	a := AnswerSpec{TurnRef: e.TurnRef, NativeID: e.NativeID, AllowPersistent: allowPersistent}
	choice = strings.TrimSpace(choice)
	opts := engineOptionsFor(e, allowPersistent)
	if i, err := strconv.Atoi(choice); err == nil && i > 0 && i <= len(opts) && e.Method != acpForm && !contains(opts, choice) {
		choice = opts[i-1]
	}
	if e.Method == acpForm {
		if choice == "decline" || choice == "cancel" {
			a.Decision = choice
		} else {
			var p acpInputParams
			json.Unmarshal(e.Params, &p)
			if len(p.RequestedSchema.Properties) == 1 && !strings.HasPrefix(choice, "{") {
				for key := range p.RequestedSchema.Properties {
					a.Answers = map[string][]string{key: {choice}}
				}
			} else if err := json.Unmarshal([]byte(choice), &a.Answers); err != nil {
				return a, errors.New("provide a JSON object mapping form field names to answers")
			}
		}
		_, err := acpAnswer(*e, a)
		return a, err
	}
	if e.Method == codexApproval || e.Method == acpPermission || strings.HasPrefix(e.Method, acpInteractionPrefix) {
		if choice == "esc" {
			choice = "cancel"
		}
		if !contains(opts, choice) {
			return a, fmt.Errorf("choose %s", strings.Join(opts, ", "))
		}
		a.Decision = choice
		return a, nil
	}
	var p inputParams
	if err := json.Unmarshal(e.Params, &p); err != nil {
		return a, err
	}
	if len(p.Questions) == 1 && choice != "" && !strings.HasPrefix(choice, "{") {
		a.Answers = map[string][]string{p.Questions[0].ID: {choice}}
		return a, nil
	}
	if err := json.Unmarshal([]byte(choice), &a.Answers); err != nil || len(a.Answers) == 0 {
		return a, errors.New("provide a JSON object mapping each question ID to its answers")
	}
	if len(p.Questions) > 0 && len(a.Answers) != len(p.Questions) {
		return a, errors.New("expected answers for each question ID")
	}
	for _, q := range p.Questions {
		if len(a.Answers[q.ID]) == 0 {
			return a, fmt.Errorf("missing answer for %s", q.ID)
		}
	}
	return a, nil
}
