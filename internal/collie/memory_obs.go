package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type observationWriter interface {
	Exec(string, ...any) (sql.Result, error)
}

func putObservation(db observationWriter, kind, id, project string, at int64, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO memory_obs(k,at,kind,project,data) VALUES(?,?,?,?,?)
 ON CONFLICT(k) DO UPDATE SET at=excluded.at,data=excluded.data,project=excluded.project
 WHERE excluded.at>=memory_obs.at`, kind+"/"+id, at, kind, project, string(raw))
	return err
}

// Super callers release mu before writing. Ledger observations instead
// participate in the existing single-writer engine page transaction.
func (sp *Super) observe(kind, id string, at int64, value any) {
	if sp.db == nil {
		return
	}
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	if err := putObservation(sp.db, kind, id, "", at, value); err != nil {
		log.Printf("memory observation %s: %v", kind, err)
	}
}

const inventoryInterval = 15 * time.Minute
const inventoryGap = 2 * inventoryInterval
const noteWindow = 30 * 24 * time.Hour

func (sp *Super) runMemoryInventory(ctx context.Context) {
	if sp.db == nil || sp.s == nil || sp.s.node {
		return
	}
	tick := time.NewTicker(inventoryInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := sp.inventoryNotes(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("note inventory: %v", err)
		}
		if err := sp.refreshEvidence(ctx); err != nil && ctx.Err() == nil {
			log.Printf("memory evidence: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func topicNote(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".md") && !strings.EqualFold(name, "index.md") && !strings.Contains(name, "/")
}

// Record first continuous presence, not mtime: editing an old note does
// not make it new. A missed inventory, event gap or removal breaks coverage.
func (sp *Super) inventoryNotes(ctx context.Context, now time.Time) error {
	dir := filepath.Join(sp.memDir(), "notes")
	if err := checkMemoryPath(sp.routerDir(), filepath.Join("memory", "notes")); err != nil {
		return err
	}
	files, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var prev int64
	var raw string
	old := map[string]int64{}
	err = sp.readDB().QueryRowContext(ctx, "SELECT at,data FROM memory_obs WHERE k='notes/current'").Scan(&prev, &raw)
	if err == nil && now.UnixMilli()-prev <= inventoryGap.Milliseconds() {
		if err = json.Unmarshal([]byte(raw), &old); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	seen := map[string]int64{}
	for _, f := range files {
		if !f.Type().IsRegular() || !topicNote(f.Name()) {
			continue
		}
		name := "notes/" + f.Name()
		seen[name] = old[name]
		if seen[name] == 0 {
			seen[name] = now.UnixMilli()
		}
	}
	sp.observe("notes", "current", now.UnixMilli(), seen)
	return nil
}

func (u *memoryUtility) readNotes(ctx context.Context, tx *sql.Tx, now int64) error {
	cutoff := now - noteWindow.Milliseconds()
	rows, err := tx.QueryContext(ctx, `SELECT note.key, r.k IS NULL
 FROM memory_obs o JOIN json_each(o.data) note
 LEFT JOIN memory_obs r ON r.k='read/'||note.key AND r.at BETWEEN ?2 AND ?3
 WHERE o.k='notes/current' AND o.at>=?1 AND note.value<=?2
 AND NOT EXISTS(SELECT 1 FROM memory_obs WHERE k='gap/router' AND at>?2)
 ORDER BY note.key`, now-inventoryGap.Milliseconds(), cutoff, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var unread bool
		if err = rows.Scan(&name, &unread); err != nil {
			return err
		}
		u.Zombie30.N++
		if unread {
			u.Zombie30.missing(name)
		}
	}
	return rows.Err()
}
