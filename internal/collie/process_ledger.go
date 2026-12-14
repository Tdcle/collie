package collie

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// parseProcStatStartTime extracts field 22 (starttime in clock ticks) from a
// Linux /proc/<pid>/stat line, safely skipping comm names containing spaces or
// parentheses by locating the last ')'.
func parseProcStatStartTime(statLine string) (uint64, bool) {
	rparen := strings.LastIndexByte(statLine, ')')
	if rparen < 0 || rparen+2 >= len(statLine) {
		return 0, false
	}
	fields := strings.Fields(statLine[rparen+2:])
	if len(fields) <= 19 {
		return 0, false
	}
	v, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// ProcessLedgerEntry records the OS-level identity of a spawned engine driver
// process so a restarted Hub/Node can precisely reap orphans left behind by a
// crashed owner without ever killing unrelated or PID-recycled processes.
type ProcessLedgerEntry struct {
	OwnerPID       int    `json:"owner_pid"`
	OwnerStartTime uint64 `json:"owner_starttime"`
	BootID         string `json:"boot_id"`
	PID            int    `json:"pid"`
	StartTime      uint64 `json:"starttime"`
	Command        string `json:"command,omitempty"`
	CreatedAt      int64  `json:"created_at,omitempty"`
}

type ProcessLedger struct {
	mu            sync.Mutex
	path          string
	selfPID       int
	readBootID    func() string
	readStartTime func(pid int) (uint64, bool)
	killProc      func(pid int)
}

var (
	defaultProcessLedgerMu sync.RWMutex
	defaultProcessLedger   *ProcessLedger
)

func setDefaultProcessLedger(l *ProcessLedger) {
	defaultProcessLedgerMu.Lock()
	defaultProcessLedger = l
	defaultProcessLedgerMu.Unlock()
}

func getDefaultProcessLedger() *ProcessLedger {
	defaultProcessLedgerMu.RLock()
	defer defaultProcessLedgerMu.RUnlock()
	return defaultProcessLedger
}

func NewProcessLedger(path string) *ProcessLedger {
	return &ProcessLedger{
		path:          path,
		selfPID:       os.Getpid(),
		readBootID:    readHostBootID,
		readStartTime: readProcStartTime,
		killProc:      killOrphanProcess,
	}
}

func (l *ProcessLedger) loadLocked() []ProcessLedgerEntry {
	if l == nil || l.path == "" {
		return nil
	}
	b, err := os.ReadFile(l.path)
	if err != nil || len(b) == 0 {
		return nil
	}
	var entries []ProcessLedgerEntry
	if json.Unmarshal(b, &entries) != nil {
		return nil
	}
	return entries
}

func (l *ProcessLedger) saveLocked(entries []ProcessLedgerEntry) error {
	if l == nil || l.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}

// Record persists (boot_id, pid, starttime) for a spawned driver process.
// No-op on platforms where boot_id or process starttime is unavailable.
func (l *ProcessLedger) Record(pid int, command string) {
	if l == nil || pid <= 0 {
		return
	}
	bootID := l.readBootID()
	if bootID == "" {
		return
	}
	st, ok := l.readStartTime(pid)
	if !ok || st == 0 {
		return
	}
	ownerST, ok := l.readStartTime(l.selfPID)
	if !ok || ownerST == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := l.loadLocked()
	kept := make([]ProcessLedgerEntry, 0, len(entries)+1)
	for _, e := range entries {
		if e.PID == pid && e.BootID == bootID {
			continue
		}
		kept = append(kept, e)
	}
	kept = append(kept, ProcessLedgerEntry{
		OwnerPID:       l.selfPID,
		OwnerStartTime: ownerST,
		BootID:         bootID,
		PID:            pid,
		StartTime:      st,
		Command:        command,
		CreatedAt:      time.Now().UnixMilli(),
	})
	_ = l.saveLocked(kept)
}

// Remove deletes a cleanly exited child process from the ledger.
func (l *ProcessLedger) Remove(pid int) {
	if l == nil || pid <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := l.loadLocked()
	if len(entries) == 0 {
		return
	}
	kept := make([]ProcessLedgerEntry, 0, len(entries))
	changed := false
	for _, e := range entries {
		if e.PID == pid && e.OwnerPID == l.selfPID {
			changed = true
			continue
		}
		kept = append(kept, e)
	}
	if changed {
		_ = l.saveLocked(kept)
	}
}

// SweepOrphans inspects process_ledger.json at startup and kills ONLY driver
// processes whose recorded owner is dead AND whose (boot_id, pid, starttime)
// triple still matches the live OS process.
func (l *ProcessLedger) SweepOrphans() int {
	if l == nil {
		return 0
	}
	bootID := l.readBootID()
	if bootID == "" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := l.loadLocked()
	if len(entries) == 0 {
		return 0
	}
	kept := make([]ProcessLedgerEntry, 0, len(entries))
	swept := 0
	for _, e := range entries {
		// Different boot -> PIDs are from a previous boot, never kill.
		if e.BootID == "" || e.BootID != bootID {
			continue
		}
		// Keep entries owned by this process.
		if e.OwnerPID == l.selfPID {
			kept = append(kept, e)
			continue
		}
		// If the recorded owner process is still alive with the same starttime,
		// another live Collie instance owns this child; never touch it.
		if e.OwnerPID > 0 && e.OwnerStartTime > 0 {
			if ownerST, alive := l.readStartTime(e.OwnerPID); alive && ownerST == e.OwnerStartTime {
				kept = append(kept, e)
				continue
			}
		}
		// Owner is dead. Verify the child PID has not been recycled.
		if e.PID <= 0 || e.StartTime == 0 {
			continue
		}
		childST, childAlive := l.readStartTime(e.PID)
		if !childAlive || childST != e.StartTime {
			continue
		}
		// Exact (boot_id, pid, starttime) match for a dead owner -> reap orphan.
		if l.killProc != nil {
			l.killProc(e.PID)
		}
		swept++
	}
	_ = l.saveLocked(kept)
	return swept
}
