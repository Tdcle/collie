package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"
)

// The event cursor and boundary marker share the ledger transaction. Probe
// time is separate: a responsive engine can still be making no progress.
const watchSchema = `
CREATE TABLE IF NOT EXISTS engine_turn_watch(
 attempt_id TEXT NOT NULL, turn_id TEXT NOT NULL, seq INTEGER NOT NULL DEFAULT 0,
 started_at INTEGER NOT NULL, event_at INTEGER NOT NULL DEFAULT 0, probe_at INTEGER NOT NULL DEFAULT 0,
 report_at INTEGER NOT NULL DEFAULT 0, checked_at INTEGER NOT NULL DEFAULT 0,
 phase TEXT NOT NULL DEFAULT 'active', tool INTEGER NOT NULL DEFAULT 0,
 fresh INTEGER NOT NULL DEFAULT 0,
 tool_err_type TEXT NOT NULL DEFAULT '',
 tool_err_streak INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(attempt_id,turn_id)
);
CREATE TRIGGER IF NOT EXISTS watch_end_attempt AFTER UPDATE OF ended_at ON task_attempts
 WHEN NEW.ended_at>0 BEGIN
 UPDATE task_outbox SET status='cancelled' WHERE attempt_id=NEW.attempt_id AND status='pending' AND event_kind='attempt_attention';
END;
CREATE TRIGGER IF NOT EXISTS watch_formal_report AFTER INSERT ON task_events
 WHEN NEW.audit_only=0 AND NEW.kind IN ('report_result','report_progress') BEGIN
 UPDATE engine_turn_watch SET report_at=NEW.created_at
 WHERE rowid=(SELECT rowid FROM engine_turn_watch WHERE attempt_id=NEW.attempt_id ORDER BY seq DESC,rowid DESC LIMIT 1);

END;
`

type toolOutcome struct {
	kind   string
	failed bool
}

type turnActivity struct {
	seq      uint64
	tool     *bool
	outcomes []toolOutcome
}

// Collapse high-volume delta pages before writing the per-turn watermarks.
func (m *ledgerMutation) recordActivity(w Worker, turns map[string]turnActivity) error {
	for id, a := range turns {
		_, err := m.tx.Exec(`INSERT INTO engine_turn_watch(attempt_id,turn_id,seq,started_at,event_at,tool,report_at)
 VALUES(?1,?2,?3,?4,?4,coalesce(?5,0),coalesce((SELECT max(created_at) FROM task_events WHERE attempt_id=?1 AND audit_only=0 AND kind IN ('report_progress','report_result') AND seq>coalesce((SELECT report_seq FROM engine_deliveries WHERE attempt_id=?1 AND after_seq<?3 ORDER BY after_seq DESC,rowid DESC LIMIT 1),0)),0))
 ON CONFLICT(attempt_id,turn_id) DO UPDATE SET seq=excluded.seq,event_at=excluded.event_at,
 tool=coalesce(?5,tool),report_at=max(report_at,excluded.report_at)
 WHERE excluded.seq>=seq`, w.AttemptID, id, a.seq, m.now, a.tool)
		if err != nil {
			return err
		}
		if len(a.outcomes) == 0 {
			continue
		}
		var errType string
		var errStreak int
		if err := m.tx.QueryRow(`SELECT tool_err_type, tool_err_streak FROM engine_turn_watch WHERE attempt_id=? AND turn_id=?`, w.AttemptID, id).Scan(&errType, &errStreak); err != nil {
			return err
		}
		for _, oc := range a.outcomes {
			if !oc.failed {
				errType, errStreak = "", 0
				continue
			}
			if errType == oc.kind {
				errStreak++
			} else {
				errType, errStreak = oc.kind, 1
			}
		}
		if _, err := m.tx.Exec(`UPDATE engine_turn_watch SET tool_err_type=?, tool_err_streak=? WHERE attempt_id=? AND turn_id=?`, errType, errStreak, w.AttemptID, id); err != nil {
			return err
		}
	}
	return nil
}

func (m *ledgerMutation) emptyBoundary(w Worker, v *TurnCompleted) error {
	if w.Stopped {
		return nil
	}
	_, err := m.tx.Exec(`INSERT INTO engine_turn_watch(attempt_id,turn_id,seq,started_at,phase)
 VALUES(?,?,?,?,'empty') ON CONFLICT(attempt_id,turn_id) DO UPDATE SET phase='empty',fresh=0,seq=excluded.seq`, w.AttemptID, v.TurnID, v.Sequence, m.now)
	return err
}

type turnWatch struct {
	turn, phase                            string
	seq                                    uint64
	started, event, probe, report, checked int64
	tool, blocked, result, progress        bool
	fresh                                  int
	toolErrType                            string
	toolErrStreak                          int
}

type engineAttention struct {
	turn   string
	code   string
	reason string
	abort  bool
	active *TurnRef
}

const (
	watchSleepJumpThreshold       = 30 * time.Second
	watchStallAbortTimeout        = 15 * time.Minute
	watchToolErrorStreakThreshold = 5
	watchMaxTurnDuration          = 45 * time.Minute
)

// checkWatchSleepJump detects host suspend/hibernate gaps between consecutive
// poll ticks (> 30s) and resets active turn-watch silence watermarks so
// Windows/macOS sleep recovery does not trigger false stall alarms or aborts.
func (sp *Super) checkWatchSleepJump(now time.Time) bool {
	if sp == nil {
		return false
	}
	sp.watchTickMu.Lock()
	prev := sp.watchLastTick
	sp.watchLastTick = now
	sp.watchTickMu.Unlock()
	if prev.IsZero() {
		return false
	}
	// Compare wall-clock delta (Round(0) strips monotonic reading so OS sleep
	// is always captured even on platforms where monotonic clocks pause).
	wallDelta := now.Round(0).Sub(prev.Round(0))
	monoDelta := now.Sub(prev)
	if wallDelta <= watchSleepJumpThreshold && monoDelta <= watchSleepJumpThreshold {
		return false
	}
	if err := sp.resetTurnWatchSilence(now, max(wallDelta, monoDelta)); err != nil {
		log.Printf("engine watch sleep reset: %v", err)
	}
	return true
}

func (sp *Super) resetTurnWatchSilence(now time.Time, sleepDelta time.Duration) error {
	if sp == nil || sp.db == nil {
		return nil
	}
	ms := now.UnixMilli()
	shiftMs := max(int64(0), sleepDelta.Milliseconds())
	_, err := sp.db.Exec(`UPDATE engine_turn_watch
 SET started_at=min(?, started_at+?), event_at=max(event_at,?), probe_at=max(probe_at,?), checked_at=max(checked_at,?)
 WHERE phase='active'`, ms, shiftMs, ms, ms, ms)
	return err
}

func (sp *Super) abortStalledTurn(ctx context.Context, w Worker, attn *engineAttention) {
	if sp == nil || sp.s == nil || attn == nil || !attn.abort || attn.active == nil {
		return
	}
	abortCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	opID := "interrupt/stall/" + w.HandleID + "/" + attn.turn
	if err := sp.s.engineCall(abortCtx, w, "interrupt", opID, *attn.active, nil, nil); err != nil {
		log.Printf("engine watch auto-abort %s (%s): %v", w.Name, attn.turn, err)
	}
}

// watchEngineDB performs the SQLite reads/updates for turn watching without
// requiring sp.mu. If an attention notice should be emitted, it returns the
// attention payload for the caller to apply under sp.mu.
func (sp *Super) watchEngineDB(w Worker, snap *SessionSnapshot, now time.Time) (*engineAttention, error) {
	if w.Stopped || w.Ended || w.AttemptID == "" {
		return nil, nil
	}
	ms := now.UnixMilli()
	if snap != nil {
		if snap.SessionRef != w.engineRef() || snap.Closed {
			return nil, nil
		}
		if active := snap.ActiveTurn; active != nil {
			if active.SessionRef != w.engineRef() {
				return nil, nil
			}
			if _, err := sp.db.Exec(`INSERT INTO engine_turn_watch(attempt_id,turn_id,started_at,seq)
 VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, w.AttemptID, active.TurnID, ms, snap.Sequence); err != nil {
				return nil, err
			}
		}
	}
	rdb := sp.readDB()
	if rdb == nil {
		return nil, nil
	}
	var a turnWatch
	err := rdb.QueryRow(`SELECT turn_id,phase,seq,started_at,event_at,probe_at,report_at,checked_at,tool,fresh,tool_err_type,tool_err_streak,
 EXISTS(SELECT 1 FROM task_requests WHERE attempt_id=?1 AND status='open'),
 EXISTS(SELECT 1 FROM task_events WHERE attempt_id=?1 AND audit_only=0 AND kind='report_result'),
 EXISTS(SELECT 1 FROM task_events WHERE attempt_id=?1 AND audit_only=0 AND kind='report_progress'
 AND seq>coalesce((SELECT report_seq FROM engine_deliveries WHERE attempt_id=?1 AND after_seq<watch.seq ORDER BY after_seq DESC,rowid DESC LIMIT 1),0))
 FROM engine_turn_watch watch JOIN tasks t ON t.latest_attempt_id=watch.attempt_id
 WHERE watch.attempt_id=?1 AND t.schedule_state NOT IN ('terminal','queued')
 ORDER BY seq DESC,watch.rowid DESC LIMIT 1`, w.AttemptID).Scan(&a.turn, &a.phase, &a.seq, &a.started, &a.event, &a.probe, &a.report, &a.checked, &a.tool, &a.fresh, &a.toolErrType, &a.toolErrStreak, &a.blocked, &a.result, &a.progress)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || a.result {
		return nil, err
	}
	last := max(a.event, a.started)
	if snap != nil {
		if snap.Sequence < a.seq {
			return nil, nil
		}
		a.blocked = a.blocked || len(snap.Pending) > 0
		switch a.phase {
		case "empty":
			// Only later, caught-up snapshots count. A subsequent turn supersedes this boundary.
			if snap.ActiveTurn != nil || snap.Sequence != a.seq || a.blocked || ms <= max(a.event, a.probe) {
				if ms > a.probe {
					_, err = sp.db.Exec("UPDATE engine_turn_watch SET probe_at=?,fresh=0 WHERE attempt_id=? AND turn_id=?", ms, w.AttemptID, a.turn)
				}
				return nil, err
			}
			a.fresh = min(2, a.fresh+1)
		case "active":
			if snap.ActiveTurn == nil || snap.ActiveTurn.TurnID != a.turn {
				return nil, nil
			}
		}
		if ms-last >= 120000 && a.checked < last {
			a.checked = ms
		}
		if _, err = sp.db.Exec(`UPDATE engine_turn_watch SET probe_at=?,checked_at=?,fresh=? WHERE attempt_id=? AND turn_id=?`, ms, a.checked, a.fresh, w.AttemptID, a.turn); err != nil {
			return nil, err
		}
	}
	if snap != nil && snap.Sequence > a.seq {
		// The server has advanced beyond the drained event page.
		return nil, nil
	}
	if a.phase == "empty" {
		if snap == nil || a.fresh < 2 || a.blocked {
			return nil, nil
		}
		reason := "已完成但没有正式结论"
		if a.progress {
			reason = "只收到进度，未收到正式结论"
		}
		return &engineAttention{turn: a.turn, code: "empty", reason: reason + "，请核对结果"}, nil
	}
	// Snapshots can carry native progress with no persisted event (e.g.
	// command output), or a sibling tool still running after another ended.
	if snap != nil {
		a.tool = a.tool || snap.ActiveTools > 0
		if snap.RecentProgress && a.toolErrStreak < watchToolErrorStreakThreshold {
			return nil, nil
		}
	}
	silentMs := ms - max(last, a.report)
	// If silent for >= 15 minutes with no active approval request and no active
	// tool call, auto-abort the wedged turn and wake Router with turn_stalled.
	if silentMs >= watchStallAbortTimeout.Milliseconds() && snap != nil && snap.ActiveTurn != nil && !a.blocked && !a.tool && !snap.RecentProgress {
		active := *snap.ActiveTurn
		return &engineAttention{
			turn:   a.turn,
			code:   "turn_stalled",
			reason: "活动轮静默超过 15 分钟且无活跃工具或审批，已自动中止（turn_stalled）",
			abort:  true,
			active: &active,
		}, nil
	}
	// Hard wall-clock duration guard for active non-blocked turns (covers live
	// tool/edit loops where events keep arriving and reset silence timers).
	if a.started > 0 && ms-a.started >= watchMaxTurnDuration.Milliseconds() && snap != nil && snap.ActiveTurn != nil && !a.blocked {
		return &engineAttention{
			turn:   a.turn,
			code:   "turn_timeout",
			reason: fmt.Sprintf("活动轮已持续运行超过 %d 分钟（非等待审批），请核查是否陷入死循环（turn_timeout）", int(watchMaxTurnDuration/time.Minute)),
		}, nil
	}
	// Consecutive same-type tool error guard (resets to 0 on any tool success).
	if !a.blocked && a.toolErrStreak >= watchToolErrorStreakThreshold {
		toolKind := a.toolErrType
		if toolKind == "" {
			toolKind = "tool"
		}
		return &engineAttention{
			turn:   a.turn,
			code:   "tool_error_loop",
			reason: fmt.Sprintf("同类工具（%s）连续失败 %d 次，疑似陷入死循环，请介入核查（tool_error_loop）", toolKind, a.toolErrStreak),
		}, nil
	}
	if ms-last < 120000 {
		return nil, nil
	}
	// A normal events+snapshot poll is already a probe. Failed probes never
	// advance probe_at or authorize a retry, interrupt, or model change.
	if a.checked < last || (snap == nil && ms-a.checked >= 120000) {
		if _, err = sp.db.Exec("UPDATE engine_turn_watch SET checked_at=? WHERE attempt_id=? AND turn_id=?", ms, w.AttemptID, a.turn); err != nil {
			return nil, err
		}
		if a.checked < last {
			return nil, nil
		}
	}
	if silentMs < 600000 {
		return nil, nil
	}
	reason := "活动轮无新事件"
	switch {
	case snap == nil:
		reason = "节点离线或探测失败"
	case a.blocked:
		reason = "任务阻塞，等待答复"
	case a.tool:
		reason = "工具仍在运行"
	}
	return &engineAttention{turn: a.turn, code: "silent", reason: reason + "，10 分钟未见新进展，任务未中止"}, nil
}

func (sp *Super) watchEngine(w *Worker, snap *SessionSnapshot, now time.Time) error {
	attn, err := sp.watchEngineDB(*w, snap, now)
	if err != nil || attn == nil {
		return err
	}
	return sp.recordAttention(*w, attn.turn, attn.code, attn.reason)
}

// Event reads may fail independently from the snapshot RPC. Once a turn
// has been quiet for two minutes, also try the snapshot directly, with
// a short budget and no control-plane operation.
func (sp *Super) probeQuiet(ctx context.Context, w Worker) *SessionSnapshot {
	rdb := sp.readDB()
	if rdb == nil {
		return nil
	}
	var due bool
	now := time.Now().UnixMilli()
	err := rdb.QueryRow(`SELECT phase='active' AND max(started_at,event_at,checked_at,probe_at)<=?
 FROM engine_turn_watch WHERE attempt_id=? ORDER BY seq DESC,rowid DESC LIMIT 1`, now-120000, w.AttemptID).Scan(&due)
	if err != nil || !due || ctx.Err() != nil {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var snap SessionSnapshot
	err = sp.s.engineCall(probe, w, "snapshot", "", nil, &snap, nil)
	if err != nil || snap.SessionRef != w.engineRef() {
		return nil
	}
	return &snap
}

func (sp *Super) watchUnavailable(w Worker, snap *SessionSnapshot) {
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() {
		sp.mu.Unlock()
		return
	}
	owner := *cur
	refSnap := sp.workerRefLocked(cur)
	sp.mu.Unlock()

	attn, err := sp.watchEngineDB(owner, snap, time.Now())
	if err != nil {
		log.Printf("engine watch: %v", err)
		return
	}
	if attn == nil {
		return
	}
	if attn.abort {
		sp.abortStalledTurn(context.Background(), owner, attn)
	}
	sp.mu.Lock()
	var attnWorker Worker
	hasCur := false
	if cur := sp.workerMatchesRefLocked(refSnap); cur != nil {
		attnWorker = *cur
		hasCur = true
	}
	sp.mu.Unlock()
	if hasCur {
		if err := sp.recordAttention(attnWorker, attn.turn, attn.code, attn.reason); err != nil {
			log.Printf("engine watch: %v", err)
		}
	}
}

// recordAttention persists an attention audit event, human notice, and router
// wake without holding sp.mu across SQLite I/O. Lock order is flushMu -> sp.mu.
func (sp *Super) recordAttention(w Worker, turn, code, reason string) error {
	if sp == nil || sp.db == nil {
		return nil
	}
	key := "attention/" + hashToken(w.AttemptID+"\x00"+turn+"\x00"+code)
	if rdb := sp.readDB(); rdb != nil {
		var sent bool
		if err := rdb.QueryRow("SELECT EXISTS(SELECT 1 FROM task_events WHERE scope_key=?)", key).Scan(&sent); err != nil || sent {
			return err
		}
	}
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.attentionLocked(w, turn, code, reason)
}

func (sp *Super) writeAttentionTx(key string, w Worker, seq int, now time.Time, raw []byte, e *Entry, data []byte) (bool, error) {
	if rdb := sp.readDB(); rdb != nil {
		var sent bool
		if err := rdb.QueryRow("SELECT EXISTS(SELECT 1 FROM task_events WHERE scope_key=?)", key).Scan(&sent); err != nil || sent {
			return false, err
		}
	}
	tx, err := sp.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO task_events(scope_key,event_id,task_id,attempt_id,request_id,seq,kind,audit_only,payload_json,created_at)
 SELECT ?1,?1,task_id,?2,'',0,'attempt_attention',1,?3,?4 FROM tasks WHERE task_id=?5 AND latest_attempt_id=?2 AND schedule_state NOT IN ('terminal','queued')
 ON CONFLICT(scope_key) DO NOTHING`, key, w.AttemptID, string(raw), now.UnixMilli(), w.TaskID)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.Exec(`INSERT INTO task_outbox(outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,payload_json,status,created_at)
 VALUES(?,?,?,'',?,'attempt_attention',?,'pending',?)`, key, w.TaskID, w.AttemptID, w.Thread, string(raw), now.UnixMilli()); err != nil {
		return false, err
	}
	if _, err = tx.Exec("INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)", e.ID, seq, now.Unix(), e.Thread, string(data)); err != nil {
		return false, err
	}
	if _, err = tx.Exec("INSERT INTO kv(k,v) VALUES('seq',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v", seq); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// Store the audit, human notice and router wake together. The stable key
// survives both repeated polling and a restart before the next Super flush.
// Caller holds flushMu and mu, in that order.
func (sp *Super) attentionLocked(w Worker, turn, code, reason string) error {
	if sp == nil || sp.db == nil || sp.st == nil {
		return nil
	}
	key := "attention/" + hashToken(w.AttemptID+"\x00"+turn+"\x00"+code)
	before := sp.st.Seq
	seq := before + 1
	rev := sp.snapshotRev.Load()
	sp.st.Seq = seq
	kind := normalizeEntryAgentKind(w.Kind)
	if kind == "" {
		if cur := sp.st.Workers[w.Name]; cur != nil {
			kind = normalizeEntryAgentKind(cur.Kind)
		}
	}
	summary := fmt.Sprintf("%s 待核：%s（任务 %s）", w.Name, reason, w.TaskID)
	now := time.Now()
	raw, _ := json.Marshal(map[string]string{"summary": summary, "turn_id": turn, "code": code})
	e := &Entry{ID: fmt.Sprintf("e%d", seq), Role: "event", Thread: w.Thread, Text: summary, At: now, Ref: w.Name, Tone: "blocked", Kind: kind}
	data, _ := json.Marshal(e)
	sp.mu.Unlock()
	committed, err := sp.writeAttentionTx(key, w, seq, now, raw, e, data)
	sp.mu.Lock()
	if err != nil || !committed {
		if sp.st.Seq == seq {
			sp.st.Seq = before
		}
		return err
	}
	ei := len(sp.st.Entries)
	for ei > 0 && idNum(sp.st.Entries[ei-1].ID) > int64(before) {
		ei--
	}
	sp.st.Entries = slices.Insert(sp.st.Entries, ei, e)
	if rev != sp.snapshotRev.Load() || sp.st.Seq != seq {
		sp.markKVDirtyLocked("seq")
	}
	if !sp.dirty {
		sp.st.trim()
	}
	sp.bumpNotebookRev()
	sp.queueNotifyEntryLocked(e.ID, e.Role, e.Text, e.Tone, nil, false)
	sp.wakeSubscribersLocked()
	return nil
}

func (sp *Super) scanMissingBindings() error {
	rdb := sp.readDB()
	if rdb == nil {
		return nil
	}
	rows, err := rdb.Query(`SELECT a.worker_name,a.attempt_id,a.task_id,t.thread_id,a.engine FROM task_attempts a
 JOIN tasks t ON t.latest_attempt_id=a.attempt_id AND a.task_id=t.task_id
 WHERE a.status='starting' AND a.ended_at=0 AND t.schedule_state NOT IN ('terminal','queued')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var cands []Worker
	for rows.Next() {
		var w Worker
		if err = rows.Scan(&w.Name, &w.AttemptID, &w.TaskID, &w.Thread, &w.Kind); err != nil {
			return err
		}
		cands = append(cands, w)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var missing []Worker
	sp.mu.Lock()
	for _, w := range cands {
		if bound := sp.st.Workers[w.Name]; bound == nil || bound.AttemptID != w.AttemptID {
			missing = append(missing, w)
		}
	}
	sp.mu.Unlock()
	for _, w := range missing {
		if err = sp.recordAttention(w, "", "binding", "启动记录缺少 Worker 绑定，请核对原请求，勿重复派单"); err != nil {
			return err
		}
	}
	return nil
}
