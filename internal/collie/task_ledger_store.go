package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"
)

// TaskLedger shares the herd.db handle. It has no transport or scheduler hooks.
type TaskLedger struct {
	db              *sql.DB
	roDB            *sql.DB
	onArtifactWrite func()
	pages           struct {
		sync.Mutex
		committed, truncated int
	}
	engineSubs struct {
		sync.Mutex
		byHandle map[string]map[chan struct{}]struct{}
	}
}

func NewTaskLedger(db *sql.DB) *TaskLedger { return &TaskLedger{db: db} }

func (l *TaskLedger) SetReadDB(ro *sql.DB) {
	if l != nil {
		l.roDB = ro
	}
}

func (l *TaskLedger) notifyArtifactWrite() {
	if l != nil && l.onArtifactWrite != nil {
		l.onArtifactWrite()
	}
}

func (l *TaskLedger) readDB() *sql.DB {
	if l == nil {
		return nil
	}
	if l.roDB != nil {
		return l.roDB
	}
	return l.db
}

func (l *TaskLedger) subscribeEngineEvents(handleID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if l == nil || handleID == "" {
		return ch, func() {}
	}
	l.engineSubs.Lock()
	if l.engineSubs.byHandle == nil {
		l.engineSubs.byHandle = map[string]map[chan struct{}]struct{}{}
	}
	set := l.engineSubs.byHandle[handleID]
	if set == nil {
		set = map[chan struct{}]struct{}{}
		l.engineSubs.byHandle[handleID] = set
	}
	set[ch] = struct{}{}
	l.engineSubs.Unlock()
	return ch, func() {
		l.engineSubs.Lock()
		if set := l.engineSubs.byHandle[handleID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(l.engineSubs.byHandle, handleID)
			}
		}
		l.engineSubs.Unlock()
	}
}

func (l *TaskLedger) notifyEngineEvents(handleID string) {
	if l == nil || handleID == "" {
		return
	}
	l.engineSubs.Lock()
	for ch := range l.engineSubs.byHandle[handleID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	l.engineSubs.Unlock()
}

type ledgerReader interface{ QueryRow(string, ...any) *sql.Row }

func readTask(db ledgerReader, id string) (Task, error) {
	var t Task
	var scope, acceptance, ceiling, progress []byte
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_events e WHERE e.task_id=tasks.task_id AND e.kind='dispatched' AND e.payload_json->>'high_impact'=1),review_of_task_id,review_progress,task_id,parent_task_id,thread_id,project_id,role,contract_version,goal,
 scope,acceptance,permission_ceiling,schedule_state,review_state,latest_attempt_id,revision,created_at,updated_at
 FROM tasks WHERE task_id=?`, id).Scan(&t.HighImpact, &t.ReviewOfTaskID, &progress, &t.TaskID, &t.ParentTaskID, &t.ThreadID, &t.ProjectID, &t.Role, &t.ContractVersion, &t.Goal,
		&scope, &acceptance, &ceiling, &t.ScheduleState, &t.ReviewState, &t.LatestAttemptID, &t.Revision, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	if err = json.Unmarshal(progress, &t.ReviewProgress); err != nil {
		return t, err
	}
	if err = json.Unmarshal(scope, &t.Scope); err != nil {
		return t, err
	}
	if err = json.Unmarshal(acceptance, &t.Acceptance); err != nil {
		return t, err
	}
	err = json.Unmarshal(ceiling, &t.PermissionCeiling)
	return t, err
}

func (l *TaskLedger) GetTask(id string) (Task, error) { return readTask(l.readDB(), id) }

func readAttempt(db ledgerReader, id string) (TaskAttempt, error) {
	var a TaskAttempt
	var identity string
	err := db.QueryRow(`SELECT coalesce(nullif(driver,''),'legacy'),handle_id,CASE WHEN driver NOT IN ('','legacy') THEN cast(instance_epoch AS INTEGER) ELSE 0 END,rework_mode,previous_attempt_id,cwd,coalesce(base_sha,''),coalesce(head_sha,''),coalesce(diff_hash,''),attempt_id,task_id,seq,machine,engine,requested_model,actual_model,actual_effort,effort,
 worker_name,pane_id,native_session_id,instance_epoch,status,started_at,ended_at,ack_state,coalesce((SELECT json_extract(e.payload_json,'$.identity') FROM task_events e WHERE e.attempt_id=task_attempts.attempt_id AND kind='attempt_started' LIMIT 1),'') FROM task_attempts WHERE attempt_id=?`, id).
		Scan(&a.Driver, &a.HandleID, &a.Epoch, &a.ReworkMode, &a.PreviousAttemptID, &a.Cwd, &a.BaseSHA, &a.HeadSHA, &a.DiffHash, &a.AttemptID, &a.TaskID, &a.Seq, &a.Machine, &a.Engine, &a.RequestedModel, &a.ActualModel, &a.ActualEffort, &a.Effort, &a.WorkerName,
			&a.PaneID, &a.NativeSessionID, &a.InstanceEpoch, &a.Status, &a.StartedAt, &a.EndedAt, &a.AckState, &identity)
	if err == nil && identity != "" {
		err = json.Unmarshal([]byte(identity), &a.Identity)
	}
	return a, err
}
func (l *TaskLedger) GetAttempt(id string) (TaskAttempt, error) { return readAttempt(l.readDB(), id) }

func (l *TaskLedger) RecordAttemptGitAnchor(attemptID, headSHA, diffHash string) error {
	if l == nil || l.db == nil || attemptID == "" || (headSHA == "" && diffHash == "") {
		return nil
	}
	_, err := l.db.Exec(`UPDATE task_attempts
 SET head_sha=CASE WHEN ?<>'' THEN ? ELSE head_sha END,
     diff_hash=CASE WHEN ?<>'' THEN ? ELSE diff_hash END
 WHERE attempt_id=?`, headSHA, headSHA, diffHash, diffHash, attemptID)
	return err
}

func (l *TaskLedger) GetRequest(id string) (TaskRequest, error) {
	var r TaskRequest
	err := l.readDB().QueryRow(`SELECT request_id,task_id,attempt_id,kind,blocking,prompt,native_request_id,dialog_fingerprint,
 status,resolution,resolved_by,version,created_at,resolved_at,coalesce(i.epoch,0) FROM task_requests LEFT JOIN engine_inputs i USING(request_id) WHERE request_id=?`, id).
		Scan(&r.RequestID, &r.TaskID, &r.AttemptID, &r.Kind, &r.Blocking, &r.Prompt, &r.NativeRequestID, &r.DialogFingerprint,
			&r.Status, &r.Resolution, &r.ResolvedBy, &r.Version, &r.CreatedAt, &r.ResolvedAt, &r.Epoch)
	if err == nil && r.Epoch > 0 {
		r.NativeID = json.RawMessage(r.NativeRequestID)
	}
	return r, err
}

func readTaskReceipt(db ledgerReader, key string) (TaskReceipt, error) {
	var r TaskReceipt
	err := db.QueryRow(`SELECT scope_key,kind,payload_hash,task_id,attempt_id,CAST(response_json AS BLOB),created_at
 FROM task_receipts WHERE scope_key=?`, key).Scan(&r.ScopeKey, &r.Kind, &r.PayloadHash, &r.TaskID, &r.AttemptID, &r.ResponseJSON, &r.CreatedAt)
	return r, err
}
func (l *TaskLedger) GetReceipt(key string) (TaskReceipt, error) { return readTaskReceipt(l.readDB(), key) }

func (l *TaskLedger) TaskEvents(taskID string) ([]TaskEvent, error) {
	return l.queryEvents(context.Background(), " WHERE task_id=? ORDER BY rowid", taskID)
}

func (l *TaskLedger) recentEvents(ctx context.Context, taskID string, limit int) ([]TaskEvent, error) {
	const order = " ORDER BY created_at DESC,rowid DESC LIMIT ?"
	if taskID != "" {
		return l.queryEvents(ctx, " WHERE task_id=?"+order, taskID, limit)
	}
	return l.queryEvents(ctx, order, limit)
}

func (l *TaskLedger) queryEvents(ctx context.Context, clause string, args ...any) ([]TaskEvent, error) {
	rows, err := l.readDB().QueryContext(ctx, `SELECT event_id,scope_key,task_id,attempt_id,request_id,seq,kind,audit_only,CAST(payload_json AS BLOB),created_at
 FROM task_events`+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		if err := rows.Scan(&e.EventID, &e.ScopeKey, &e.TaskID, &e.AttemptID, &e.RequestID, &e.Seq, &e.Kind, &e.AuditOnly, &e.PayloadJSON, &e.CreatedAt); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (l *TaskLedger) PendingOutbox(limit int) ([]TaskOutbox, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := l.readDB().Query(`SELECT outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,CAST(payload_json AS BLOB),status,created_at,delivered_at
 FROM task_outbox WHERE status='pending' AND NOT EXISTS (SELECT 1 FROM router_wake_receipts r WHERE r.outbox_id=task_outbox.outbox_id) ORDER BY created_at,rowid LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []TaskOutbox
	for rows.Next() {
		var item TaskOutbox
		if err := rows.Scan(&item.OutboxID, &item.TaskID, &item.AttemptID, &item.RequestID, &item.ThreadID, &item.EventKind, &item.PayloadJSON, &item.Status, &item.CreatedAt, &item.DeliveredAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// MarkOutboxDelivered acknowledges a pending row. A cancelled or previously
// delivered row yields false and keeps its original state and timestamp.
func (l *TaskLedger) MarkOutboxDelivered(id string) (bool, error) {
	result, err := l.db.Exec(`UPDATE task_outbox SET status='delivered',delivered_at=? WHERE outbox_id=? AND status='pending'`, time.Now().UnixMilli(), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// Called only after a prompt actually succeeded. Re-reading a receipt or
// projecting a pending trigger doesn't imply that the router woke twice.
func (l *TaskLedger) ackWake(id string) error {
	changed, err := l.MarkOutboxDelivered(id)
	if changed || err != nil {
		return err
	}
	var task, attempt, status string
	if err := l.db.QueryRow("SELECT task_id,attempt_id,status FROM task_outbox WHERE outbox_id=?", id).Scan(&task, &attempt, &status); err != nil {
		return err
	}
	if status == "delivered" {
		return recordLedgerIncident(l.db, "duplicate_wake", task, attempt, id)
	}
	return nil
}

// Diagnostic events have no receipt, outbox wake, revision or report sequence.
func recordLedgerIncident(db interface {
	Exec(string, ...any) (sql.Result, error)
}, kind, task, attempt, key string) error {
	id := "incident/" + uuid4()
	_, err := db.Exec(`INSERT INTO task_events(scope_key,event_id,task_id,attempt_id,request_id,seq,kind,audit_only,payload_json,created_at)
 VALUES(?,?,?,?,'',0,?,1,json_object('source_key',?),?)`, id, id, task, attempt, kind, key, time.Now().UnixMilli())
	return err
}
