package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

const (
	defaultOfflineQueueTTL      = 24 * time.Hour
	defaultOfflineQueueDebounce = 5 * time.Second
	offlineClaimOrphanTTL       = 60 * time.Second
)

var offlineQueueSweepInterval = 30 * time.Second

const offlineQueueSchema = `
CREATE TABLE IF NOT EXISTS offline_queue (
 task_id TEXT PRIMARY KEY NOT NULL REFERENCES tasks(task_id),
 machine TEXT NOT NULL,
 request_id TEXT NOT NULL UNIQUE,
 payload_json TEXT NOT NULL,
 expires_at INTEGER NOT NULL,
 created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS offline_queue_machine ON offline_queue(machine, created_at, task_id);
CREATE TABLE IF NOT EXISTS node_attempt_ops (
 op_key TEXT PRIMARY KEY NOT NULL,
 task_id TEXT NOT NULL,
 machine TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'claimed',
 created_at INTEGER NOT NULL
);
`

type queuedSpawnPayload struct {
	Kind      string        `json:"kind,omitempty"`
	Cwd       string        `json:"cwd,omitempty"`
	Task      string        `json:"task"`
	Thread    string        `json:"thread"`
	Name      string        `json:"name,omitempty"`
	By        string        `json:"by,omitempty"`
	Machine   string        `json:"machine"`
	Model     string        `json:"model,omitempty"`
	Effort    string        `json:"effort,omitempty"`
	Args      []string      `json:"args,omitempty"`
	Subscribe bool          `json:"subscribe,omitempty"`
	Resume    string        `json:"resume,omitempty"`
	Identity  spawnIdentity `json:"identity"`
}

type queuedSpawnReceipt struct {
	TaskID    string
	Machine   string
	Thread    string
	ExpiresAt time.Time
}

func (sp *Super) offlineDebounce() time.Duration {
	if sp.offlineQueueDebounce > 0 {
		return sp.offlineQueueDebounce
	}
	return defaultOfflineQueueDebounce
}

func (sp *Super) isTargetMachineOffline(machine string) (offline bool, label string) {
	if machine == "" || sp.s == nil {
		return false, ""
	}
	if m, err := sp.s.fleet.machine(machine); err == nil {
		if m.Local || m.Online {
			return false, firstNonEmpty(m.Name, m.ID)
		}
		return true, firstNonEmpty(m.Name, m.ID)
	}
	for _, km := range sp.s.allMachines() {
		if km.ID == machine && !km.Local && !km.Online {
			return true, firstNonEmpty(km.Name, km.ID)
		}
	}
	return false, ""
}

// The serialized payload freezes the routing decision. Replay it even when the
// machine or role defaults have changed while the request was waiting.
func queuedSpawnReplay(db ledgerReader, id spawnIdentity, payload []byte) (queuedSpawnReceipt, error) {
	var r queuedSpawnReceipt
	var raw string
	var expires int64
	err := db.QueryRow("SELECT task_id,machine,payload_json,expires_at FROM offline_queue WHERE request_id=? OR task_id=?", id.RequestID, id.TaskID).
		Scan(&r.TaskID, &r.Machine, &raw, &expires)
	if err != nil {
		return r, err
	}
	var p queuedSpawnPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return r, err
	}
	if (id.Hash == "" && string(payload) != raw) || p.Identity.Hash != id.Hash || p.Identity.RequestID != id.RequestID ||
		p.Identity.TaskID != r.TaskID || p.Machine != r.Machine || (id.TaskID != "" && r.TaskID != id.TaskID) {
		return r, ErrReceiptConflict
	}
	r.Thread, r.ExpiresAt = p.Thread, time.UnixMilli(expires)
	return r, nil
}

func (sp *Super) enqueueOfflineSpawn(p queuedSpawnPayload, ttl time.Duration) (queuedSpawnReceipt, error) {
	if sp.db == nil || sp.ledger == nil {
		return queuedSpawnReceipt{}, errors.New("ledger unavailable")
	}
	if ttl <= 0 {
		ttl = defaultOfflineQueueTTL
	}
	if p.Thread == "" {
		p.Thread = mainThread
	}
	taskID := firstNonEmpty(p.Identity.TaskID, "t-"+hashToken(p.Identity.RequestID))
	p.Identity.TaskID = taskID
	contract := DispatchContractV1{
		HighImpact:        p.Identity.HighImpact,
		TaskID:            taskID,
		ThreadID:          p.Thread,
		Role:              "worker",
		ContractVersion:   1,
		Goal:              uniqueBrief(p.Task),
		Acceptance:        uniqueCriteria(p.Identity.Acceptance),
		ReviewOfTaskID:    p.Identity.ReviewOfTaskID,
		PermissionCeiling: p.Identity.PermissionCeiling,
	}
	if p.Identity.Identity != nil && p.Identity.Identity.ProjectID != "" {
		contract.ProjectID = p.Identity.Identity.ProjectID
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return queuedSpawnReceipt{}, err
	}
	var receipt queuedSpawnReceipt
	var created bool
	_, err = sp.ledger.transaction(func(tx *sql.Tx) (TaskReceipt, error) {
		old, err := queuedSpawnReplay(tx, p.Identity, raw)
		if !errors.Is(err, sql.ErrNoRows) {
			receipt = old
			return TaskReceipt{}, err
		}
		// A consumed or expired request cannot start a new TTL.
		key := "dispatch/" + p.Identity.RequestID
		if _, err := readTaskReceipt(tx, key); err == nil {
			return TaskReceipt{}, ErrTaskTransition
		} else if !errors.Is(err, sql.ErrNoRows) {
			return TaskReceipt{}, err
		}
		dispatched, err := dispatchInTx(tx, key, contract)
		if err != nil {
			return TaskReceipt{}, err
		}
		expires := time.UnixMilli(dispatched.CreatedAt).Add(ttl).UnixMilli()
		_, err = tx.Exec(`INSERT INTO offline_queue(task_id,machine,request_id,payload_json,expires_at,created_at)
 VALUES(?,?,?,?,?,?)`, taskID, p.Machine, p.Identity.RequestID, string(raw), expires, dispatched.CreatedAt)
		receipt = queuedSpawnReceipt{TaskID: taskID, Machine: p.Machine, Thread: p.Thread, ExpiresAt: time.UnixMilli(expires)}
		created = err == nil
		return dispatched, err
	})
	if err != nil {
		return queuedSpawnReceipt{}, err
	}
	if !created {
		return receipt, nil
	}
	_, label := sp.isTargetMachineOffline(p.Machine)
	sp.mu.Lock()
	sp.addEntryLocked("event", p.Thread, fmt.Sprintf("已入队（%s 离线，TTL %s）：%s", firstNonEmpty(label, p.Machine), ttl.Round(time.Second), clip(firstLine(p.Task), 120)), "collie", "info")
	_ = sp.saveLocked()
	sp.mu.Unlock()
	return receipt, nil
}

func (sp *Super) scheduleOfflineQueueWake(machineID string) {
	if sp == nil || machineID == "" || sp.db == nil {
		return
	}
	debounce := sp.offlineDebounce()
	sp.offlineWakeMu.Lock()
	defer sp.offlineWakeMu.Unlock()
	if sp.offlineWakeTimers == nil {
		sp.offlineWakeTimers = map[string]*time.Timer{}
	}
	if prev := sp.offlineWakeTimers[machineID]; prev != nil {
		prev.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(debounce, func() {
		sp.offlineWakeMu.Lock()
		if sp.offlineWakeTimers[machineID] == timer {
			delete(sp.offlineWakeTimers, machineID)
		}
		sp.offlineWakeMu.Unlock()
		sp.drainOfflineQueue(machineID)
	})
	sp.offlineWakeTimers[machineID] = timer
}

func (sp *Super) cancelOfflineQueueWake(machineID string) {
	if sp == nil || machineID == "" {
		return
	}
	sp.offlineWakeMu.Lock()
	defer sp.offlineWakeMu.Unlock()
	if prev := sp.offlineWakeTimers[machineID]; prev != nil {
		prev.Stop()
		delete(sp.offlineWakeTimers, machineID)
	}
}

func (sp *Super) cancelAllOfflineQueueWakes() {
	if sp == nil {
		return
	}
	sp.offlineWakeMu.Lock()
	defer sp.offlineWakeMu.Unlock()
	for id, t := range sp.offlineWakeTimers {
		t.Stop()
		delete(sp.offlineWakeTimers, id)
	}
}

func (sp *Super) releaseOrphanOfflineClaims(now time.Time) int {
	if sp == nil || sp.db == nil {
		return 0
	}
	cutoff := now.Add(-offlineClaimOrphanTTL).UnixMilli()
	res, err := sp.db.Exec(`DELETE FROM node_attempt_ops
 WHERE status='claimed' AND created_at<=?
   AND NOT EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=node_attempt_ops.task_id)`, cutoff)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}

func (sp *Super) sweepOfflineQueues(now time.Time) {
	if sp == nil || sp.db == nil || sp.ledger == nil || sp.s == nil {
		return
	}
	sp.expireOfflineQueue(now)
	sp.releaseOrphanOfflineClaims(now)
	rows, err := sp.readDB().Query(`SELECT DISTINCT machine FROM offline_queue WHERE expires_at>?`, now.UnixMilli())
	if err != nil {
		return
	}
	var machines []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil && id != "" {
			machines = append(machines, id)
		}
	}
	rows.Close()
	for _, machineID := range machines {
		if m, err := sp.s.fleet.machine(machineID); err == nil && m.Online {
			sp.drainOfflineQueue(machineID)
		}
	}
}

func (sp *Super) offlineQueueSweepLoop(ctx context.Context) {
	if sp == nil {
		return
	}
	interval := offlineQueueSweepInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sp.sweepOfflineQueues(time.Now())
		}
	}
}

func (sp *Super) drainOfflineQueue(machineID string) {
	if sp == nil || sp.db == nil || sp.ledger == nil || sp.s == nil || machineID == "" {
		return
	}
	muVal, _ := sp.offlineDrainLocks.LoadOrStore(machineID, &sync.Mutex{})
	drainMu := muVal.(*sync.Mutex)
	drainMu.Lock()
	defer drainMu.Unlock()
	now := time.Now()
	sp.expireOfflineQueue(now)
	sp.releaseOrphanOfflineClaims(now)
	if m, err := sp.s.fleet.machine(machineID); err != nil || !m.Online {
		return
	}
	type row struct {
		taskID    string
		payload   string
		expiresAt int64
	}
	rdb := sp.readDB()
	if rdb == nil {
		return
	}
	rows, err := rdb.Query(`SELECT task_id,payload_json,expires_at FROM offline_queue WHERE machine=? ORDER BY created_at ASC, task_id ASC`, machineID)
	if err != nil {
		return
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.taskID, &r.payload, &r.expiresAt); err == nil {
			list = append(list, r)
		}
	}
	rows.Close()
	nowMs := time.Now().UnixMilli()
	for _, item := range list {
		var p queuedSpawnPayload
		if err := json.Unmarshal([]byte(item.payload), &p); err != nil {
			_, _ = sp.db.Exec("DELETE FROM offline_queue WHERE task_id=?", item.taskID)
			continue
		}
		if item.expiresAt <= nowMs {
			sp.expireOfflineTask(item.taskID, machineID, p)
			continue
		}
		// Re-check node liveness before claiming.
		if m, err := sp.s.fleet.machine(machineID); err != nil || !m.Online {
			return
		}
		task, err := sp.ledger.GetTask(item.taskID)
		if err != nil || task.ScheduleState != ScheduleQueued {
			_, _ = sp.db.Exec("DELETE FROM offline_queue WHERE task_id=?", item.taskID)
			continue
		}
		opKey := "offline-launch/" + item.taskID
		res, err := sp.db.Exec(`INSERT INTO node_attempt_ops(op_key,task_id,machine,status,created_at)
 VALUES(?,?,?,'claimed',?) ON CONFLICT(op_key) DO NOTHING`, opKey, item.taskID, machineID, time.Now().UnixMilli())
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// Already claimed by a prior reconnect wave; do not double-launch.
			continue
		}
		// Re-verify online right after claim to guard rapid connect/disconnect flaps.
		if m, err := sp.s.fleet.machine(machineID); err != nil || !m.Online {
			_, _ = sp.db.Exec("DELETE FROM node_attempt_ops WHERE op_key=? AND status='claimed'", opKey)
			return
		}
		sp.spawnMu.Lock()
		wk, started, spawnErr := sp.spawn(p.Kind, p.Cwd, p.Task, p.Thread, p.Name, p.By, p.Machine, p.Model, p.Effort, p.Args, p.Subscribe, p.Resume, true, p.Identity)
		sp.spawnMu.Unlock()
		if spawnErr != nil {
			// If the machine flapped offline before any attempt was registered, release claim to retry next reconnect.
			var attempts int
			_ = rdb.QueryRow("SELECT count(*) FROM task_attempts WHERE task_id=?", item.taskID).Scan(&attempts)
			if attempts == 0 && (strings.Contains(spawnErr.Error(), "offline") || strings.Contains(spawnErr.Error(), "not connected")) {
				_, _ = sp.db.Exec("DELETE FROM node_attempt_ops WHERE op_key=? AND status='claimed'", opKey)
				return
			}
			_, _ = sp.db.Exec("UPDATE node_attempt_ops SET status='failed' WHERE op_key=?", opKey)
			_, _ = sp.db.Exec("DELETE FROM offline_queue WHERE task_id=?", item.taskID)
			_, _ = sp.ledger.TerminateTask("offline-failed/"+item.taskID, item.taskID)
			sp.Ingest("system", firstNonEmpty(p.Thread, mainThread), "collie", fmt.Sprintf("离线队列任务 %s 在 %s 回连后拉起失败：%v", item.taskID, machineID, spawnErr), "offline-fail/"+item.taskID, "", routerName)
			continue
		}
		_, _ = sp.db.Exec("UPDATE node_attempt_ops SET status='launched' WHERE op_key=?", opKey)
		_, _ = sp.db.Exec("DELETE FROM offline_queue WHERE task_id=?", item.taskID)
		go func(name, thread string, ch <-chan error) {
			if err := <-ch; err != nil {
				log.Printf("offline queued worker %s launch error: %v", name, err)
			}
		}(wk.Name, wk.Thread, started)
	}
}

func (sp *Super) expireOfflineQueue(now time.Time) {
	rdb := sp.readDB()
	if sp == nil || rdb == nil || sp.ledger == nil {
		return
	}
	rows, err := rdb.Query(`SELECT task_id,machine,payload_json FROM offline_queue WHERE expires_at<=? ORDER BY created_at ASC`, now.UnixMilli())
	if err != nil {
		return
	}
	type expired struct {
		taskID, machine, payload string
	}
	var list []expired
	for rows.Next() {
		var e expired
		if err := rows.Scan(&e.taskID, &e.machine, &e.payload); err == nil {
			list = append(list, e)
		}
	}
	rows.Close()
	for _, e := range list {
		var p queuedSpawnPayload
		_ = json.Unmarshal([]byte(e.payload), &p)
		sp.expireOfflineTask(e.taskID, e.machine, p)
	}
}

func (sp *Super) expireOfflineTask(taskID, machine string, p queuedSpawnPayload) {
	res, err := sp.db.Exec("DELETE FROM offline_queue WHERE task_id=?", taskID)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	if _, err := sp.ledger.TerminateTask("ttl-expired/"+taskID, taskID); err != nil && !errors.Is(err, ErrTaskTransition) && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("expire offline task %s: %v", taskID, err)
	}
	thread := firstNonEmpty(p.Thread, mainThread)
	msg := fmt.Sprintf("离线队列任务 %s（目标 %s）已超过 TTL 自动取消：%s", taskID, machine, clip(firstLine(p.Task), 120))
	sp.mu.Lock()
	sp.addEntryLocked("event", thread, msg, "collie", "warn")
	_ = sp.saveLocked()
	sp.mu.Unlock()
	sp.Ingest("system", thread, "collie", msg, "offline-ttl/"+taskID, "", routerName)
}

func (sp *Super) offlineQueueCount() int {
	rdb := sp.readDB()
	if rdb == nil {
		return 0
	}
	var n int
	_ = rdb.QueryRow("SELECT count(*) FROM offline_queue").Scan(&n)
	return n
}

func (sp *Super) cancelRouterRetryAndTimers() {
	sp.cancelAllOfflineQueueWakes()
}

var _ = context.Background
