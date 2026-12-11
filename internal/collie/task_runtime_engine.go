package collie

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"time"
)

func epochText(n uint64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatUint(n, 10)
}

// Replaying the exact stored OpenSpec recovers a response lost during a
// tunnel change. A negative transport result never authorizes a PTY fallback.
func (sp *Super) launchEngine(ctx context.Context, w Worker, bin string) error {
	sp.engineLaunchMu.Lock()
	defer sp.engineLaunchMu.Unlock()
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.Ended || cur.Stopped || !cur.LaunchPending {
		sp.mu.Unlock()
		return nil
	}
	sp.mu.Unlock()
	var ref SessionRef
	err := sp.s.engineCall(ctx, w, "open", "open/"+w.AttemptID, w.EngineOpen, &ref, nil)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if cur.Ended || cur.Stopped || sp.st.Workers[w.Name] != cur {
		return ErrTaskTransition
	}
	if err != nil {
		var he *engineHTTPError
		if errors.As(err, &he) && he.status < 500 {
			cur.LaunchPending = false
			cur.Ended = true
			cur.Status = "failed"
			cur.Note = err.Error()
			if e := sp.terminateWorkerLocked(cur); e != nil {
				return e
			}
		} else {
			cur.Status = "unconfirmed"
			if e := sp.recordAttemptAck(cur, "start", "unconfirmed", "", ""); e != nil {
				return e
			}
			sp.markWorkerDirtyLocked(w.Name)
			return nil
		}
		sp.markWorkerDirtyLocked(w.Name)
		return err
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
		sp.s.markCollieWorkerSession(cur.Kind, cur.Machine, cur.Session, "x:"+join("cx-"+cur.Session, cur.Machine))
	}
	sp.st.recordWorkerStart(cur, "started", "")
	sp.markKVDirtyLocked("worker_starts")
	sp.ingestLocked("system", cur.Thread, routerName, workerBrief(bin, cur), "brief/"+cur.AttemptID, cur.Name, cur.Name)
	sp.markWorkerDirtyLocked(cur.Name)
	return sp.saveLocked()
}

func (sp *Super) pollEngines(ctx context.Context) {
	sp.mu.Lock()
	var workers []Worker
	for _, w := range sp.st.Workers {
		if structuredDriver(w.Driver) && !w.Ended && !w.Stopped {
			workers = append(workers, *w)
		}
	}
	sp.mu.Unlock()
	for _, w := range workers {
		if ctx.Err() != nil {
			return
		}
		if w.Machine != "" {
			if _, err := sp.s.herdr.machine(w.Machine); err != nil {
				continue
			}
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := sp.pollEngine(c, w)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("engine %s: %v", w.Name, err)
		}
	}
}

func (sp *Super) pollEngine(ctx context.Context, w Worker) error {
	if w.LaunchPending {
		m, err := sp.s.herdr.machine(w.Machine)
		if err != nil {
			return err
		}
		return sp.launchEngine(ctx, w, sp.routerBinOn(m))
	}
	page, snap, err := sp.enginePage(ctx, w)
	if err != nil {
		return sp.engineUnavailable(w, err)
	}
	return sp.applyEnginePage(ctx, w, page, snap)
}

func (sp *Super) enginePage(ctx context.Context, w Worker) (page EngineEventPage, snap SessionSnapshot, err error) {
	var cursor uint64
	err = sp.db.QueryRow("SELECT coalesce(max(cursor),0) FROM engine_events WHERE machine=? AND handle_id=? AND epoch=?", w.Machine, w.HandleID, w.Epoch).Scan(&cursor)
	if err != nil {
		return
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
	sp.requestMu.Lock()
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() || cur.Ended || cur.Stopped {
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		return nil
	}
	err := sp.consumeEnginePageLocked(cur, page, snap)
	var list []*Trigger
	if err == nil {
		var card string
		var observed uint64
		err = sp.db.QueryRow(`SELECT coalesce(min(request_id),''),(SELECT coalesce(max(seq),0) FROM engine_events WHERE handle_id=?)
 FROM task_requests WHERE attempt_id=? AND status='open' AND native_request_id!=''`, w.HandleID, w.AttemptID).Scan(&card, &observed)
		if err != nil {
			sp.mu.Unlock()
			sp.requestMu.Unlock()
			return err
		}
		status := "idle"
		switch {
		case page.Done:
			status = "gone"
			err = sp.terminateWorkerLocked(cur)
			cur.Ended = err == nil
		case card != "":
			status = "blocked"
		case snap.ActiveTurn != nil:
			status = "working"
		}
		if cur.Status != status || cur.ApprovalID != card {
			cur.Status = status
			cur.ApprovalID = card
			sp.markWorkerDirtyLocked(w.Name)
			sp.wakeSubscribersLocked()
		}
		if !sp.st.Settings.Paused && status == "idle" && observed >= snap.Sequence {
			// One durable operation per trigger. A lost ACK cannot change its batch.
			for _, t := range sp.st.Triggers {
				if t.Status == "queued" && contains(t.Targets, w.Name) {
					if cur.FirstTurn == "queued" && t.Key != "brief/"+w.AttemptID {
						continue
					}
					task, e := sp.ledger.GetTask(cur.TaskID)
					if e != nil {
						err = e
						break
					}
					if task.ScheduleState == ScheduleTerminal && cur.FirstTurn != "queued" {
						key := "followup/" + t.ID
						var replay bool
						err = sp.db.QueryRow("SELECT EXISTS(SELECT 1 FROM engine_deliveries WHERE attempt_id=? AND trigger_id=?)", cur.AttemptID, t.ID).Scan(&replay)
						if err != nil {
							break
						}
						if !replay {
							err = sp.bindExistingSessionLocked(cur, t.Text, key)
						}
						if err != nil {
							break
						}
					}
					w = *cur
					list = []*Trigger{t}
					break
				}
			}
		}
	}
	sp.mu.Unlock()
	sp.requestMu.Unlock()
	if err == nil && len(list) > 0 {
		sp.deliverBound(ctx, w.Name, "", list, &w, w.Session)
	}
	return err
}

func (sp *Super) consumeEnginePageLocked(w *Worker, page EngineEventPage, snap SessionSnapshot) error {
	summary, err := sp.ledger.consumeEnginePage(*w, page, snap)
	if err == nil && summary != "" {
		sp.noteReportLocked(w, summary)
	}
	return err
}

func (sp *Super) engineUnavailable(w Worker, err error) error {
	var he *engineHTTPError
	if !errors.As(err, &he) || he.status != 404 {
		return err
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	cur := sp.st.Workers[w.Name]
	if cur != nil && cur.engineRef() == w.engineRef() && cur.AttemptID == w.AttemptID && !cur.Ended {
		if e := sp.terminateWorkerLocked(cur); e != nil {
			return e
		}
		cur.Ended = true
		cur.Status = "gone"
		cur.Note = err.Error()
		sp.markWorkerDirtyLocked(w.Name)
	}
	return err
}

func (sp *Super) engineSend(ctx context.Context, w Worker, key, triggerID, text string, first bool) error {
	// Pin the baseline before the child can run a report command. Transport
	// retries share the original baseline, including across a Hub restart.
	if _, err := sp.db.Exec(`INSERT INTO engine_deliveries(op_id,attempt_id,trigger_id,after_seq,report_seq)
 SELECT ?,?,?,(SELECT coalesce(max(seq),0) FROM engine_events WHERE handle_id=?),coalesce(max(seq),0)
 FROM task_events WHERE attempt_id=? ON CONFLICT(op_id) DO NOTHING`, key, w.AttemptID, triggerID, w.HandleID, w.AttemptID); err != nil {
		return err
	}
	var turn TurnRef
	if err := sp.s.engineCall(ctx, w, "send", key, SendSpec{w.engineRef(), text}, &turn, nil); err != nil {
		return err
	}
	if turn.SessionRef != w.engineRef() {
		return ErrTaskTransition
	}
	if _, err := sp.db.Exec("INSERT INTO engine_prompts(handle_id,turn_id,text) VALUES(?,?,?) ON CONFLICT DO NOTHING", w.HandleID, turn.TurnID, text); err != nil {
		return err
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID {
		return ErrTaskTransition
	}
	if !first {
		if cur.FirstTurn == "" {
			cur.FirstTurn = "delivered"
			sp.markWorkerDirtyLocked(cur.Name)
		}
		return nil
	}
	return sp.confirmBriefLocked(cur, attemptReply{AttemptID: w.AttemptID, Session: w.Session, State: "confirmed"})
}

func (sp *Super) stopEngine(ctx context.Context, w Worker) error {
	sp.engineLaunchMu.Lock()
	defer sp.engineLaunchMu.Unlock()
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
	var snap SessionSnapshot
	err := sp.s.engineCall(ctx, w, "snapshot", "", nil, &snap, nil)
	if err != nil {
		var he *engineHTTPError
		if errors.As(err, &he) && he.status == 404 {
			return nil
		}
		return err
	}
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
	page, final, err := sp.enginePage(ctx, w)
	if err != nil {
		return err
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.engineRef() != w.engineRef() {
		return ErrTaskTransition
	}
	return sp.consumeEnginePageLocked(cur, page, final)
}

func (sp *Super) engineAnswer(ctx context.Context, w Worker, body workerAnswer, by string) error {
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
	spec, err := engineChoice(input, body.Choice)
	if err != nil {
		return err
	}
	if err = sp.s.engineCall(ctx, w, "answer", "answer/"+id, spec, nil, nil); err != nil {
		return err
	}
	return sp.answerApproval(card, by, body.Choice)
}
