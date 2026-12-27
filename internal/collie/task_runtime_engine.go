package collie

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"net/url"
	"strconv"
	"strings"
	"time"
)

const engineCursorSQL = "SELECT coalesce((SELECT cursor FROM engine_watermarks WHERE machine=? AND handle_id=? AND epoch=?),0)"

func epochText(n uint64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatUint(n, 10)
}

// Replaying the exact stored OpenSpec recovers a response lost during a
// tunnel change. A negative transport result never authorizes a PTY fallback.
func (sp *Super) launchEngine(ctx context.Context, w Worker) error {
	release := sp.slots.acquire(ctx, w, true)
	if release == nil {
		return ctx.Err()
	}
	defer release()
	return sp.launchReserved(ctx, w)
}
func (sp *Super) launchReserved(ctx context.Context, w Worker) error {

	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || (w.Generation != 0 && cur.Generation != w.Generation) || cur.Ended || cur.Stopped || !cur.LaunchPending || sp.workerStoppingLocked(cur) {
		sp.mu.Unlock()
		return nil
	}
	refSnap := sp.workerRefLocked(cur)
	sp.mu.Unlock()
	var ref SessionRef
	err := sp.s.engineCall(ctx, w, "open", "open/"+w.AttemptID, w.EngineOpen, &ref, nil)
	if err != nil {
		sp.s.cacheAvailableModelsFromOpenError(w.Machine, kinds[w.Kind], err)
	}
	if err != nil {
		var he *engineHTTPError
		hardQuota := startupQuotaExhausted(err.Error())
		if hardQuota || (errors.As(err, &he) && he.status < 500) {
			sp.mu.Lock()
			cur := sp.workerMatchesRefLocked(refSnap)
			if cur == nil || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
				sp.mu.Unlock()
				return ErrTaskTransition
			}
			owner := *cur
			sp.mu.Unlock()
			if hardQuota {
				err = fmt.Errorf("启动额度耗尽（quota_exceeded）: %w", err)
			} else if he.status == 429 {
				err = fmt.Errorf("HTTP 429: %w", err)
			}
			failSnap, e := sp.failEngineOperationUnlocked(owner, "open_rejected", err)
			if e != nil {
				return e
			}
			sp.mu.Lock()
			cur = sp.workerMatchesRefLocked(refSnap)
			if cur == nil || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
				sp.mu.Unlock()
				return ErrTaskTransition
			}
			sp.applyEngineFailureLocked(cur, failSnap)
			sp.markWorkerDirtyLocked(w.Name)
			sp.mu.Unlock()
			return err
		}
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) || sp.workerMatchesRefLocked(refSnap) != cur {
		return ErrTaskTransition
	}
	if err != nil {
		cur.Status = "unconfirmed"
		if e := sp.recordAttemptAck(cur, "start", "unconfirmed", "", ""); e != nil {
			return e
		}
		sp.markWorkerDirtyLocked(w.Name)
		return nil
	}
	if ref.WorkerID != w.Name || ref.HandleID == "" || ref.Epoch == 0 || ref.ThreadID == "" {
		return errors.New("invalid engine launch receipt")
	}
	cur.HandleID, cur.Epoch, cur.Session = ref.HandleID, ref.Epoch, ref.ThreadID
	if err = sp.recordAttemptAck(cur, "start", "confirmed", "", ref.ThreadID); err != nil {
		return err
	}
	cur.LaunchPending = false
	cur.EngineOpen = nil
	cur.Status = "waiting"
	if cur.SpawnedFresh {
		sp.s.markCollieWorkerSession(cur.Kind, cur.Machine, cur.Session, "x:"+cur.engineExternalID())
	}
	sp.st.recordWorkerStart(cur, "started", "")
	sp.markKVDirtyLocked("worker_starts")
	sp.ingestLocked("system", cur.Thread, routerName, cur.brief(), "brief/"+cur.AttemptID, cur.Name, cur.Name)
	sp.markWorkerDirtyLocked(cur.Name)
	return sp.saveLocked()
}

func (sp *Super) pollEngine(ctx context.Context, w Worker) error {
	if w.LaunchPending {
		return sp.launchReserved(ctx, w)
	}
	page, snap, err := sp.enginePage(ctx, w)
	if err != nil {
		return sp.engineUnavailable(w, page, err)
	}
	return sp.applyEnginePage(ctx, w, page, snap)
}

func (sp *Super) enginePage(ctx context.Context, w Worker) (page EngineEventPage, snap SessionSnapshot, err error) {
	var cursor uint64
	err = sp.db.QueryRow(engineCursorSQL, w.Machine, w.HandleID, w.Epoch).Scan(&cursor)
	if err != nil {
		return
	}
	defer func() {
		if err != nil && (page.Truncated || len(page.Records) == 0) {
			page = EngineEventPage{}
			return
		}
		next := cursor
		for i, r := range page.Records {
			if r.Cursor != next+1 && !(i == 0 && page.Truncated && r.Cursor > next) {
				err = errors.New("non-contiguous engine page")
				page = EngineEventPage{}
				return
			}
			next = r.Cursor
		}
		if page.NextCursor != next || page.more && next == cursor {
			err = errors.New("invalid engine cursor")
			page = EngineEventPage{}
			return
		}
		if page.Truncated && (snap.SessionRef != w.engineRef() || len(page.Records) == 0) {
			page = EngineEventPage{}
			err = errors.New("incomplete gap snapshot")
			return
		}
		page.after = &cursor
	}()
	if sp.s.nodeSupports(w.Machine, batchCap) {
		page, snap, err = sp.fetchBatch(ctx, w, cursor)
		var he *engineHTTPError
		if !errors.As(err, &he) || he.status != 404 {
			return
		}
		// Capability changed under an in-flight request. Confirm a missing
		// handle via the legacy route before counting this 404.
	}
	// Ask for the full retained window, including when the Hub was offline.
	if err = sp.s.engineCall(ctx, w, "events", "", nil, &page, url.Values{"after": {strconv.FormatUint(cursor, 10)}, "limit": {"0"}}); err != nil {
		return
	}
	if err = sp.s.engineCall(ctx, w, "snapshot", "", nil, &snap, nil); err != nil {
		return
	}
	if snap.SessionRef != w.engineRef() {
		err = errors.New("engine snapshot identity mismatch")
	}
	return
}

func (sp *Super) applyEnginePage(ctx context.Context, w Worker, page EngineEventPage, snap SessionSnapshot) error {
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || (w.Generation != 0 && cur.Generation != w.Generation) || cur.engineRef() != w.engineRef() || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
		sp.mu.Unlock()
		return nil
	}
	refSnap := sp.workerRefLocked(cur)
	cur.missedSnapshots = 0
	// The per-worker reservation serializes poll, answer and stop. The
	// transaction rechecks the cursor before applying a delayed page.
	owner := *cur
	sp.mu.Unlock()

	out, err := sp.consumeEnginePageUnlocked(owner, page, snap, false)
	if err != nil {
		return err
	}
	sp.acknowledgePage(ctx, w, page)

	// Perform all post-commit DB reads/updates without holding sp.mu so
	// SQLite IO never blocks unrelated Hub state readers or writers.
	roDB := sp.readDB()
	var attn *engineAttention
	var card string
	var observed uint64
	if !page.more {
		if !page.Done && (snap.ActiveTurn != nil || len(page.Records) == 0) {
			attn, err = sp.watchEngineDB(owner, &snap, time.Now())
			if err != nil {
				return err
			}
			if attn != nil && attn.abort {
				sp.abortStalledTurn(ctx, owner, attn)
			}
		}
		if err = roDB.QueryRow(`SELECT coalesce(min(request_id),''),coalesce((SELECT seq FROM engine_watermarks WHERE handle_id=?),0)
 FROM task_requests WHERE attempt_id=? AND status='open' AND native_request_id!=''`, w.HandleID, w.AttemptID).Scan(&card, &observed); err != nil {
			return err
		}
	}

	// Short lock: project pre-fetched results into memory and pick any queued trigger.
	sp.mu.Lock()
	if sp.workerMatchesRefLocked(refSnap) != cur || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
		sp.mu.Unlock()
		return nil
	}
	sp.projectEnginePageOutcomeLocked(cur, out)
	if page.more {
		sp.wakeEngineLocked(w.Name)
		sp.mu.Unlock()
		return nil
	}
	if attn != nil {
		if err = sp.attentionLocked(*cur, attn.turn, attn.code, attn.reason); err != nil {
			sp.mu.Unlock()
			return err
		}
	}
	status := "idle"
	switch {
	case page.Done:
		status = "gone"
		cur.Ended = true
	case card != "":
		status = "blocked"
	case snap.ActiveTurn != nil:
		status = "working"
	case cur.LastError != "":
		status = "error"
	}
	if cur.Status != status || cur.ApprovalID != card {
		cur.Status = status
		cur.ApprovalID = card
		sp.markWorkerDirtyLocked(w.Name)
		sp.wakeSubscribersLocked()
	}
	if cur.Ended {
		sp.cancelWorkerRetryLocked(cur.Name)
		sp.clearUnreachableWorkerQueueLocked(cur.Name)
	}
	var candidate *Trigger
	var curSnap Worker
	// A failed turn can leave its conversation open for a new attempt.
	if (status == "idle" || status == "error") && !snap.Closed && observed >= snap.Sequence {
		// One durable operation per trigger. A lost ACK cannot change its batch.
		for _, t := range sp.st.Triggers {
			if t.Status == "queued" && contains(t.Targets, w.Name) {
				if cur.FirstTurn == "queued" && t.Key != "brief/"+w.AttemptID {
					continue
				}
				// Claim before releasing mu for task binding and the native RPC.
				if t.Revocable {
					t.Revocable = false
					sp.markTriggerDirtyLocked(t.ID)
				}
				candidate = t
				curSnap = *cur
				break
			}
		}
	}
	sp.mu.Unlock()

	if candidate == nil {
		return nil
	}

	// Unlocked DB IO for follow-up trigger binding.
	task, err := sp.ledger.GetTask(curSnap.TaskID)
	if err != nil {
		return err
	}
	deliverWorker := curSnap
	if task.ScheduleState == ScheduleTerminal && curSnap.FirstTurn != "queued" {
		key := "followup/" + candidate.ID
		var replay bool
		if err = roDB.QueryRow("SELECT EXISTS(SELECT 1 FROM engine_deliveries WHERE attempt_id=? AND trigger_id=?)", curSnap.AttemptID, candidate.ID).Scan(&replay); err != nil {
			return err
		}
		if !replay {
			bound, err := sp.prepareExistingSessionBind(curSnap, candidate.Text, key)
			if err != nil {
				return err
			}
			sp.mu.Lock()
			if sp.workerMatchesRefLocked(refSnap) != cur || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
				sp.mu.Unlock()
				return nil
			}
			sp.applyExistingSessionBindLocked(cur, bound)
			deliverWorker = *cur
			sp.mu.Unlock()
			if err := sp.flush(); err != nil {
				return err
			}
		}
	}

	sp.deliverBound(ctx, deliverWorker.Name, "", []*Trigger{candidate}, &deliverWorker, deliverWorker.Session)
	return nil
}

func (sp *Super) applyRunProjectionLocked(w *Worker, actualModel, actualEffort string) {
	if (actualModel != "" && actualModel != w.ActualModel) || (actualEffort != "" && actualEffort != w.ActualEffort) {
		if actualModel != "" {
			w.ActualModel = actualModel
		}
		if actualEffort != "" {
			w.ActualEffort = actualEffort
		}
		w.Run = &[2]string{firstNonEmpty(w.ActualModel, w.Model), firstNonEmpty(w.ActualEffort, w.Effort)}
		sp.markWorkerDirtyLocked(w.Name)
	}
}

func (sp *Super) applyEngineFailureLocked(w *Worker, snap engineFailureSnap) {
	previous := w.LastError
	w.applyEngineFailure(snap)
	if w.LastError != "" && w.LastError != previous {
		delete(sp.workerAskedAt, w.Name)
		sp.st.recordWorkerStart(w, "failed", w.LastError)
		sp.markKVDirtyLocked("worker_starts")
		sp.markWorkerDirtyLocked(w.Name)
		sp.addEntryLocked("event", w.Thread, w.Name+" 执行异常："+w.LastError, w.Name, "error")
	}
	if w.Ended {
		sp.cancelWorkerRetryLocked(w.Name)
		sp.clearUnreachableWorkerQueueLocked(w.Name)
	}
}

type enginePageOutcome struct {
	summary      string
	actualModel  string
	actualEffort string
	failSnap     engineFailureSnap
}

func (sp *Super) backfillReadyModelsFromPage(owner Worker, page EngineEventPage) {
	if sp.s == nil || len(page.Records) == 0 {
		return
	}
	for _, rec := range page.Records {
		ev, err := UnmarshalEngineEvent(rec.Event)
		if err != nil {
			continue
		}
		if ready, ok := ev.(*Ready); ok && len(ready.AvailableModels) > 0 {
			sp.s.backfillACPModels(firstNonEmpty(owner.Machine, "hub"), ready.AvailableModels, ready.RunInfo.Model)
		}
	}
}

func (sp *Super) consumeEnginePageUnlocked(owner Worker, page EngineEventPage, snap SessionSnapshot, stopping bool) (enginePageOutcome, error) {
	// superStop reserves this worker through the final drain. Carry its intent
	// only on this copy, before the live worker is marked Stopped.
	owner.Stopped = stopping
	summary, err := sp.ledger.consumeEnginePage(owner, page, snap)
	if err != nil {
		return enginePageOutcome{}, err
	}
	sp.backfillReadyModelsFromPage(owner, page)
	out := enginePageOutcome{summary: summary}
	roDB := sp.readDB()
	if len(page.Records) > 0 && roDB != nil && owner.AttemptID != "" {
		_ = roDB.QueryRow("SELECT actual_model,actual_effort FROM task_attempts WHERE attempt_id=?", owner.AttemptID).Scan(&out.actualModel, &out.actualEffort)
	}
	if summary == "" && !stopping && (len(page.Records) > 0 || page.Done) {
		out.failSnap, err = readEngineFailure(roDB, owner.AttemptID)
		if err != nil {
			return enginePageOutcome{}, err
		}
	}
	return out, nil
}

func (sp *Super) projectEnginePageOutcomeLocked(w *Worker, out enginePageOutcome) {
	sp.applyRunProjectionLocked(w, out.actualModel, out.actualEffort)
	if out.summary != "" {
		sp.noteReportLocked(w, out.summary)
	} else if out.failSnap.found {
		sp.applyEngineFailureLocked(w, out.failSnap)
	}
}

func (sp *Super) failEngineOperationUnlocked(owner Worker, code string, cause error) (engineFailureSnap, error) {
	if err := sp.ledger.failEngineOperation(owner, code, cause); err != nil {
		return engineFailureSnap{}, err
	}
	return readEngineFailure(sp.readDB(), owner.AttemptID)
}

func (sp *Super) engineUnavailable(w Worker, page EngineEventPage, err error) error {
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || (w.Generation != 0 && cur.Generation != w.Generation) || cur.engineRef() != w.engineRef() || cur.AttemptID != w.AttemptID || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
		sp.mu.Unlock()
		return err
	}
	refSnap := sp.workerRefLocked(cur)
	owner := *cur
	sp.mu.Unlock()

	// A handle can disappear between fetching events and the snapshot.
	// Keep the actual outcome, but never reconcile cards from a missing snapshot.
	hasRecords := len(page.Records) > 0 && !page.Truncated
	var out enginePageOutcome
	if hasRecords {
		var e error
		out, e = sp.consumeEnginePageUnlocked(owner, EngineEventPage{Records: page.Records}, SessionSnapshot{}, false)
		if e != nil {
			return e
		}
	}

	sp.mu.Lock()
	cur = sp.workerMatchesRefLocked(refSnap)
	if cur == nil || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
		sp.mu.Unlock()
		return err
	}
	if hasRecords {
		sp.projectEnginePageOutcomeLocked(cur, out)
	}
	var he *engineHTTPError
	if !errors.As(err, &he) || he.status != 404 {
		cur.missedSnapshots = 0
		sp.mu.Unlock()
		return err
	}
	cur.missedSnapshots++
	if cur.missedSnapshots < 3 {
		sp.mu.Unlock()
		return err
	}
	owner = *cur
	sp.mu.Unlock()

	failSnap, e := sp.failEngineOperationUnlocked(owner, "handle_lost", err)
	if e != nil {
		return e
	}

	sp.mu.Lock()
	cur = sp.workerMatchesRefLocked(refSnap)
	if cur == nil || cur.Ended || cur.Stopped || sp.workerStoppingLocked(cur) {
		sp.mu.Unlock()
		return err
	}
	sp.applyEngineFailureLocked(cur, failSnap)
	cur.Ended, cur.Status, cur.Note = true, "gone", engineDiagnostic(err.Error())
	sp.cancelWorkerRetryLocked(w.Name)
	sp.clearUnreachableWorkerQueueLocked(w.Name)
	sp.markWorkerDirtyLocked(w.Name)
	sp.wakeSubscribersLocked()
	sp.mu.Unlock()
	return err
}

func (sp *Super) engineSend(ctx context.Context, w Worker, key, triggerID, text string, first bool) error {
	// Pin the baseline before the child can run a report command. Transport
	// retries share the original baseline, including across a Hub restart.
	res, err := sp.db.Exec(`INSERT INTO engine_deliveries(op_id,attempt_id,trigger_id,after_seq,report_seq)
 SELECT ?,?,?,coalesce((SELECT seq FROM engine_watermarks WHERE handle_id=?),0),coalesce(max(seq),0)
 FROM task_events WHERE attempt_id=? ON CONFLICT(op_id) DO NOTHING`, key, w.AttemptID, triggerID, w.HandleID, w.AttemptID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	q := url.Values{}
	if n == 0 && sp.s.nodeSupports(w.Machine, receiptCap) {
		q.Set("receiptOnly", "1")
	}
	var turn TurnRef
	if err := sp.s.engineCall(ctx, w, "send", key, SendSpec{SessionRef: w.engineRef(), Text: text}, &turn, q); err != nil {
		return err
	}
	if turn.SessionRef != w.engineRef() {
		return ErrTaskTransition
	}
	if _, err := sp.db.Exec("INSERT INTO engine_prompts(handle_id,turn_id,text) VALUES(?,?,?) ON CONFLICT DO NOTHING", w.HandleID, turn.TurnID, text); err != nil {
		return err
	}
	if _, err := sp.db.Exec(`INSERT INTO engine_turn_watch(attempt_id,turn_id,started_at,seq) SELECT ?,?,?,after_seq FROM engine_deliveries WHERE op_id=? ON CONFLICT DO NOTHING`, w.AttemptID, turn.TurnID, time.Now().UnixMilli(), key); err != nil {
		return err
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || (w.Generation != 0 && cur.Generation != w.Generation) || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() || cur.Stopped || cur.Ended || sp.workerStoppingLocked(cur) {
		return ErrTaskTransition
	}
	if !first {
		if cur.FirstTurn == "" {
			cur.FirstTurn = "delivered"
			sp.markWorkerDirtyLocked(cur.Name)
		}
		return nil
	}
	return sp.confirmBriefLocked(cur, "", w.Session)
}

func (sp *Super) stopEngine(ctx context.Context, w Worker) error {

	if w.HandleID == "" && w.EngineOpen != nil {
		// The persisted claim may already have started its child.
		var ref SessionRef
		if err := sp.s.engineCall(ctx, w, "open", "open/"+w.AttemptID, w.EngineOpen, &ref, nil); err != nil {
			return err
		}
		w.HandleID, w.Epoch, w.Session = ref.HandleID, ref.Epoch, ref.ThreadID
		if err := sp.recordAttemptAck(&w, "start", "confirmed", "", w.Session); err != nil {
			return err
		}
		sp.mu.Lock()
		if cur := sp.st.Workers[w.Name]; cur != nil && cur.AttemptID == w.AttemptID {
			cur.HandleID, cur.Epoch, cur.Session = w.HandleID, w.Epoch, w.Session
			cur.EngineOpen = nil
			cur.LaunchPending = false
			sp.markWorkerDirtyLocked(cur.Name)
		}
		sp.mu.Unlock()
	}
	// Preserve any outcome already emitted before this stop. Only the
	// subsequent interrupt/close drain is an intentional termination.
	before, snap, err := sp.drainPage(ctx, w, false)
	if err != nil {
		var he *engineHTTPError
		if errors.As(err, &he) && he.status == 404 {
			return nil
		}
		return err
	}
	if len(before.Records) > 0 || before.Done {
		sp.mu.Lock()
		cur := sp.st.Workers[w.Name]
		if cur == nil || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() {
			sp.mu.Unlock()
			return ErrTaskTransition
		}
		refSnap := sp.workerRefLocked(cur)
		owner := *cur
		sp.mu.Unlock()

		out, e := sp.consumeEnginePageUnlocked(owner, before, snap, false)
		if e != nil {
			return e
		}

		sp.mu.Lock()
		cur = sp.workerMatchesRefLocked(refSnap)
		if cur == nil {
			sp.mu.Unlock()
			return ErrTaskTransition
		}
		sp.projectEnginePageOutcomeLocked(cur, out)
		sp.mu.Unlock()
	}
	sp.acknowledgePage(ctx, w, before)
	if snap.ActiveTurn != nil {
		// Let the native turn acknowledge interruption before closing stdio.
		if err := sp.s.engineCall(ctx, w, "interrupt", "interrupt/"+w.HandleID+"/"+snap.ActiveTurn.TurnID, *snap.ActiveTurn, nil, nil); err == nil {
			until, cancel := context.WithTimeout(ctx, 3*time.Second)
			ticker := time.NewTicker(75 * time.Millisecond)
			for snap.ActiveTurn != nil && until.Err() == nil {
				select {
				case <-until.Done():
				case <-ticker.C:
				}
				var next SessionSnapshot
				if err := sp.s.engineCall(until, w, "snapshot", "", nil, &next, nil); err != nil {
					break
				}
				snap = next
			}
			ticker.Stop()
			cancel()
		}
	}
	if err = sp.s.engineCall(ctx, w, "close", "close/"+w.HandleID, w.engineRef(), nil, nil); err != nil {
		return err
	}
	page, final, err := sp.drainPage(ctx, w, true)
	if err != nil {
		return err
	}
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() {
		sp.mu.Unlock()
		return ErrTaskTransition
	}
	refSnap := sp.workerRefLocked(cur)
	owner := *cur
	sp.mu.Unlock()

	out, err := sp.consumeEnginePageUnlocked(owner, page, final, true)
	if err != nil {
		return err
	}

	sp.mu.Lock()
	cur = sp.workerMatchesRefLocked(refSnap)
	if cur == nil {
		sp.mu.Unlock()
		return ErrTaskTransition
	}
	sp.projectEnginePageOutcomeLocked(cur, out)
	sp.mu.Unlock()

	sp.acknowledgePage(ctx, w, page)
	return nil
}

func (sp *Super) engineAnswer(ctx context.Context, w Worker, body workerAnswer, by string, isHuman bool) error {
	id := body.RequestID
	if id == "" {
		var n int
		if err := sp.db.QueryRow("SELECT count(*),coalesce(min(request_id),'') FROM task_requests WHERE attempt_id=? AND status='open' AND native_request_id!=''", w.AttemptID).Scan(&n, &id); err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("select one of %d open native requests by request_id", n)
		}
	}
	card, err := sp.ledger.GetRequest(id)
	if err != nil {
		return err
	}
	if card.AttemptID != w.AttemptID || card.Status != "open" || body.RequestID != "" && card.Version != body.Version {
		return ErrRequestVersion
	}
	var raw []byte
	err = sp.db.QueryRow("SELECT event FROM engine_inputs WHERE request_id=? AND handle_id=? AND epoch=?", id, w.HandleID, w.Epoch).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRequestVersion
	}
	if err != nil {
		return err
	}
	e, err := UnmarshalEngineEvent(raw)
	if err != nil {
		return err
	}
	input, ok := e.(*InputRequest)
	if !ok || input.SessionRef != w.engineRef() {
		return ErrRequestVersion
	}
	isApproval := card.Kind == "approval" || input.Method == codexApproval || (input.Method == acpPermission && !isACPInteractionParams(input.Params))
	if isApproval && !isHuman {
		if isPersistentApprovalChoice(input, body.Choice) {
			return fmt.Errorf("%w: router CLI cannot grant %q; only a human browser session may grant persistent/session-wide approvals", errHumanApprovalOnly, strings.TrimSpace(body.Choice))
		}
		if isRejectionApprovalChoice(input, body.Choice) && strings.TrimSpace(body.Reason) == "" {
			return errors.New("router declining or cancelling an approval requires --reason \"<alternative direction>\"")
		}
	}
	spec, err := engineChoiceFor(input, body.Choice, isHuman)
	if err != nil {
		return err
	}
	if err = sp.s.engineCall(ctx, w, "answer", "answer/"+id, spec, nil, nil); err != nil {
		return err
	}
	reason := strings.TrimSpace(body.Reason)
	recorded := body.Choice
	if reason != "" {
		recorded = body.Choice + " (reason: " + reason + ")"
	}
	if err := sp.answerApproval(card, by, recorded); err != nil {
		return err
	}
	if isApproval && reason != "" && isRejectionApprovalChoice(input, body.Choice) {
		sp.mu.Lock()
		if cur := sp.st.Workers[w.Name]; cur != nil && !cur.Ended && !cur.Stopped && cur.AttemptID == w.AttemptID {
			sp.ingestLocked("router", firstNonEmpty(cur.Thread, mainThread), routerName,
				"[Approval declined] Reason / alternative direction: "+reason,
				"approval-reason/"+id, cur.Name, cur.Name)
		}
		sp.mu.Unlock()
	}
	return nil
}

func (sp *Super) drainPage(ctx context.Context, w Worker, stopping bool) (EngineEventPage, SessionSnapshot, error) {
	for {
		page, snap, err := sp.enginePage(ctx, w)
		if err != nil || !page.more {
			return page, snap, err
		}
		sp.mu.Lock()
		cur := sp.st.Workers[w.Name]
		if cur == nil || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() {
			sp.mu.Unlock()
			return page, snap, ErrTaskTransition
		}
		refSnap := sp.workerRefLocked(cur)
		owner := *cur
		sp.mu.Unlock()

		out, e := sp.consumeEnginePageUnlocked(owner, page, snap, stopping)
		if e != nil {
			return page, snap, e
		}

		sp.mu.Lock()
		cur = sp.workerMatchesRefLocked(refSnap)
		if cur == nil {
			sp.mu.Unlock()
			return page, snap, ErrTaskTransition
		}
		sp.projectEnginePageOutcomeLocked(cur, out)
		sp.mu.Unlock()
	}
}
