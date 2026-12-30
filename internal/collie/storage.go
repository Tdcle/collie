package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

const (
	storageGCBatchLimit         = 500
	storageGCMaxBatchesPerCycle = 20
	storageDeltaRetention       = 7 * 24 * time.Hour
	storageEventPruneRetention  = 14 * 24 * time.Hour
	storageToolCompactRetention = 48 * time.Hour
	storageIncrementalVacPages  = 64
)

var (
	storageGCInitialDelay         = 5 * time.Minute
	storageGCInterval             = time.Hour
	storageWALCheckpointThreshold = int64(16 << 20)
)

const storageSchema = `
CREATE TABLE IF NOT EXISTS storage_samples(day TEXT PRIMARY KEY, sizes TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS storage_candidates ON tasks(updated_at) WHERE review_state='accepted' AND schedule_state='terminal';
CREATE INDEX IF NOT EXISTS storage_terminal_candidates ON tasks(updated_at) WHERE schedule_state='terminal';
CREATE INDEX IF NOT EXISTS storage_outbox ON task_outbox(task_id) WHERE status='pending';
`

// Page allocation, including overflow pages. Indexes are reported separately.
// Use a short-lived read-only connection so dbstat cannot queue the Hub writer.
func storageSizes(ctx context.Context, db *sql.DB) (map[string]int64, int64, error) {
	var path string
	if err := db.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		return nil, 0, err
	}
	if path == "" {
		return nil, 0, errors.New("storage requires a file database")
	}
	reader, err := openObservedSQLite(sqliteURI(path, "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)"))
	if err != nil {
		return nil, 0, err
	}
	defer reader.Close()
	rows, err := reader.QueryContext(ctx, "SELECT name,sum(pgsize) FROM dbstat GROUP BY name")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	sizes := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			return nil, 0, err
		}
		sizes[name] = n
	}
	var wal int64
	if fi, e := os.Stat(path + "-wal"); e == nil {
		wal = fi.Size()
	} else if !os.IsNotExist(e) {
		return nil, 0, e
	}
	return sizes, wal, rows.Err()
}

func (sp *Super) sampleStorage(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		now := time.Now()
		day := now.Format(time.DateOnly)
		var exists bool
		if err := sp.readDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM storage_samples WHERE day=?)", day).Scan(&exists); err == nil && !exists {
			if sizes, _, err := storageSizes(ctx, sp.readDB()); err == nil {
				raw, _ := json.Marshal(sizes)
				if _, err = sp.db.ExecContext(ctx, "INSERT OR IGNORE INTO storage_samples VALUES(?,?)", day, string(raw)); err == nil {
					_, _ = sp.db.ExecContext(ctx, "DELETE FROM storage_samples WHERE day<?", now.AddDate(0, 0, -31).Format(time.DateOnly))
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

const eligibleTerminalTasksCTE = `
WITH eligible AS MATERIALIZED (
 SELECT t.task_id FROM tasks t
 WHERE t.schedule_state='terminal' AND t.updated_at>0 AND t.updated_at<?1
 AND EXISTS(SELECT 1 FROM task_attempts x WHERE x.task_id=t.task_id AND x.attempt_id=t.latest_attempt_id AND x.status IN ('completed','cancelled','failed','interrupted'))
 AND NOT EXISTS(SELECT 1 FROM task_attempts x WHERE x.task_id=t.task_id AND (x.ended_at<=0 OR x.ended_at>=?1 OR x.status NOT IN ('completed','cancelled','failed','interrupted','superseded')))
 AND NOT EXISTS(SELECT 1 FROM task_requests r WHERE r.task_id=t.task_id AND r.status='open')
 AND NOT EXISTS(SELECT 1 FROM task_outbox o WHERE o.task_id=t.task_id AND o.status='pending')
 AND NOT EXISTS(SELECT 1 FROM tasks x WHERE (x.parent_task_id=t.task_id OR x.review_of_task_id=t.task_id) AND (x.schedule_state<>'terminal' OR x.updated_at>=?1))
 AND NOT EXISTS(SELECT 1 FROM task_attempts x WHERE x.task_id=t.task_id AND (
 EXISTS(SELECT 1 FROM triggers g WHERE g.status='queued' AND (json_extract(g.data,'$.memory_task')=t.task_id OR x.attempt_id IN (json_extract(g.data,'$.attempt_id'),json_extract(g.data,'$.source_attempt_id'))))
 OR EXISTS(SELECT 1 FROM workers w WHERE coalesce(json_extract(w.data,'$.ended'),0)=0 AND (json_extract(w.data,'$.attempt_id')=x.attempt_id OR json_extract(w.data,'$.handle_id')=x.handle_id))
 OR EXISTS(SELECT 1 FROM notebook_pins p WHERE p.worker=x.worker_name AND p.worker<>'')
 OR EXISTS(SELECT 1 FROM task_attempts y WHERE y.task_id<>x.task_id AND (y.previous_attempt_id=x.attempt_id OR (x.handle_id<>'' AND y.handle_id=x.handle_id AND (y.ended_at<=0 OR y.ended_at>=?1 OR y.status NOT IN ('completed','cancelled','failed','interrupted','superseded')))))
 ))
)`

const retentionSQL = eligibleTerminalTasksCTE + `
SELECT e.rowid,e.event FROM eligible t JOIN task_attempts a USING(task_id)
 JOIN engine_events e ON e.attempt_id=a.attempt_id AND e.handle_id=a.handle_id
 JOIN engine_watermarks m ON m.handle_id=e.handle_id AND m.epoch=e.epoch AND m.machine=e.machine
 WHERE e.machine=a.machine AND e.epoch=cast(a.instance_epoch AS INTEGER)
 AND e.cursor<m.cursor AND e.seq<m.seq AND length(e.event)>768
 AND e.cursor<(SELECT max(cursor) FROM engine_events WHERE handle_id=e.handle_id)
 AND json_extract(e.event,'$.kind') IN ('delta','toolActivity') AND json_extract(e.event,'$.archived') IS NULL
 ORDER BY e.rowid LIMIT 128`

const deleteOldDeltasSQL = eligibleTerminalTasksCTE + `
SELECT e.rowid, length(e.event) FROM eligible t JOIN task_attempts a USING(task_id)
 JOIN engine_events e ON e.attempt_id=a.attempt_id AND e.handle_id=a.handle_id
 JOIN engine_watermarks m ON m.handle_id=e.handle_id AND m.epoch=e.epoch AND m.machine=e.machine
 WHERE e.machine=a.machine AND e.epoch=cast(a.instance_epoch AS INTEGER)
 AND e.cursor<m.cursor AND e.seq<m.seq
 AND e.cursor<(SELECT max(cursor) FROM engine_events WHERE handle_id=e.handle_id)
 AND json_extract(e.event,'$.kind')='delta'
 ORDER BY e.rowid LIMIT ?2`

const compactOldToolsSQL = eligibleTerminalTasksCTE + `
SELECT e.rowid, e.event FROM eligible t JOIN task_attempts a USING(task_id)
 JOIN engine_events e ON e.attempt_id=a.attempt_id AND e.handle_id=a.handle_id
 JOIN engine_watermarks m ON m.handle_id=e.handle_id AND m.epoch=e.epoch AND m.machine=e.machine
 WHERE e.machine=a.machine AND e.epoch=cast(a.instance_epoch AS INTEGER)
 AND e.cursor<m.cursor AND e.seq<m.seq AND length(e.event)>768
 AND e.cursor<(SELECT max(cursor) FROM engine_events WHERE handle_id=e.handle_id)
 AND json_extract(e.event,'$.kind')='toolActivity' AND json_extract(e.event,'$.archived') IS NULL
 ORDER BY e.rowid LIMIT ?2`

const pruneOldEngineEventsSQL = eligibleTerminalTasksCTE + `
SELECT e.rowid, length(e.event) FROM eligible t JOIN task_attempts a USING(task_id)
 JOIN engine_events e ON e.attempt_id=a.attempt_id AND e.handle_id=a.handle_id
 WHERE e.machine=a.machine
 ORDER BY e.rowid LIMIT ?2`

type retentionPlan struct {
	Rows              int    `json:"rows"`
	Bytes             int    `json:"estimated_payload_bytes"`
	Digest            string `json:"digest,omitempty"`
	Applied           bool   `json:"applied"`
	DeletedDeltas     int    `json:"deleted_deltas,omitempty"`
	CompactedRows     int    `json:"compacted_rows,omitempty"`
	PrunedEvents      int    `json:"pruned_events,omitempty"`
	AutoVacuum        int    `json:"auto_vacuum"`
	AutoVacuumMode    string `json:"auto_vacuum_mode"`
	AutoVacuumWarning string `json:"auto_vacuum_warning,omitempty"`
}

func populateAutoVacuumInfo(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, plan *retentionPlan) {
	if q == nil || plan == nil {
		return
	}
	var mode int
	if err := q.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return
	}
	plan.AutoVacuum = mode
	plan.AutoVacuumMode = sqliteAutoVacuumMode(mode)
	if mode != 2 {
		plan.AutoVacuumWarning = fmt.Sprintf("SQLite auto_vacuum is %d (%s), expected 2 (INCREMENTAL); incremental_vacuum cannot shrink database pages until VACUUM is run", mode, plan.AutoVacuumMode)
	}
}

func compactEngineEventRaw(raw []byte) ([]byte, string, bool, error) {
	var envelope engineEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, "", false, err
	}
	event, err := UnmarshalEngineEvent(raw)
	if err != nil {
		return nil, "", false, err
	}
	switch v := event.(type) {
	case *Delta:
		v.Text = "[已归档]"
	case *ToolActivity:
		v.Item = json.RawMessage(`{"aggregatedOutput":"已归档"}`)
	default:
		return nil, "", false, ErrTaskTransition
	}
	envelope.Payload, err = json.Marshal(event)
	if err != nil {
		return nil, "", false, err
	}
	hash := hashToken(string(raw))
	compact, err := json.Marshal(struct {
		engineEnvelope
		Archived      string `json:"archived"`
		OriginalBytes int    `json:"originalBytes"`
	}{envelope, hash, len(raw)})
	if err != nil {
		return nil, "", false, err
	}
	if len(compact) >= len(raw) {
		return nil, hash, false, nil
	}
	return compact, hash, true, nil
}

// Keep the indexed envelope and typed, readable summary in place. The
// payload digest binds the plan to the exact rows seen in the dry run.
func retention(ctx context.Context, db *sql.DB, now time.Time, digest string) (retentionPlan, error) {
	var plan retentionPlan
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: digest == ""})
	if err != nil {
		return plan, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, retentionSQL, now.Add(-storageToolCompactRetention).UnixMilli())
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	type patch struct {
		id   int64
		data []byte
	}
	var edits []patch
	var scanned int
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return plan, err
		}
		if scanned > 0 && scanned+len(raw) > 4<<20 {
			break
		}
		scanned += len(raw)
		compact, hash, ok, err := compactEngineEventRaw(raw)
		if err != nil {
			return plan, err
		}
		if !ok {
			continue
		}
		edits = append(edits, patch{id, compact})
		plan.Bytes += len(raw) - len(compact)
		plan.Rows++
		plan.Digest = hashToken(fmt.Sprint(plan.Digest, id, hash))
	}
	if err := rows.Close(); err != nil {
		return plan, err
	}
	if err := rows.Err(); err != nil {
		return plan, err
	}
	populateAutoVacuumInfo(ctx, tx, &plan)
	if digest == "" {
		return plan, nil
	}
	if digest != plan.Digest {
		return plan, errors.New("archive candidates changed, repeat preview")
	}
	for _, p := range edits {
		r, err := tx.ExecContext(ctx, "UPDATE engine_events SET event=? WHERE rowid=?", p.data, p.id)
		if err != nil {
			return plan, err
		}
		if n, err := r.RowsAffected(); err != nil || n != 1 {
			return plan, ErrTaskTransition
		}
	}
	if err := tx.Commit(); err != nil {
		return plan, err
	}
	plan.Applied = true
	plan.CompactedRows = plan.Rows
	if vRows, vErr := db.QueryContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", storageIncrementalVacPages)); vErr == nil {
		for vRows.Next() {
		}
		_ = vRows.Close()
	}
	return plan, nil
}

// runStorageGCBatch executes one bounded batch (<=batchLimit rows per phase)
// of incremental storage GC:
// 1. Delete terminal delta rows older than 7 days (preserving turnCompleted/ready/fault).
// 2. Compact terminal toolActivity rows older than 48 hours.
func (sp *Super) runStorageGCBatch(ctx context.Context, now time.Time, batchLimit int) (retentionPlan, error) {
	var plan retentionPlan
	if batchLimit <= 0 || batchLimit > storageGCBatchLimit {
		batchLimit = storageGCBatchLimit
	}

	// Phase 1: Delete terminal delta rows older than 7 days.
	deltaCutoff := now.Add(-storageDeltaRetention).UnixMilli()
	var deltaIDs []int64
	var deltaBytes int
	rows, err := sp.readDB().QueryContext(ctx, deleteOldDeltasSQL, deltaCutoff, batchLimit)
	if err != nil {
		return plan, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return plan, err
		}
		deltaIDs = append(deltaIDs, id)
		deltaBytes += n
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return plan, err
	}
	rows.Close()

	if len(deltaIDs) > 0 {
		tx, err := sp.db.BeginTx(ctx, nil)
		if err != nil {
			return plan, err
		}
		stmt, err := tx.PrepareContext(ctx, "DELETE FROM engine_events WHERE rowid=?")
		if err != nil {
			tx.Rollback()
			return plan, err
		}
		for _, id := range deltaIDs {
			res, err := stmt.ExecContext(ctx, id)
			if err != nil {
				stmt.Close()
				tx.Rollback()
				return plan, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				plan.DeletedDeltas += int(n)
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return plan, err
		}
		plan.Rows += plan.DeletedDeltas
		plan.Bytes += deltaBytes
	}

	// Phase 2: Compact terminal toolActivity rows older than 48 hours.
	// Decode and build compacted payloads outside the write transaction.
	toolCutoff := now.Add(-storageToolCompactRetention).UnixMilli()
	type patch struct {
		id    int64
		data  []byte
		saved int
	}
	var edits []patch
	var scanned int
	tRows, err := sp.readDB().QueryContext(ctx, compactOldToolsSQL, toolCutoff, batchLimit)
	if err != nil {
		return plan, err
	}
	for tRows.Next() {
		var id int64
		var raw []byte
		if err := tRows.Scan(&id, &raw); err != nil {
			tRows.Close()
			return plan, err
		}
		if scanned > 0 && scanned+len(raw) > 4<<20 {
			break
		}
		scanned += len(raw)
		compact, _, ok, err := compactEngineEventRaw(raw)
		if err != nil {
			tRows.Close()
			return plan, err
		}
		if !ok {
			continue
		}
		edits = append(edits, patch{id: id, data: compact, saved: len(raw) - len(compact)})
	}
	if err := tRows.Err(); err != nil {
		tRows.Close()
		return plan, err
	}
	tRows.Close()

	if len(edits) > 0 {
		tx, err := sp.db.BeginTx(ctx, nil)
		if err != nil {
			return plan, err
		}
		stmt, err := tx.PrepareContext(ctx, "UPDATE engine_events SET event=? WHERE rowid=?")
		if err != nil {
			tx.Rollback()
			return plan, err
		}
		for _, p := range edits {
			res, err := stmt.ExecContext(ctx, p.data, p.id)
			if err != nil {
				stmt.Close()
				tx.Rollback()
				return plan, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				plan.CompactedRows += int(n)
				plan.Bytes += p.saved
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return plan, err
		}
		plan.Rows += plan.CompactedRows
	}

	// Phase 3: Prune engine_events rows belonging to terminal tasks older than 14 days.
	// engine_watermarks stays intact so cursors remain monotonic.
	pruneCutoff := now.Add(-storageEventPruneRetention).UnixMilli()
	var pruneIDs []int64
	var pruneBytes int
	pRows, err := sp.readDB().QueryContext(ctx, pruneOldEngineEventsSQL, pruneCutoff, batchLimit)
	if err != nil {
		return plan, err
	}
	for pRows.Next() {
		var id int64
		var n int
		if err := pRows.Scan(&id, &n); err != nil {
			pRows.Close()
			return plan, err
		}
		pruneIDs = append(pruneIDs, id)
		pruneBytes += n
	}
	if err := pRows.Err(); err != nil {
		pRows.Close()
		return plan, err
	}
	pRows.Close()

	if len(pruneIDs) > 0 {
		tx, err := sp.db.BeginTx(ctx, nil)
		if err != nil {
			return plan, err
		}
		stmt, err := tx.PrepareContext(ctx, "DELETE FROM engine_events WHERE rowid=?")
		if err != nil {
			tx.Rollback()
			return plan, err
		}
		for _, id := range pruneIDs {
			res, err := stmt.ExecContext(ctx, id)
			if err != nil {
				stmt.Close()
				tx.Rollback()
				return plan, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				plan.PrunedEvents += int(n)
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return plan, err
		}
		plan.Rows += plan.PrunedEvents
		plan.Bytes += pruneBytes
	}

	plan.Applied = plan.Rows > 0
	return plan, nil
}

// Reclaim one batch of free pages, including pages left by earlier cycles.
func vacuumStorageGC(ctx context.Context, db *sql.DB, pages int) error {
	if pages <= 0 {
		pages = 256
	}
	var free int
	if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
		return err
	}
	if (pages <= 256 && free <= pages) || free <= 0 {
		return nil
	}
	// SQLite yields once per page. ExecContext would stop after the first step.
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", pages))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// runStorageGC runs bounded incremental GC batches up to maxBatches per cycle.
func (sp *Super) runStorageGC(ctx context.Context, now time.Time, batchLimit, maxBatches int) (retentionPlan, error) {
	var total retentionPlan
	if sp == nil || sp.db == nil {
		return total, nil
	}
	if maxBatches <= 0 {
		maxBatches = storageGCMaxBatchesPerCycle
	}
	for i := 0; i < maxBatches; i++ {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		batch, err := sp.runStorageGCBatch(ctx, now, batchLimit)
		if err != nil {
			return total, err
		}
		total.Rows += batch.Rows
		total.Bytes += batch.Bytes
		total.DeletedDeltas += batch.DeletedDeltas
		total.CompactedRows += batch.CompactedRows
		total.PrunedEvents += batch.PrunedEvents
		if batch.Applied {
			total.Applied = true
		}
		if batch.Rows == 0 {
			break
		}
	}
	if ctx.Err() == nil {
		vacPages := 256
		if total.Rows > 0 {
			vacPages = 1024
		}
		if err := vacuumStorageGC(ctx, sp.db, vacPages); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("storage gc incremental vacuum: %v", err)
		}
		if triggered, busy, logFrames, checkpointed, err := maybeCheckpointWAL(ctx, sp.db); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("storage gc wal checkpoint: %v", err)
		} else if triggered {
			log.Printf("storage gc wal checkpoint(PASSIVE): busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointed)
		}
	}
	return total, nil
}

// maybeCheckpointWAL triggers a non-blocking PASSIVE checkpoint when the main
// database's WAL file exceeds storageWALCheckpointThreshold.
func maybeCheckpointWAL(ctx context.Context, db *sql.DB) (triggered bool, busy, logFrames, checkpointed int, err error) {
	if db == nil || storageWALCheckpointThreshold <= 0 {
		return false, 0, 0, 0, nil
	}
	var path string
	if err := db.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil || path == "" {
		return false, 0, 0, 0, err
	}
	fi, statErr := os.Stat(path + "-wal")
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return false, 0, 0, 0, nil
		}
		return false, 0, 0, 0, statErr
	}
	if fi.Size() <= storageWALCheckpointThreshold {
		return false, 0, 0, 0, nil
	}
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		return true, 0, 0, 0, err
	}
	return true, busy, logFrames, checkpointed, nil
}

func (sp *Super) autoStorageGC(ctx context.Context) {
	if sp == nil || sp.db == nil {
		return
	}
	initial := storageGCInitialDelay
	if initial < 0 {
		initial = 0
	}
	timer := time.NewTimer(initial)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}

	runOnce := func() {
		plan, err := sp.runStorageGC(ctx, time.Now(), storageGCBatchLimit, storageGCMaxBatchesPerCycle)
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("storage auto-gc: %v", err)
		} else if plan.Rows > 0 {
			log.Printf("storage auto-gc: deleted_deltas=%d compacted_tools=%d pruned_events=%d reclaimed_bytes=%d", plan.DeletedDeltas, plan.CompactedRows, plan.PrunedEvents, plan.Bytes)
		}
	}
	runOnce()

	interval := storageGCInterval
	if interval <= 0 {
		interval = time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

func (s *Server) ledgerStorage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	var body struct{ Digest string }
	if r.Method == "POST" {
		if r.Body != nil {
			rawBody, err := io.ReadAll(io.LimitReader(r.Body, 4096))
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": "invalid request body"})
				return
			}
			if len(rawBody) > 0 {
				if err := json.Unmarshal(rawBody, &body); err != nil {
					writeJSON(w, 400, map[string]string{"error": "invalid JSON body"})
					return
				}
			}
		}
		if body.Digest == "" {
			plan, err := s.sup.runStorageGC(ctx, now, storageGCBatchLimit, storageGCMaxBatchesPerCycle)
			if err != nil {
				writeJSON(w, 409, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, 200, plan)
			return
		}
		if len(body.Digest) != 64 {
			writeJSON(w, 400, map[string]string{"error": "invalid preview digest"})
			return
		}
	}
	targetDB := s.sup.db
	if body.Digest == "" {
		targetDB = s.sup.readDB()
	}
	plan, err := retention(ctx, targetDB, now, body.Digest)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if body.Digest != "" {
		writeJSON(w, 200, plan)
		return
	}
	sizes, wal, _ := s.cachedStorageSizes(ctx)
	if sizes == nil {
		sizes = map[string]int64{}
	}
	var growth map[string]int64
	var raw []byte
	err = s.sup.readDB().QueryRowContext(ctx, "SELECT sizes FROM storage_samples WHERE day=?", now.AddDate(0, 0, -1).Format(time.DateOnly)).Scan(&raw)
	if err == nil {
		var prior map[string]int64
		if err = json.Unmarshal(raw, &prior); err != nil {
			runtimeHTTPError(w, err)
			return
		}
		growth = map[string]int64{}
		for k, v := range sizes {
			growth[k] = v - prior[k]
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		runtimeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ledger": poolStats(s.sup.db), "receipts": poolStats(s.receipts), "wal_bytes": wal, "object_bytes": sizes, "change_since_yesterday_bytes": growth, "preview": plan})
}
