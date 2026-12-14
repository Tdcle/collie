package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"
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
	reader, err := sql.Open("sqlite", sqliteURI(path, "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)"))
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
		if err := sp.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM storage_samples WHERE day=?)", day).Scan(&exists); err == nil && !exists {
			if sizes, _, err := storageSizes(ctx, sp.db); err == nil {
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

const retentionSQL = `
WITH eligible AS MATERIALIZED (
 SELECT t.task_id FROM tasks t
 WHERE t.schedule_state='terminal' AND t.updated_at>0 AND t.updated_at<?1
 AND EXISTS(SELECT 1 FROM task_attempts x WHERE x.task_id=t.task_id AND x.attempt_id=t.latest_attempt_id AND x.status IN ('completed','cancelled','failed','interrupted'))
 AND NOT EXISTS(SELECT 1 FROM task_attempts x WHERE x.task_id=t.task_id AND (x.ended_at<=0 OR x.ended_at>=?1 OR x.status NOT IN ('completed','cancelled','failed','interrupted','superseded')))
 AND NOT EXISTS(SELECT 1 FROM task_requests r WHERE r.task_id=t.task_id AND r.status='open')
 AND NOT EXISTS(SELECT 1 FROM task_outbox o WHERE o.task_id=t.task_id AND o.status='pending')
 AND NOT EXISTS(SELECT 1 FROM tasks x WHERE x.parent_task_id=t.task_id OR x.review_of_task_id=t.task_id)
 AND NOT EXISTS(SELECT 1 FROM project_memory_docs d WHERE d.project_id=t.project_id AND d.layer='tasks' AND d.slug=t.task_id)
 AND NOT EXISTS(SELECT 1 FROM project_memory_revisions x WHERE x.source_task_id=t.task_id)
 AND NOT EXISTS(SELECT 1 FROM project_memory_proposals x WHERE x.source_task_id=t.task_id)
 AND NOT EXISTS(SELECT 1 FROM task_attempts x WHERE x.task_id=t.task_id AND (
 EXISTS(SELECT 1 FROM triggers g WHERE g.status='queued' AND (json_extract(g.data,'$.memory_task')=t.task_id OR x.attempt_id IN (json_extract(g.data,'$.attempt_id'),json_extract(g.data,'$.source_attempt_id'))))
 OR EXISTS(SELECT 1 FROM context_packets p WHERE p.packet_key='brief/'||x.attempt_id AND delivered_at=0)
 OR EXISTS(SELECT 1 FROM workers w WHERE coalesce(json_extract(w.data,'$.ended'),0)=0 AND (json_extract(w.data,'$.attempt_id')=x.attempt_id OR json_extract(w.data,'$.handle_id')=x.handle_id))
 OR EXISTS(SELECT 1 FROM notebook_pins p WHERE p.worker=x.worker_name AND p.worker<>'')
 OR EXISTS(SELECT 1 FROM task_attempts y WHERE y.task_id<>x.task_id AND (y.previous_attempt_id=x.attempt_id OR (x.handle_id<>'' AND y.handle_id=x.handle_id)))
 ))
)
SELECT e.rowid,e.event FROM eligible t JOIN task_attempts a USING(task_id)
 JOIN engine_events e ON e.attempt_id=a.attempt_id AND e.handle_id=a.handle_id
 JOIN engine_watermarks m ON m.handle_id=e.handle_id AND m.epoch=e.epoch AND m.machine=e.machine
 WHERE e.machine=a.machine AND e.epoch=cast(a.instance_epoch AS INTEGER)
 AND e.cursor<m.cursor AND e.seq<m.seq AND length(e.event)>768
 AND e.cursor<(SELECT max(cursor) FROM engine_events WHERE handle_id=e.handle_id)
 AND json_extract(e.event,'$.kind') IN ('delta','toolActivity') AND json_extract(e.event,'$.archived') IS NULL
 ORDER BY e.rowid LIMIT 128`

type retentionPlan struct {
	Rows    int    `json:"rows"`
	Bytes   int    `json:"estimated_payload_bytes"`
	Digest  string `json:"digest,omitempty"`
	Applied bool   `json:"applied"`
}

// Keep the indexed envelope and typed, readable summary in place. The
// payload digest binds the plan to the exact rows seen in the dry run.
func retention(ctx context.Context, db *sql.DB, now time.Time, digest string) (retentionPlan, error) {
	var plan retentionPlan
	if digest != "" && (now.Hour() < 1 || now.Hour() >= 5) {
		return plan, errors.New("archive window is 01:00–05:00 Hub local time")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: digest == ""})
	if err != nil {
		return plan, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, retentionSQL, now.Add(-48*time.Hour).UnixMilli())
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
		var envelope engineEnvelope
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return plan, err
		}
		event, err := UnmarshalEngineEvent(raw)
		if err != nil {
			return plan, err
		}
		switch v := event.(type) {
		case *Delta:
			v.Text = "[已归档]"
		case *ToolActivity:
			v.Item = json.RawMessage(`{"aggregatedOutput":"已归档"}`)
		default:
			return plan, ErrTaskTransition
		}
		envelope.Payload, err = json.Marshal(event)
		if err != nil {
			return plan, err
		}
		hash := hashToken(string(raw))
		compact, err := json.Marshal(struct {
			engineEnvelope
			Archived      string `json:"archived"`
			OriginalBytes int    `json:"originalBytes"`
		}{envelope, hash, len(raw)})
		if err != nil {
			return plan, err
		}
		if len(compact) >= len(raw) {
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
	return plan, nil
}

func (s *Server) ledgerStorage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	var body struct{ Digest string }
	if r.Method == "POST" {
		if !decode(w, r, &body) {
			return
		}
		if len(body.Digest) != 64 {
			writeJSON(w, 400, map[string]string{"error": "preview digest required"})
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
	sizes, wal, err := storageSizes(ctx, s.sup.readDB())
	if err != nil {
		runtimeHTTPError(w, err)
		return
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
