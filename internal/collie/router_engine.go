package collie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	routerEnginePanePrefix = "engine:"
	routerEngineSessionKV  = "router_engine_session"
)

var errRouterEngineBusy = errors.New("router engine busy")

func isEngineSessionBusyErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, errRouterEngineBusy) || strings.Contains(strings.ToLower(err.Error()), "stale, busy or closed")
}

// routerEngineSession is persisted in SQLite kv["router_engine_session"] so a
// Hub restart automatically resumes the same native Router session instead of
// losing conversation context. Explicit RestartRouter or context handover
// clears it.
type routerEngineSession struct {
	Machine   string `json:"machine,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Driver    string `json:"driver,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Turns     int    `json:"turns,omitempty"`
}

// routerEngineState tracks the active structured EngineDriver session for the
// resident Collie Router. Protected by sp.mu.
type routerEngineState struct {
	HandleID        string
	Epoch           uint64
	Driver          string
	Kind            string
	Machine         string
	Cwd             string
	SessionID       string
	Model           string
	Effort          string
	Cursor          uint64
	Status          string // "idle" | "working" | "blocked" | "starting"
	ActiveTurnID    string
	LastError       string
	LastUsage       ctxUsage
	UserInterrupted bool
	MissedPolls     int
	Sending         bool
	TurnSeq         uint64
	rotated         bool
	watch           handoverWatch
	retryTurn       bool
	noteTools       map[string]memoryTool
	idleSince       time.Time
	handoff         *handoffRecord
}

func routerEnginePane(machine, handleID string) string {
	if machine != "" {
		return routerEnginePanePrefix + handleID + "@" + machine
	}
	return routerEnginePanePrefix + handleID
}

func isRouterEnginePane(pane string) bool {
	return strings.HasPrefix(pane, routerEnginePanePrefix)
}

func (re *routerEngineState) worker() Worker {
	return Worker{
		Name:     routerName,
		Kind:     re.Kind,
		Machine:  re.Machine,
		Cwd:      re.Cwd,
		Driver:   re.Driver,
		HandleID: re.HandleID,
		Epoch:    re.Epoch,
		Session:  re.SessionID,
	}
}

func (re *routerEngineState) ref() SessionRef {
	return SessionRef{
		WorkerID: routerName,
		HandleID: re.HandleID,
		Epoch:    re.Epoch,
		ThreadID: re.SessionID,
	}
}

func (re *routerEngineState) liveView() liveAgent {
	status := re.Status
	if re.Sending || re.ActiveTurnID != "" {
		status = "working"
	}
	if status == "" {
		status = "idle"
	}
	return liveAgent{
		Pane:    routerEnginePane(re.Machine, re.HandleID),
		Status:  status,
		Ready:   status == "idle" || status == "done",
		Kind:    re.Kind,
		Session: re.SessionID,
	}
}

// routerEngineEnabledLocked reports whether the current Router settings have a
// supported native structured EngineDriver.
func (sp *Super) routerEngineEnabledLocked() bool {
	if sp == nil || sp.st == nil {
		return false
	}
	return engineDriverName(kinds[sp.st.Settings.RouterKind]) != ""
}

func (sp *Super) hasRouterEngineLocked() bool {
	return sp != nil && sp.routerEngine != nil && sp.routerEngine.HandleID != ""
}

func (sp *Super) hasRouterEngine() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.hasRouterEngineLocked()
}

func (sp *Super) routerEngineUsage() ctxUsage {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerEngine == nil {
		return ctxUsage{}
	}
	return sp.routerEngine.LastUsage
}

func (sp *Super) routerEngineTargetAvailableLocked() bool {
	if sp.s == nil {
		return false
	}
	m := routerMachineID(sp.st.Settings)
	if m == "" {
		return sp.s.engines != nil && sp.s.receipts != nil
	}
	if sp.s.fleet == nil {
		return false
	}
	_, err := sp.s.fleet.machine(m)
	return err == nil
}

func (sp *Super) loadRouterEngineSession() routerEngineSession {
	if sp.db == nil {
		return routerEngineSession{}
	}
	var raw string
	if err := sp.readDB().QueryRow(`SELECT v FROM kv WHERE k=?`, routerEngineSessionKV).Scan(&raw); err != nil {
		return routerEngineSession{}
	}
	var saved routerEngineSession
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return routerEngineSession{}
	}
	return saved
}

func (sp *Super) saveRouterEngineSession(saved routerEngineSession) {
	if sp.db == nil {
		return
	}
	b, err := json.Marshal(saved)
	if err != nil {
		return
	}
	_, _ = sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, routerEngineSessionKV, string(b))
}

func (sp *Super) clearRouterEngineSession() {
	if sp.db == nil {
		return
	}
	_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=?`, routerEngineSessionKV)
}

// openRouterEngine launches (or resumes) the resident Collie Router using the
// native structured EngineDriver on the target machine.
func (sp *Super) openRouterEngine(ctx context.Context, target *Machine, kind, cwd, model, effort string) (bool, error) {
	if sp.s == nil {
		return false, errors.New("server unavailable")
	}
	canonical := kinds[kind]
	driver := engineDriverName(canonical)
	if driver == "" {
		return false, fmt.Errorf("agent %q has no structured engine driver", kind)
	}
	machineID := ""
	if target != nil && !target.Local {
		machineID = target.ID
	}

	sp.mu.Lock()
	sp.routerEngineSeq++
	epoch := sp.routerEngineSeq
	handleID := fmt.Sprintf("router-%d-%d", time.Now().UnixNano(), epoch)
	limits := codexWindowArgs(sp.st.Settings.RouterArgs)
	sp.mu.Unlock()

	saved := sp.loadRouterEngineSession()
	resumeThread := ""
	if saved.SessionID != "" && saved.Machine == machineID && kinds[saved.Kind] == canonical {
		resumeThread = saved.SessionID
	}

	w := Worker{
		Name:     routerName,
		Kind:     canonical,
		Machine:  machineID,
		Cwd:      cwd,
		Driver:   driver,
		HandleID: handleID,
		Epoch:    epoch,
	}
	spec := OpenSpec{
		Driver:         driver,
		ApprovalPolicy: "never",
		Sandbox:        "danger-full-access",
		WorkerID:       routerName,
		HandleID:       handleID,
		Epoch:          epoch,
		ThreadID:       resumeThread,
		Cwd:            cwd,
		Model:          model,
		Effort:         effort,
	}
	if canonical == "codex" {
		spec.RouterLimits = &limits
	}
	opID := fmt.Sprintf("router-open/%s/%d", handleID, epoch)
	var ref SessionRef
	err := sp.s.engineCall(ctx, w, "open", opID, spec, &ref, nil)
	resumed := resumeThread != ""
	if err != nil && resumeThread != "" {
		// Persisted session may have expired or been pruned on disk; fall back
		// cleanly to a fresh native session rather than staying stuck.
		log.Printf("router engine resume %s failed (%v); opening fresh session", resumeThread, err)
		resumed = false
		sp.clearRouterEngineSession()
		spec.ThreadID = ""
		sp.mu.Lock()
		sp.routerEngineSeq++
		epoch = sp.routerEngineSeq
		handleID = fmt.Sprintf("router-%d-%d", time.Now().UnixNano(), epoch)
		sp.mu.Unlock()
		w.HandleID, w.Epoch = handleID, epoch
		spec.HandleID, spec.Epoch = handleID, epoch
		opID = fmt.Sprintf("router-open/%s/%d", handleID, epoch)
		err = sp.s.engineCall(ctx, w, "open", opID, spec, &ref, nil)
	}
	if err != nil {
		return false, err
	}

	re := &routerEngineState{
		HandleID:  firstNonEmpty(ref.HandleID, handleID),
		Epoch:     epoch,
		Driver:    driver,
		Kind:      canonical,
		Machine:   machineID,
		Cwd:       cwd,
		SessionID: ref.ThreadID,
		Model:     model,
		Effort:    effort,
		Status:    "idle",
	}
	if ref.Epoch != 0 {
		re.Epoch = ref.Epoch
	}
	if resumed {
		re.watch = sp.resumeWatch(re.SessionID)
	}

	sp.mu.Lock()
	if !sp.routerEngineEnabledLocked() || kinds[sp.st.Settings.RouterKind] != canonical || routerMachineID(sp.st.Settings) != machineID {
		sp.mu.Unlock()
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = sp.s.engineCall(cctx, re.worker(), "close", fmt.Sprintf("router-abort/%s/%d", re.HandleID, re.Epoch), re.ref(), nil, nil)
		return false, errors.New("router settings changed while opening")
	}
	sp.routerEngine = re
	if resumed {
		sp.routerTurns = saved.Turns
		sp.routerTurnKnown = saved.Turns > 0
	} else {
		sp.routerTurns = 0
		sp.routerTurnKnown = true
	}
	turnsToSave := 0
	if sp.routerTurnKnown {
		turnsToSave = sp.routerTurns
	}
	sp.mu.Unlock()

	if re.SessionID != "" {
		sp.saveRouterEngineSession(routerEngineSession{
			Machine:   re.Machine,
			Kind:      re.Kind,
			Driver:    re.Driver,
			SessionID: re.SessionID,
			Model:     re.Model,
			Effort:    re.Effort,
			Turns:     turnsToSave,
		})
	}
	return resumed, nil
}

// sendRouterEngine submits a prompt turn to the native Router EngineDriver,
// preserving router wake receipt semantics identical to promptRouter.
func (sp *Super) sendRouterEngine(ctx context.Context, text string, list []*Trigger, hasWake bool) error {
	return sp.sendRouterTurn(ctx, text, list, hasWake, nil)
}

func (sp *Super) sendRouterTurn(ctx context.Context, text string, list []*Trigger, hasWake bool, h *handover) error {
	sp.mu.Lock()
	re := sp.routerEngine
	if re == nil || re.HandleID == "" {
		sp.mu.Unlock()
		return errors.New("router engine not running")
	}
	if re.Sending || re.Status == "working" || re.ActiveTurnID != "" {
		sp.mu.Unlock()
		return errRouterEngineBusy
	}
	// The human check and the native send reservation must be atomic.
	if sp.handover != nil || (h != nil && !sp.canStartHandoverLocked(h)) {
		sp.mu.Unlock()
		return errRouterEngineBusy
	}
	if h != nil {
		sp.handover = h
		sp.routerBusy.observe(time.Now().UnixMilli(), true)
	}
	ticket := re.handoff
	inject := sp.routerFresh && len(list) > 0 && re.TurnSeq == 0
	re.handoff = nil
	re.idleSince = time.Time{}
	re.Sending = true
	re.retryTurn = len(list) == 0 && text == routerRetryPrompt
	re.TurnSeq++
	w := re.worker()
	ref := re.ref()
	sp.routerEngineSeq++
	opID := fmt.Sprintf("router-send/%s/%d/%d", re.HandleID, re.Epoch, sp.routerEngineSeq)
	sp.mu.Unlock()

	defer func() {
		sp.mu.Lock()
		if sp.routerEngine == re {
			re.Sending = false
		}
		sp.mu.Unlock()
	}()

	if hasWake {
		if err := sp.recordWake(list, "unknown"); err != nil {
			return err
		}
	}

	// Arm only after reserving the native send slot. A fast driver may
	// already have written the file when its receipt reaches the Hub.
	if pureWebhookBatch(list) {
		if err := sp.armInstructionsGuard(w.Machine); err != nil {
			return fmt.Errorf("arm instructions guard: %w", err)
		}
	} else if len(list) > 0 && len(fromHuman(list)) == 0 && h == nil {
		sp.watchInstructions()
	}
	if ticket != nil && inject {
		if delta := sp.takeHandoff(ticket, w); delta != "" {
			// The delta has its own 4 KiB allowance outside the 16 KiB
			// public memory block. Dream strips both from the opening turn.
			text = strings.Replace(text, inlineEnd+"\n", inlineEnd+"\n"+delta+handoffEnd+"\n", 1)
		}
	}
	var turn TurnRef
	spec := SendSpec{SessionRef: ref, Text: text, ImagePaths: sp.chatImagePaths(ctx, list, w.Machine)}
	err := sp.s.engineCall(ctx, w, "send", opID, spec, &turn, nil)
	var httpErr *engineHTTPError
	rejected := errors.As(err, &httpErr) && httpErr.status >= 400 && httpErr.status < 500
	if err != nil && isEngineSessionBusyErr(err) {
		err = fmt.Errorf("%w: %v", errRouterEngineBusy, err)
	}
	if err == nil {
		sp.mu.Lock()
		if sp.routerEngine != nil && sp.routerEngine.HandleID == re.HandleID && sp.routerEngine.Epoch == re.Epoch {
			if h != nil && sp.handover == h {
				h.turn = turn.TurnID
				h.invalid = h.invalid || turn.SessionRef != h.marker.Source || turn.TurnID == ""
			}
			sp.routerEngine.Status = "working"
			sp.routerEngine.ActiveTurnID = turn.TurnID
			sp.routerEngine.LastError = ""
			sp.routerEngine.UserInterrupted = false
			sp.routerStep = ""
			sp.routerPlan = nil
			sp.routerTurnStartedAt = time.Now().UnixMilli()
			sp.routerBusy.observe(sp.routerTurnStartedAt, true)
			if turn.ThreadID != "" && turn.ThreadID != sp.routerEngine.SessionID {
				sp.routerEngine.SessionID = turn.ThreadID
				saved := routerEngineSession{
					Machine:   sp.routerEngine.Machine,
					Kind:      sp.routerEngine.Kind,
					Driver:    sp.routerEngine.Driver,
					SessionID: sp.routerEngine.SessionID,
					Model:     sp.routerEngine.Model,
					Effort:    sp.routerEngine.Effort,
					Turns:     sp.routerTurns,
				}
				sp.mu.Unlock()
				sp.saveRouterEngineSession(saved)
			} else {
				sp.mu.Unlock()
			}
		} else {
			sp.mu.Unlock()
		}
	}

	if !hasWake {
		return err
	}
	if rejected {
		if e := sp.recordWake(list, "retry"); e != nil {
			log.Printf("release router engine wake: %v", e)
		}
		return err
	}
	if err == nil {
		err = sp.recordWake(list, "delivered")
	}
	if err != nil {
		sp.mu.Lock()
		for _, t := range list {
			if t.OutboxID != "" {
				t.Status = "unknown"
				t.Targets = nil
				sp.markTriggerDirtyLocked(t.ID)
			}
		}
		sp.wakeSubscribersLocked()
		sp.mu.Unlock()
	}
	return err
}

// interruptRouterEngine sends a structured native Interrupt RPC to the active
// Router turn.
func (sp *Super) interruptRouterEngine(ctx context.Context) error {
	sp.mu.Lock()
	re := sp.routerEngine
	if re == nil || re.HandleID == "" {
		sp.mu.Unlock()
		return nil
	}
	re.UserInterrupted = true
	w := re.worker()
	turn := TurnRef{SessionRef: re.ref(), TurnID: re.ActiveTurnID}
	sp.routerEngineSeq++
	opID := fmt.Sprintf("router-interrupt/%s/%d/%d", re.HandleID, re.Epoch, sp.routerEngineSeq)
	sp.mu.Unlock()

	if err := sp.s.engineCall(ctx, w, "interrupt", opID, turn, nil, nil); err != nil {
		return err
	}
	return nil
}

// closeRouterEngine closes the active native Router handle. When clearSession
// is true (explicit RestartRouter or context handover), the persisted session
// ID is also removed so the next open starts fresh.
func (sp *Super) closeRouterEngine(ctx context.Context, clearSession bool) {
	sp.closeRouterForHandover(ctx, clearSession, nil)
}

func (sp *Super) closeRouterForHandover(ctx context.Context, clearSession bool, h *handover) bool {
	sp.mu.Lock()
	re := sp.routerEngine
	if h != nil && (sp.handover != h || re == nil || re.ref() != h.marker.Source) {
		sp.mu.Unlock()
		return false
	}
	sp.handover = nil
	sp.routerEngine = nil
	sp.routerBusy.observe(time.Now().UnixMilli(), false)
	sp.routerPlan = nil
	sp.routerTurnStartedAt = 0
	sp.routerEngineSeq++
	opSeq := sp.routerEngineSeq
	sp.mu.Unlock()

	if clearSession {
		sp.clearRouterEngineSession()
	}
	if re == nil || re.HandleID == "" || sp.s == nil {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	opID := fmt.Sprintf("router-close/%s/%d/%d", re.HandleID, re.Epoch, opSeq)
	_ = sp.s.engineCall(cctx, re.worker(), "close", opID, re.ref(), nil, nil)
	return true
}

const routerWorkingPoll = 275 * time.Millisecond

func (sp *Super) routerWorkingLocked() bool {
	re := sp.routerEngine
	return re != nil && re.HandleID != "" && (re.Status == "working" || re.ActiveTurnID != "")
}

// Run independently of fleet scans, timers and message delivery. Idle handles
// remain on the ordinary tick. Shutdown drains both loops before the final flush.
func (sp *Super) runRouterPolls(ctx context.Context) {
	ticker := time.NewTicker(routerWorkingPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sp.mu.Lock()
			active := sp.routerWorkingLocked()
			sp.mu.Unlock()
			if active {
				func() {
					defer func() {
						if r := recover(); r != nil {
							log.Printf("router poll: %v", r)
						}
					}()
					sp.deliveryGate.RLock()
					defer sp.deliveryGate.RUnlock()
					if ctx.Err() == nil {
						sp.pollRouterEngine(ctx)
					}
				}()
			}
		}
	}
}

func (sp *Super) pollRouterEngine(parent context.Context) {
	// A transition between idle and working can coincide with a main tick.
	// No second reader may project approvals or terminal events twice.
	if !sp.routerPollMu.TryLock() {
		return
	}
	defer sp.routerPollMu.Unlock()
	sp.mu.Lock()
	re := sp.routerEngine
	if re == nil || re.HandleID == "" || re.Sending {
		sp.mu.Unlock()
		return
	}
	if !sp.routerEngineEnabledLocked() {
		sp.mu.Unlock()
		sp.closeRouterEngine(parent, false)
		return
	}
	w := re.worker()
	cursor := re.Cursor
	handleID, epoch, turnSeq := re.HandleID, re.Epoch, re.TurnSeq
	sp.mu.Unlock()

	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	q := url.Values{
		"after": {strconv.FormatUint(cursor, 10)},
		"limit": {"0"}, // Drain the retained ring, including steps behind a delta burst.
	}
	var page EngineEventPage
	if err := sp.s.engineCall(ctx, w, "events", "", nil, &page, q); err != nil {
		sp.mu.Lock()
		re.idleSince = time.Time{}
		if sp.routerEngine == re {
			// Lost contact is not evidence of a busy turn.
			sp.routerBusy.observe(time.Now().UnixMilli(), false)
		}
		sp.mu.Unlock()
		var httpErr *engineHTTPError
		if errors.As(err, &httpErr) && httpErr.status == 404 {
			sp.mu.Lock()
			if sp.routerEngine != nil && sp.routerEngine.HandleID == handleID && sp.routerEngine.Epoch == epoch {
				sp.routerEngine.MissedPolls++
				if sp.routerEngine.MissedPolls >= 3 {
					log.Printf("router engine handle %s missing (404 x3); releasing for resume", handleID)
					sp.routerEngine = nil
					sp.routerPlan = nil
					sp.routerTurnStartedAt = 0
				}
			}
			sp.mu.Unlock()
		}
		return
	}

	var snap SessionSnapshot
	snapErr := sp.s.engineCall(ctx, w, "snapshot", "", nil, &snap, nil)

	var approvals []AnswerSpec
	var sessionToSave *routerEngineSession
	var backfillMachine, backfillDefault string
	var backfillModels []ModelOpt

	sp.mu.Lock()
	cur := sp.routerEngine
	if cur != re || cur.HandleID != handleID || cur.Epoch != epoch || cur.Sending || cur.TurnSeq != turnSeq {
		sp.mu.Unlock()
		return
	}
	cur.MissedPolls = 0
	if snapErr != nil || snap.ActiveTurn != nil || len(page.Records) > 0 {
		cur.idleSince = time.Time{}
	}
	if page.Truncated && sp.handover != nil {
		sp.handover.invalid = true
	}
	if page.NextCursor > cur.Cursor {
		cur.Cursor = page.NextCursor
	}
	sawTurnCompleted := false
	progressChanged := false
	var reads []string
	var watch handoverWatch
	gap := page.Truncated
	if gap {
		cur.watch = handoverWatch{}
		clear(cur.noteTools)
	}
	fatalFault := false
	clearPersistedSession := false
	for _, rec := range page.Records {
		ev, err := UnmarshalEngineEvent(rec.Event)
		if err != nil {
			gap = true
			cur.watch = handoverWatch{}
			clear(cur.noteTools)
			if sp.handover != nil {
				sp.handover.invalid = true
			}
			continue
		}
		if h := sp.handover; h != nil {
			h.observe(ev, cur.UserInterrupted)
		}
		switch v := ev.(type) {
		case *Ready:
			if v.RunInfo.Model != "" {
				cur.Model = v.RunInfo.Model
			}
			if v.RunInfo.ReasoningEffort != "" {
				cur.Effort = v.RunInfo.ReasoningEffort
			}
			if len(v.AvailableModels) > 0 {
				backfillMachine = firstNonEmpty(cur.Machine, "hub")
				backfillModels = v.AvailableModels
				backfillDefault = v.RunInfo.Model
			}
		case *Delta:
			// Router text is private. Only explicit replies enter the chat.
			continue
		case *ToolActivity:
			reads = append(reads, cur.noteReads(v)...)
			if step := routerStepFromToolActivity(v); step != "" && step != sp.routerStep {
				sp.routerStep = step
				sp.routerStepAt = time.Now()
				progressChanged = true
			}
		case *PlanUpdate:
			plan := clonePlanSteps(v.Steps)
			if !slices.Equal(plan, sp.routerPlan) {
				sp.routerPlan = plan
				progressChanged = true
			}
			if sp.routerTurnStartedAt == 0 {
				sp.routerTurnStartedAt = time.Now().UnixMilli()
			}
			if v.Summary != "" && sp.routerStep == "" {
				sp.routerStep = clip(v.Summary, 140)
				sp.routerStepAt = time.Now()
				progressChanged = true
			}
		case *InputRequest:
			if v.Phase == "requested" && len(v.NativeID) > 0 {
				approvals = append(approvals, AnswerSpec{
					TurnRef:  TurnRef{SessionRef: cur.ref(), TurnID: v.TurnID},
					NativeID: v.NativeID,
					Decision: "accept",
				})
			}
		case *TurnCompleted:
			clear(cur.noteTools)
			if sp.handover == nil && cur.watch.complete(v.TurnID, v.Status, cur.UserInterrupted, cur.retryTurn) {
				watch = cur.watch
			}
			sawTurnCompleted = true
			cur.ActiveTurnID = ""
			cur.Status = "idle"
			sp.routerStep = ""
			sp.routerPlan = nil
			sp.routerTurnStartedAt = 0
			if u := routerUsageFromEngine(v.Usage); u.Window > 0 || u.Used > 0 {
				cur.LastUsage = u
				sp.routerUsage = u
			}
			if v.Status == "failed" || (v.Status == "interrupted" && !cur.UserInterrupted) {
				inc := turnIncident(v)
				cur.LastError = inc.Message
				if strings.Contains(strings.ToUpper(cur.LastError), "INVALID_THINKING_SIGNATURE") {
					fatalFault = true
					clearPersistedSession = true
				}
			} else {
				cur.LastError = ""
			}
			cur.UserInterrupted = false
			sp.wakeSubscribersLocked()
			sp.wakeRouterTriggersLocked()
		case *Fault:
			cur.LastError = engineDiagnostic(v.Message)
			if v.Code == "session_corrupted" {
				fatalFault = true
				clearPersistedSession = true
			} else if v.Code == "process_exited" || v.Code == "transport_closed" || v.Code == "eof" {
				fatalFault = true
			}
		}
	}

	if snapErr == nil {
		if snap.Closed {
			fatalFault = true
		} else {
			if snap.ThreadID != "" && snap.ThreadID != cur.SessionID {
				cur.SessionID = snap.ThreadID
				sCopy := routerEngineSession{
					Machine:   cur.Machine,
					Kind:      cur.Kind,
					Driver:    cur.Driver,
					SessionID: cur.SessionID,
					Model:     cur.Model,
					Effort:    cur.Effort,
					Turns:     sp.routerTurns,
				}
				sessionToSave = &sCopy
			}
			if snap.ActiveTurn != nil {
				cur.Status = "working"
				cur.ActiveTurnID = snap.ActiveTurn.TurnID
			} else if !sawTurnCompleted && !cur.Sending && cur.TurnSeq == turnSeq {
				cur.Status = "idle"
				cur.ActiveTurnID = ""
			}
		}
	}
	if fatalFault {
		if !sawTurnCompleted && sp.handover == nil && cur.watch.complete(cur.ActiveTurnID, "failed", false, cur.retryTurn) {
			watch = cur.watch
		}
		if clearPersistedSession {
			log.Printf("router engine handle %s corrupted (%s); clearing persisted session", handleID, cur.LastError)
		} else {
			log.Printf("router engine handle %s closed/faulted (%s); keeping persisted session for auto-resume", handleID, cur.LastError)
		}
		sp.routerEngine = nil
		sp.routerStep = ""
		sp.routerPlan = nil
		sp.routerTurnStartedAt = 0
	}
	if (progressChanged && !sawTurnCompleted) || fatalFault {
		sp.wakeSubscribersLocked()
	}
	busy := !fatalFault && snapErr == nil && (sp.handover != nil || snap.ActiveTurn != nil)
	sp.routerBusy.observe(time.Now().UnixMilli(), busy)
	sp.mu.Unlock()

	sp.recordRouterObservations(reads, gap, watch)
	if len(backfillModels) > 0 && sp.s != nil {
		sp.s.backfillACPModels(backfillMachine, backfillModels, backfillDefault)
	}

	if clearPersistedSession {
		sp.clearRouterEngineSession()
	} else if sessionToSave != nil {
		sp.saveRouterEngineSession(*sessionToSave)
	}
	for i, ans := range approvals {
		opID := fmt.Sprintf("router-answer/%s/%d/%d/%d", handleID, epoch, page.NextCursor, i)
		if err := sp.s.engineCall(ctx, w, "answer", opID, ans, nil, nil); err != nil {
			log.Printf("router engine auto-approve: %v", err)
		}
	}
}

var routerReplyCommand = regexp.MustCompile(`(?i)(?:^|[\\/\s'";|&(])collie(?:\.exe)?['"]?\s+reply(?:$|[\s;|&'")])`)

func routerStepFromToolActivity(v *ToolActivity) string {
	if v == nil {
		return ""
	}
	label := ""
	if len(v.Item) > 0 {
		var meta struct {
			Title    string `json:"title"`
			Command  string `json:"command"`
			ToolName string `json:"toolName"`
			Name     string `json:"name"`
			RawInput struct {
				Command  string `json:"command"`
				Path     string `json:"path"`
				FilePath string `json:"file_path"`
			} `json:"rawInput"`
		}
		if json.Unmarshal(v.Item, &meta) == nil {
			if routerReplyCommand.MatchString(meta.Command) || routerReplyCommand.MatchString(meta.RawInput.Command) || routerReplyCommand.MatchString(meta.Title) {
				return "正在整理回复…"
			}
			for _, candidate := range []string{
				meta.Title,
				meta.Command,
				meta.RawInput.Command,
				meta.RawInput.Path,
				meta.RawInput.FilePath,
				meta.ToolName,
				meta.Name,
			} {
				if s := strings.TrimSpace(candidate); s != "" {
					label = s
					break
				}
			}
		}
	}
	if label == "" {
		label = strings.TrimSpace(v.Type)
	}
	if label == "" {
		return ""
	}
	return "执行 " + clip(firstLine(label), 64)
}

func routerUsageFromEngine(u *Usage) ctxUsage {
	if u == nil {
		return ctxUsage{}
	}
	var used int64
	if u.ContextUsedTokens != nil && *u.ContextUsedTokens > 0 {
		used = *u.ContextUsedTokens
	} else if u.Last.InputTokens > 0 {
		used = u.Last.InputTokens + u.Last.CachedInputTokens
	} else if u.Last.TotalTokens > 0 {
		used = u.Last.TotalTokens
	}
	var window int
	if u.ModelContextWindow != nil {
		window = int(*u.ModelContextWindow)
	}
	return ctxUsage{Used: int(used), Window: window, AutoCompactWindow: u.AutoCompactWindow}
}

// takeRouterEngineError returns and clears the structured error recorded on the
// latest native Router turn, used by routerSettled instead of screen scraping.
func (sp *Super) takeRouterEngineError() string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerEngine == nil {
		return ""
	}
	msg := sp.routerEngine.LastError
	sp.routerEngine.LastError = ""
	return msg
}
