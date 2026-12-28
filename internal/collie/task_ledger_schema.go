package collie

import "database/sql"

// Applied after the legacy schema and WAL pragmas. All six tables and their
// indexes become visible together, including when upgrading an existing herd.db.
const taskLedgerSchema = `
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS tasks (
 task_id TEXT PRIMARY KEY NOT NULL, parent_task_id TEXT NOT NULL, thread_id TEXT NOT NULL,
 project_id TEXT NOT NULL, role TEXT NOT NULL, contract_version INTEGER NOT NULL,
 goal TEXT NOT NULL, scope TEXT NOT NULL, acceptance TEXT NOT NULL, permission_ceiling TEXT NOT NULL,
 schedule_state TEXT NOT NULL CHECK(schedule_state IN ('queued','starting','running','blocked','terminal')),
 review_state TEXT NOT NULL CHECK(review_state IN ('pending','submitted','accepted','rework')),
 latest_attempt_id TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS tasks_parent ON tasks(parent_task_id);
CREATE INDEX IF NOT EXISTS tasks_thread ON tasks(thread_id, updated_at);
CREATE INDEX IF NOT EXISTS tasks_created ON tasks(created_at);
CREATE TABLE IF NOT EXISTS task_attempts (
 attempt_id TEXT PRIMARY KEY NOT NULL, task_id TEXT NOT NULL REFERENCES tasks(task_id),
 seq INTEGER NOT NULL CHECK(seq > 0), machine TEXT NOT NULL, engine TEXT NOT NULL,
 requested_model TEXT NOT NULL, actual_model TEXT NOT NULL DEFAULT '', effort TEXT NOT NULL,
 worker_name TEXT NOT NULL, pane_id TEXT NOT NULL DEFAULT '', native_session_id TEXT NOT NULL DEFAULT '',
 instance_epoch TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, started_at INTEGER NOT NULL,
 ended_at INTEGER NOT NULL DEFAULT 0,
 ack_state TEXT NOT NULL DEFAULT 'pending' CHECK(ack_state IN ('pending','confirmed','unconfirmed')),
 base_sha TEXT,
 head_sha TEXT,
 diff_hash TEXT,
 UNIQUE(task_id, seq)
);
CREATE TABLE IF NOT EXISTS task_events (
 scope_key TEXT PRIMARY KEY NOT NULL, event_id TEXT NOT NULL, task_id TEXT NOT NULL REFERENCES tasks(task_id),
 attempt_id TEXT NOT NULL, request_id TEXT NOT NULL, seq INTEGER NOT NULL, kind TEXT NOT NULL,
 audit_only INTEGER NOT NULL, payload_json TEXT NOT NULL, created_at INTEGER NOT NULL
);
-- A downgraded Hub cannot silently accept a contract that explicitly
-- requires the v2 authorization envelope. Other v1 reviews stay writable.
CREATE TRIGGER IF NOT EXISTS require_authorized_review BEFORE INSERT ON task_events
 WHEN new.kind='reviewed' AND new.audit_only=0 AND new.payload_json->>'authorized' IS NOT 1
 AND EXISTS(SELECT 1 FROM task_events d WHERE d.task_id=new.task_id AND d.kind='dispatched' AND d.payload_json->>'high_impact'=1)
 BEGIN SELECT RAISE(ABORT,'high-impact task requires authorized review'); END;
CREATE INDEX IF NOT EXISTS task_events_task ON task_events(task_id, created_at);
CREATE INDEX IF NOT EXISTS task_events_created ON task_events(created_at);
CREATE UNIQUE INDEX IF NOT EXISTS task_events_report ON task_events(attempt_id,event_id) WHERE seq > 0;
CREATE INDEX IF NOT EXISTS task_events_attempt_seq ON task_events(attempt_id,seq) WHERE audit_only=0;
CREATE TABLE IF NOT EXISTS task_requests (
 request_id TEXT PRIMARY KEY NOT NULL, task_id TEXT NOT NULL REFERENCES tasks(task_id),
 attempt_id TEXT NOT NULL REFERENCES task_attempts(attempt_id),
 kind TEXT NOT NULL CHECK(kind IN ('question','approval','blocked')), blocking INTEGER NOT NULL,
 prompt TEXT NOT NULL, native_request_id TEXT NOT NULL, dialog_fingerprint TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('open','resolved','cancelled')),
 resolution TEXT NOT NULL DEFAULT '', resolved_by TEXT NOT NULL DEFAULT '',
 version INTEGER NOT NULL CHECK(version > 0), created_at INTEGER NOT NULL, resolved_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS task_requests_open ON task_requests(task_id, attempt_id, status, blocking);
CREATE TABLE IF NOT EXISTS task_receipts (
 scope_key TEXT PRIMARY KEY NOT NULL,
 kind TEXT NOT NULL CHECK(kind IN ('dispatch_accepted','node_received','report_accepted','review_accepted')),
 payload_hash TEXT NOT NULL, task_id TEXT NOT NULL, attempt_id TEXT NOT NULL, response_json TEXT NOT NULL, created_at INTEGER NOT NULL
);
` + engineLedgerSchema + offlineQueueSchema + `
CREATE TABLE IF NOT EXISTS task_outbox (
 outbox_id TEXT PRIMARY KEY NOT NULL, task_id TEXT NOT NULL REFERENCES tasks(task_id),
 attempt_id TEXT NOT NULL, request_id TEXT NOT NULL, thread_id TEXT NOT NULL, event_kind TEXT NOT NULL,
 payload_json TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('pending','delivered','cancelled')),
 created_at INTEGER NOT NULL, delivered_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS router_wake_receipts (
 outbox_id TEXT PRIMARY KEY REFERENCES task_outbox(outbox_id),
 outcome TEXT NOT NULL CHECK(outcome IN ('unknown','delivered','ignored'))
);
CREATE INDEX IF NOT EXISTS task_outbox_pending ON task_outbox(status, created_at);
CREATE INDEX IF NOT EXISTS task_outbox_request ON task_outbox(request_id, status);
COMMIT;
`

// Keep existing task and attempt identities (including their receipt hashes)
// when opening databases written before criterion reviews were introduced.
func migrateReviewLedger(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Bootstrap pre-upgrade handles once. The trigger covers downgraded writers.
	var empty bool
	if err := tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM engine_watermarks)").Scan(&empty); err != nil {
		return err
	}
	if empty {
		if _, err := tx.Exec("INSERT INTO engine_watermarks SELECT handle_id,machine,epoch,max(cursor),max(seq) FROM engine_events GROUP BY handle_id"); err != nil {
			return err
		}
	}
	for _, col := range []struct{ table, name, initial string }{
		{"task_attempts", "actual_effort", "''"}, {"task_attempts", "driver", "'legacy'"}, {"task_attempts", "handle_id", "''"},
		{"tasks", "review_of_task_id", "''"}, {"tasks", "review_progress", "'{}'"},
		{"task_attempts", "rework_mode", "''"}, {"task_attempts", "previous_attempt_id", "''"}, {"task_attempts", "cwd", "''"},
	} {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", col.table, col.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE " + col.table + " ADD COLUMN " + col.name + " TEXT NOT NULL DEFAULT " + col.initial); err != nil {
				return err
			}
		}
	}
	for _, col := range []struct{ table, name, typ string }{
		{"task_attempts", "base_sha", "TEXT"}, {"task_attempts", "head_sha", "TEXT"}, {"task_attempts", "diff_hash", "TEXT"},
		// NULL means the wake predates split timing. A measured idle wake has zero wait.
		{"router_wake_receipts", "router_wait_ms", "INTEGER"},
	} {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", col.table, col.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE " + col.table + " ADD COLUMN " + col.name + " " + col.typ); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
