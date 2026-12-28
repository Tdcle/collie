package collie

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Serialize captures, trusted editor saves and compare/restore. Only sample
// gen under Super.mu. Never hold Super.mu for guard filesystem or SQLite I/O.
type instructionsGuard struct {
	mu      sync.Mutex
	gen     atomic.Uint64
	pending *instructionsSnapshot
	passive *instructionsSnapshot
}

type instructionsSnapshot struct {
	ObservationID string
	Machine       string
	Existed       bool
	Content       []byte
	SHA256        [32]byte
}

func pureWebhookBatch(list []*Trigger) bool {
	for _, t := range list {
		if t == nil || !strings.HasPrefix(t.Source, "webhook:") {
			return false
		}
	}
	return len(list) > 0
}

func (sp *Super) instructionsPath() string { return filepath.Join(sp.memDir(), "instructions.md") }

// Other unattended batches are observed only. They must never acquire
// webhook rollback semantics or change the contents of a prompt.
func (sp *Super) watchInstructions() {
	g := &sp.instructions
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending != nil || g.passive != nil {
		return
	}
	snap, err := sp.captureInstructions()
	if err != nil {
		return
	}
	snap.ObservationID = uuid4()
	snap.Content = nil
	g.passive = snap
	g.gen.Add(1)
}

func (sp *Super) captureInstructions() (*instructionsSnapshot, error) {
	if err := checkMemoryPath(sp.routerDir(), filepath.Join("memory", "instructions.md")); err != nil {
		return nil, err
	}
	snap := &instructionsSnapshot{}
	info, err := os.Lstat(sp.instructionsPath())
	if os.IsNotExist(err) {
		return snap, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid instructions.md mode: %v", info.Mode())
	}
	data, err := os.ReadFile(sp.instructionsPath())
	if err != nil {
		return nil, err
	}
	snap.Existed = true
	snap.Content = data
	snap.SHA256 = sha256.Sum256(data)
	return snap, nil
}

// Persist before sending. Even if the Hub exits before the receipt arrives,
// its next startup can reconcile the original bytes.
func (sp *Super) armInstructionsGuard(machine string) error {
	g := &sp.instructions
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending != nil || g.passive != nil {
		return errors.New("previous webhook guard still pending")
	}
	snap, err := sp.captureInstructions()
	if err != nil {
		return err
	}
	snap.Machine, snap.ObservationID = machine, uuid4()
	if sp.db != nil {
		data, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		if _, err = sp.db.Exec(`INSERT OR REPLACE INTO kv(k,v) VALUES('instructions_guard',?)`, string(data)); err != nil {
			return err
		}
	}
	g.gen.Add(1)
	g.pending = snap
	return nil
}

func (sp *Super) restoreInstructionsGuard() error {
	var data string
	err := sp.readDB().QueryRow(`SELECT v FROM kv WHERE k='instructions_guard'`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap instructionsSnapshot
	if err = json.Unmarshal([]byte(data), &snap); err != nil {
		return err
	}
	if snap.Existed && sha256.Sum256(snap.Content) != snap.SHA256 {
		return errors.New("invalid instructions guard checksum")
	}
	sp.instructions.pending = &snap
	return sp.verifyInstructionsGuard(sp.instructions.gen.Add(1), sp.routerAskedAt.IsZero() && !sp.routerRetrying)
}

func (sp *Super) clearInstructionsGuardLocked() error {
	g := &sp.instructions
	if g.pending != nil && sp.db != nil {
		if _, err := sp.db.Exec(`DELETE FROM kv WHERE k='instructions_guard'`); err != nil {
			return err
		}
	}
	g.pending = nil
	g.passive = nil
	g.gen.Add(1)
	return nil
}

func (sp *Super) saveInstructions(path string, data []byte) error {
	sp.instructions.mu.Lock()
	defer sp.instructions.mu.Unlock()
	if err := replaceSyncFile(path, data); err != nil {
		return err
	}
	return sp.clearInstructionsGuardLocked()
}

func (snap *instructionsSnapshot) restore(routerDir string) (bool, error) {
	if err := checkMemoryPath(routerDir, "memory"); err != nil {
		return false, err
	}
	path := filepath.Join(routerDir, "memory", "instructions.md")
	fi, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if !snap.Existed {
		if os.IsNotExist(err) {
			return false, nil
		}
		return true, os.Remove(path)
	}
	if err == nil && fi.Mode().IsRegular() && fi.Size() == int64(len(snap.Content)) {
		data, err := os.ReadFile(path)
		if err == nil && sha256.Sum256(data) == snap.SHA256 && bytes.Equal(data, snap.Content) {
			return false, nil
		}
	}
	// Rename over the link itself. Never follow it, truncate its target or
	// recursively remove an unexpected directory.
	return true, replaceSyncFile(path, snap.Content)
}

// A stale settlement (e.g. after a slow node pull) cannot clear a newer
// guard or roll back a trusted save. Retain the snapshot across retries.
func (sp *Super) verifyInstructionsGuard(gen uint64, clear bool) error {
	g := &sp.instructions
	g.mu.Lock()
	if gen != g.gen.Load() || g.pending == nil && g.passive == nil {
		g.mu.Unlock()
		return nil
	}
	if before := g.passive; before != nil {
		after, err := sp.captureInstructions()
		if clear {
			g.passive = nil
			g.gen.Add(1)
		}
		g.mu.Unlock()
		if err == nil && (before.Existed != after.Existed || before.SHA256 != after.SHA256) {
			sp.observe("rewrite", before.ObservationID, time.Now().UnixMilli(), map[string]any{"before": before.SHA256, "after": after.SHA256})
		}
		return nil
	}
	id := g.pending.ObservationID
	if id == "" {
		id = fmt.Sprintf("legacy-%x", g.pending.SHA256)
	}
	changed, err := g.pending.restore(sp.routerDir())
	restoredLocal := changed && err == nil
	restoredNode := false
	var nodeErr error
	if g.pending.Machine != "" {
		var restored bool
		restored, nodeErr = sp.checkNodeInstructions(g.pending)
		restoredNode = restored && nodeErr == nil
		changed = changed || restored
	}
	if err == nil && clear {
		err = sp.clearInstructionsGuardLocked()
	}
	g.mu.Unlock()
	if changed {
		sp.observe("rewrite", id, time.Now().UnixMilli(), map[string]bool{"restored": restoredLocal || restoredNode})
	}
	if changed || err != nil || nodeErr != nil {
		msg := "安全告警：纯 webhook 轮次结束。"
		if changed {
			msg = "安全护栏：纯 webhook 轮次改动了 instructions.md，已自动恢复到派发前状态。"
		}
		if err != nil {
			msg = "安全告警：纯 webhook 轮次的 instructions.md 校验或还原失败，请手动核查。"
		}
		if nodeErr != nil {
			msg += " 远端节点的 instructions.md 未能核验，请检查节点副本。"
		}
		log.Printf("instructions guard: %s (local=%v, node=%v)", msg, err, nodeErr)
		sp.mu.Lock()
		sp.addEntryLocked("event", mainThread, msg, routerName, "error")
		sp.mu.Unlock()
		if sp.db != nil {
			sp.flush()
		}
	}
	return err
}

func (sp *Super) finishInstructionsGuard() error {
	return sp.verifyInstructionsGuard(sp.instructions.gen.Load(), true)
}
