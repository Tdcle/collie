package collie

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// The gate covers submission, receipt reconciliation, and updates of the
// in-memory queue. Worker brief receipts stay with their original owner.
type deliveryCheckpoint struct {
	WorkerRetries []string
	Seq           int
	AskedAt       time.Time
	AskedChat     bool
	TriggerIDs    []string
	WorkerAsked   map[string]time.Time
	RetryPane     string
	RetryAt       time.Time
	RetryChat     bool
	Retries       int
}

func (sp *Super) checkpointDeliveriesLocked() error {
	cp := &deliveryCheckpoint{Seq: sp.st.Seq, AskedAt: sp.routerAskedAt, AskedChat: sp.routerAskedChat, WorkerAsked: sp.workerAskedAt, RetryPane: sp.routerRetryPane, RetryAt: sp.routerRetryNextAt, RetryChat: sp.routerRetryWasChat, Retries: sp.routerRetries}
	for name := range sp.workerRetryTimers {
		cp.WorkerRetries = append(cp.WorkerRetries, name)
	}
	for _, t := range sp.lastRouter {
		cp.TriggerIDs = append(cp.TriggerIDs, t.ID)
	}
	sp.st.restart = cp
	sp.markKVDirtyLocked("restart_deliveries")
	return sp.flushSerialLocked()
}

// Restore before the server starts accepting requests. Clear the consumed
// checkpoint in SQLite so a later ordinary cold start cannot replay this turn.
func (sp *Super) restoreDeliveries() error {
	cp := sp.st.restart
	if cp == nil {
		return nil
	}
	sp.recoverySeq = cp.Seq
	sp.routerAskedAt, sp.routerAskedChat = cp.AskedAt, cp.AskedChat
	for _, id := range cp.TriggerIDs {
		t := sp.st.trigger(id)
		if t == nil {
			t = sp.historyTriggerLocked(id)
			if t == nil {
				return fmt.Errorf("restart: missing trigger %s", id)
			}
			sp.st.Triggers = append(sp.st.Triggers, t)
		}
		sp.lastRouter = append(sp.lastRouter, t)
	}
	if cp.WorkerAsked != nil {
		sp.workerAskedAt = cp.WorkerAsked
	}
	sp.routerRetryPane, sp.routerRetryNextAt, sp.routerRetryWasChat, sp.routerRetries = cp.RetryPane, cp.RetryAt, cp.RetryChat, cp.Retries
	sp.routerRetrying = !cp.RetryAt.IsZero()
	sp.restoredWorkerRetries = cp.WorkerRetries
	sp.st.restart = nil
	sp.markKVDirtyLocked("restart_deliveries")
	return sp.flush()
}

func (sp *Super) resumeDeliveryRetries() {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, name := range sp.restoredWorkerRetries {
		if w := sp.st.Workers[name]; w != nil && w.Status == "retrying" && !w.Ended && !w.Stopped {
			sp.scheduleWorkerRetryLocked(name, 0, w.LastError)
		}
	}
	sp.restoredWorkerRetries = nil
	if sp.routerRetrying && sp.routerRetryTimer == nil && sp.routerRetryPane != "" {
		sp.scheduleRouterRetryLocked(time.Until(sp.routerRetryNextAt), sp.routerRetryWasChat, sp.routerRetryPane)
	}
}

// Keep newer high-priority input from leapfrogging recovered work for the
// same receiver. Other machines can proceed while an offline node reconnects.
func (sp *Super) recoveryBatch(list []*Trigger) []*Trigger {
	if sp.recoverySeq == 0 {
		return list
	}
	var old []*Trigger
	for _, t := range list {
		if idNum(t.ID) <= int64(sp.recoverySeq) {
			old = append(old, t)
		}
	}
	if len(old) > 0 {
		return old
	}
	return list
}

// Returning the release function lets the updater keep the final snapshot
// stable through replaceBinary and exec, or resume service on an install error.
func (sp *Super) drainDeliveries() (func(), error) {
	sp.deliveryGate.Lock()
	sp.flushMu.Lock()
	sp.mu.Lock()
	release := func() { sp.mu.Unlock(); sp.flushMu.Unlock(); sp.deliveryGate.Unlock() }
	// State producers can still run during I/O. Freeze only after a clean pass.
	err := sp.checkpointDeliveriesLocked()
	for err == nil && sp.dirty {
		err = sp.checkpointDeliveriesLocked()
	}
	if err != nil {
		sp.st.restart = nil
		sp.markKVDirtyLocked("restart_deliveries")
		release()
		return nil, err
	}
	return release, nil
}

func isWorkerBusyForUpdate(w *Worker) bool {
	if w == nil || w.Ended || w.Stopped || w.Hibernating {
		return false
	}
	if w.LaunchPending || w.DeliveryPending {
		return true
	}
	switch w.Status {
	case "working", "starting", "retrying", "waiting", "blocked":
		return true
	default:
		return false
	}
}

func (sp *Super) routerBusyForUpdateLocked() (bool, string) {
	switch {
	case sp.routerLaunching:
		return true, "主脑正在启动"
	case sp.handover != nil:
		return true, "主脑正在交接上下文"
	case sp.dream != nil:
		return true, "主脑正在夜间整理记忆"
	case sp.routerRetrying:
		return true, "主脑正在重试回合"
	case !sp.routerAskedAt.IsZero():
		return true, "主脑有活跃回合"
	case len(sp.routerDelivering) > 0:
		return true, "主脑正在投递消息"
	}
	if re := sp.routerEngine; re != nil {
		if re.Sending || re.ActiveTurnID != "" || re.Status == "working" || re.Status == "starting" {
			return true, "主脑引擎正在执行回合"
		}
	}
	return false, ""
}

// isIdleForAutoUpdateLocked reports whether Hub has zero active tasks (no
// active router turn, no working/starting/retrying/waiting/blocked worker, no
// queued triggers, and no active local engine handles). Caller holds sp.mu.
func (sp *Super) isIdleForAutoUpdateLocked() (bool, string) {
	if busy, reason := sp.routerBusyForUpdateLocked(); busy {
		return false, reason
	}
	for _, w := range sp.st.Workers {
		if isWorkerBusyForUpdate(w) {
			return false, fmt.Sprintf("助手 %s 处于 %s 状态", w.Name, w.Status)
		}
	}
	for _, t := range sp.st.Triggers {
		if t != nil && t.Status == "queued" {
			return false, fmt.Sprintf("仍有待投递消息 %s", t.ID)
		}
	}
	if sp.s != nil && sp.s.engines != nil && sp.s.engines.ActiveWorkCount() > 0 {
		return false, "本机存在活跃引擎会话"
	}
	return true, ""
}

func (sp *Super) isIdleForAutoUpdate() (bool, string) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.isIdleForAutoUpdateLocked()
}

// isMachineIdleForUpdate reports whether a remote node has zero active workers,
// no active router turn hosted on it, and no queued triggers targeting workers
// on that machine.
func (sp *Super) isMachineIdleForUpdate(machineID string) (bool, string) {
	machineID = strings.TrimSpace(machineID)
	if machineID == "" {
		return sp.isIdleForAutoUpdate()
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	nodeWorkers := map[string]bool{}
	for _, w := range sp.st.Workers {
		if w == nil || w.Machine != machineID {
			continue
		}
		nodeWorkers[w.Name] = true
		if isWorkerBusyForUpdate(w) {
			return false, fmt.Sprintf("节点助手 %s 处于 %s 状态", w.Name, w.Status)
		}
	}
	if busy, reason := sp.routerBusyForUpdateLocked(); busy {
		if sp.routerActiveMachine == machineID || (sp.routerEngine != nil && sp.routerEngine.Machine == machineID) {
			return false, "节点承载活跃主脑：" + reason
		}
	}
	for _, t := range sp.st.Triggers {
		if t == nil || t.Status != "queued" {
			continue
		}
		for _, target := range t.Targets {
			if nodeWorkers[target] {
				return false, fmt.Sprintf("节点助手 %s 有待投递消息 %s", target, t.ID)
			}
		}
	}
	return true, ""
}

// isActiveRouterEngine reports whether (machineID, kind) matches the configured
// or currently running Collie router engine. Nil-safe.
func (sp *Super) isActiveRouterEngine(machineID, kind string) bool {
	canon := kinds[kind]
	if sp == nil || canon == "" {
		return false
	}
	norm := normalizeRoutedMachine(machineID)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st != nil {
		cfgM := normalizeRoutedMachine(sp.st.Settings.RouterMachine)
		cfgK := kinds[sp.st.Settings.RouterKind]
		if cfgM == norm && cfgK == canon {
			return true
		}
		if sp.routerActiveMachine != "" && normalizeRoutedMachine(sp.routerActiveMachine) == norm && cfgK == canon {
			return true
		}
	}
	if re := sp.routerEngine; re != nil {
		if normalizeRoutedMachine(re.Machine) == norm && kinds[re.Kind] == canon {
			return true
		}
	}
	return false
}

// isMachineEngineIdleForCLIUpgrade reports whether (machineID, kind) has zero
// active workers, no active router turn using that engine, no queued triggers
// targeting workers on that (machine, kind), and (for Hub) no active local
// engine handle for that kind. Nil-safe.
func (sp *Super) isMachineEngineIdleForCLIUpgrade(machineID, kind string) (bool, string) {
	canon := kinds[kind]
	if canon == "" {
		return false, "未知智能体类型"
	}
	norm := normalizeRoutedMachine(machineID)
	if sp == nil {
		return true, ""
	}
	label := firstNonEmpty(agentNames[canon], canon)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st != nil {
		targetWorkers := map[string]bool{}
		for _, w := range sp.st.Workers {
			if w == nil || normalizeRoutedMachine(w.Machine) != norm || kinds[w.Kind] != canon {
				continue
			}
			targetWorkers[w.Name] = true
			if isWorkerBusyForUpdate(w) {
				return false, fmt.Sprintf("助手 %s（%s）当前处于 %s 状态", w.Name, label, w.Status)
			}
		}
		matchesRouter := false
		if cfgM := normalizeRoutedMachine(sp.st.Settings.RouterMachine); cfgM == norm && kinds[sp.st.Settings.RouterKind] == canon {
			matchesRouter = true
		} else if sp.routerActiveMachine != "" && normalizeRoutedMachine(sp.routerActiveMachine) == norm && kinds[sp.st.Settings.RouterKind] == canon {
			matchesRouter = true
		} else if re := sp.routerEngine; re != nil && normalizeRoutedMachine(re.Machine) == norm && kinds[re.Kind] == canon {
			matchesRouter = true
		}
		if matchesRouter {
			if busy, reason := sp.routerBusyForUpdateLocked(); busy {
				return false, "主脑当前正在执行：" + reason
			}
			for _, t := range sp.st.Triggers {
				if t == nil || t.Status != "queued" {
					continue
				}
				if len(t.Targets) == 0 || contains(t.Targets, routerName) {
					return false, fmt.Sprintf("主脑有待投递消息 %s", t.ID)
				}
			}
		}
		for _, t := range sp.st.Triggers {
			if t == nil || t.Status != "queued" {
				continue
			}
			for _, target := range t.Targets {
				if targetWorkers[target] {
					return false, fmt.Sprintf("助手 %s（%s）有待投递消息 %s", target, label, t.ID)
				}
			}
		}
	}
	if norm == "" && sp.s != nil && sp.s.engines != nil && sp.s.engines.ActiveWorkCountForKind(canon) > 0 {
		return false, fmt.Sprintf("本机存在活跃的 %s 引擎会话", label)
	}
	return true, ""
}

// drainDeliveriesIfIdle atomically checks Hub idleness and checkpoints state
// under deliveryGate -> flushMu -> mu. If busy, all locks are released and a
// nil release function is returned along with the blocking reason.
func (sp *Super) drainDeliveriesIfIdle() (func(), string, error) {
	sp.deliveryGate.Lock()
	sp.flushMu.Lock()
	sp.mu.Lock()
	if idle, reason := sp.isIdleForAutoUpdateLocked(); !idle {
		sp.mu.Unlock()
		sp.flushMu.Unlock()
		sp.deliveryGate.Unlock()
		return nil, reason, nil
	}
	release := func() { sp.mu.Unlock(); sp.flushMu.Unlock(); sp.deliveryGate.Unlock() }
	err := sp.checkpointDeliveriesLocked()
	for err == nil && sp.dirty {
		err = sp.checkpointDeliveriesLocked()
	}
	if err != nil {
		sp.st.restart = nil
		sp.markKVDirtyLocked("restart_deliveries")
		release()
		return nil, "", err
	}
	return release, "", nil
}

// addAutoUpdateRestartTimer persists a one-shot --on-restart wake timer unless
// an identical enabled auto-update wake hook is already registered.
func (sp *Super) addAutoUpdateRestartTimer(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.mu.Lock()
	for _, t := range sp.st.Timers {
		if t != nil && t.Enabled && strings.TrimSpace(t.Spec) == "on-restart" && t.Owner == "auto-update" && strings.TrimSpace(t.Text) == text {
			id := t.ID
			sp.mu.Unlock()
			return id, nil
		}
	}
	t := &Timer{
		ID:      sp.st.nextID("m"),
		Spec:    "on-restart",
		Thread:  mainThread,
		Text:    text,
		Enabled: true,
		Owner:   "auto-update",
	}
	draft := &State{Seq: sp.st.Seq, Timers: []*Timer{t}}
	sp.mu.Unlock()
	err := saveStateDelta(sp.db, draft, &stateDelta{timers: map[string]bool{t.ID: true}, kv: map[string]bool{"seq": true}})
	sp.mu.Lock()
	if err == nil {
		sp.st.Timers = append(sp.st.Timers, t)
		sp.wakeSubscribersLocked()
	} else if sp.st.Seq == draft.Seq {
		sp.st.Seq--
	}
	sp.mu.Unlock()
	if err != nil {
		return "", err
	}
	return t.ID, nil
}

// removeTimerByID removes a previously registered timer (used when rolling back
// an abandoned auto-update restart hook).
func (sp *Super) removeTimerByID(id string) error {
	if id == "" {
		return nil
	}
	sp.flushMu.Lock()
	sp.timerMu.Lock()
	sp.mu.Lock()
	found := false
	for i, t := range sp.st.Timers {
		if t != nil && t.ID == id {
			sp.st.Timers = slices.Delete(sp.st.Timers, i, i+1)
			sp.deletedTimers = append(sp.deletedTimers, id)
			sp.dirty = true
			sp.wakeSubscribersLocked()
			found = true
			break
		}
	}
	sp.mu.Unlock()
	sp.timerMu.Unlock()
	sp.flushMu.Unlock()
	if !found {
		return nil
	}
	return sp.flush()
}
