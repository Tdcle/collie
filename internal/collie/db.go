package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// SQLite (WAL) is the source of truth for the super-agent: the trigger inbox,
// threads, workers, conversation, timers and settings (in ~/.collie/herd.db). The process keeps a
// recent working set in memory and upserts it back; history stays in the DB.

const schema = `
PRAGMA auto_vacuum=INCREMENTAL;
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
CREATE TABLE IF NOT EXISTS kv       (k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS triggers (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL,
                                     status TEXT NOT NULL, source TEXT NOT NULL, thread TEXT NOT NULL,
                                     key TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS triggers_status ON triggers(status);
CREATE INDEX IF NOT EXISTS triggers_thread ON triggers(thread, n);
CREATE INDEX IF NOT EXISTS triggers_n ON triggers(n);
CREATE TABLE IF NOT EXISTS threads  (id TEXT PRIMARY KEY, last_at INTEGER NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS threads_last_at ON threads(last_at);
CREATE TABLE IF NOT EXISTS workers  (name TEXT PRIMARY KEY, created_at INTEGER NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS workers_created_at ON workers(created_at);
CREATE TABLE IF NOT EXISTS entries  (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS entries_thread_n ON entries(thread, n);
CREATE INDEX IF NOT EXISTS entries_n ON entries(n);
CREATE INDEX IF NOT EXISTS entries_client_id ON entries(json_extract(data,'$.client_id')) WHERE json_extract(data,'$.client_id') IS NOT NULL;
CREATE TABLE IF NOT EXISTS chat_receipts (
 client_id TEXT PRIMARY KEY, digest TEXT NOT NULL, entry_id TEXT NOT NULL, trigger_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS timers   (id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS notebook_pins (
 id TEXT PRIMARY KEY NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('entry','file')),
 entry_id TEXT NOT NULL, title TEXT NOT NULL, excerpt TEXT NOT NULL, path TEXT NOT NULL,
 machine TEXT NOT NULL, worker TEXT NOT NULL, note TEXT NOT NULL, created_at INTEGER NOT NULL,
 path_key TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS notebook_entry_pin ON notebook_pins(entry_id) WHERE kind='entry';
CREATE UNIQUE INDEX IF NOT EXISTS notebook_file_pin ON notebook_pins(machine,path_key) WHERE kind='file';
CREATE TABLE IF NOT EXISTS pitfalls (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL DEFAULT '',
 scene TEXT NOT NULL,
 avoid TEXT NOT NULL,
 want TEXT NOT NULL,
 recall_terms TEXT NOT NULL DEFAULT '',
 hits INTEGER NOT NULL DEFAULT 0,
 last_hit_at TEXT NOT NULL DEFAULT '',
 enabled INTEGER NOT NULL DEFAULT 1,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS pitfalls_project_enabled ON pitfalls(project_id, enabled);
`

const projectMemorySchema = `
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS project_memory_docs (
 project_id TEXT NOT NULL, layer TEXT NOT NULL CHECK(layer IN ('current','decisions','conventions','tasks','archive')),
 slug TEXT NOT NULL, content TEXT NOT NULL CHECK(length(CAST(content AS BLOB)) <= 65536),
 rev INTEGER NOT NULL CHECK(rev > 0), content_hash TEXT NOT NULL,
 PRIMARY KEY(project_id,layer,slug)
);
CREATE TABLE IF NOT EXISTS project_memory_revisions (
 rev_id TEXT PRIMARY KEY NOT NULL, project_id TEXT NOT NULL, layer TEXT NOT NULL, slug TEXT NOT NULL,
 base_rev INTEGER NOT NULL, new_rev INTEGER NOT NULL CHECK(new_rev = base_rev + 1),
 before_hash TEXT NOT NULL, after_hash TEXT NOT NULL, before_content TEXT NOT NULL, after_content TEXT NOT NULL,
 author TEXT NOT NULL, reviewer TEXT NOT NULL, source_task_id TEXT NOT NULL, source_attempt_id TEXT NOT NULL,
 reason TEXT NOT NULL, created_at INTEGER NOT NULL, proposal_id TEXT, reverts_rev_id TEXT,
 UNIQUE(project_id,layer,slug,new_rev)
);
CREATE INDEX IF NOT EXISTS memory_task_source ON project_memory_revisions(project_id,source_task_id) WHERE layer='tasks';
CREATE TABLE IF NOT EXISTS project_memory_proposals (
 proposal_id TEXT PRIMARY KEY NOT NULL, project_id TEXT NOT NULL, layer TEXT NOT NULL, slug TEXT NOT NULL,
 base_rev INTEGER NOT NULL CHECK(base_rev >= 0), proposed_content TEXT NOT NULL CHECK(length(CAST(proposed_content AS BLOB)) <= 65536),
 evidence_refs TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('pending','approved','rejected')),
 author TEXT NOT NULL, source_task_id TEXT NOT NULL, source_attempt_id TEXT NOT NULL,
 reviewer TEXT, reason TEXT
);
CREATE VIEW IF NOT EXISTS dream_trace AS
 SELECT a.project_id,a.rev_id AS archive,o.rev_id AS original,s.rev_id AS source_edit
 FROM project_memory_revisions a JOIN project_memory_revisions o
 ON o.project_id=a.project_id AND o.rev_id=substr(a.slug,7)
 JOIN project_memory_revisions s ON (s.project_id,s.layer,s.slug,s.base_rev)=(o.project_id,o.layer,o.slug,o.new_rev)
 WHERE a.layer='archive' AND a.slug GLOB 'dream-*' AND a.new_rev=1 AND o.layer IN ('current','tasks')
 AND a.author='collie-dream' AND s.author=a.author AND s.reviewer=a.reviewer
 AND a.reason='Dream incremental archive' AND s.reason=a.reason AND s.before_hash=o.after_hash;
CREATE TABLE IF NOT EXISTS proposal_clock(proposal_id TEXT PRIMARY KEY, observed_at INTEGER NOT NULL, legacy INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS proposal_stamp AFTER INSERT ON project_memory_proposals BEGIN
 INSERT INTO proposal_clock VALUES(new.proposal_id,CAST(unixepoch('subsec')*1000 AS INTEGER),0);
END;
INSERT OR IGNORE INTO proposal_clock SELECT proposal_id,CAST(unixepoch('subsec')*1000 AS INTEGER),1 FROM project_memory_proposals;
CREATE INDEX IF NOT EXISTS project_memory_proposal_queue ON project_memory_proposals(project_id,status);
CREATE TABLE IF NOT EXISTS context_packets (
 packet_key TEXT PRIMARY KEY, session_key TEXT NOT NULL, project_id TEXT NOT NULL,
 native_session TEXT NOT NULL DEFAULT '', first_turn INTEGER NOT NULL, packet TEXT NOT NULL, versions TEXT NOT NULL,
 delivered_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS context_session ON context_packets(session_key,project_id,delivered_at);
CREATE INDEX IF NOT EXISTS context_window ON context_packets(delivered_at);
CREATE TABLE IF NOT EXISTS memory_review_events (
 kind TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS memory_review_window ON memory_review_events(created_at);
CREATE TRIGGER IF NOT EXISTS memory_proposal_rejected AFTER UPDATE OF status ON project_memory_proposals
 WHEN old.status='pending' AND new.status='rejected' BEGIN
 INSERT INTO memory_review_events VALUES('rejected',CAST(unixepoch('subsec')*1000 AS INTEGER)); END;
COMMIT;
`

func openDB(path string) (*sql.DB, error) {
	db, err := openObservedSQLite(sqliteURI(path, "_pragma=busy_timeout(5000)"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + taskLedgerSchema + projectMemorySchema + storageSchema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateTriggerKeys(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := migratePitfalls(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateEngineTurnWatch(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateReviewLedger(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureIncrementalAutoVacuum(db, path); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrateEngineTurnWatch(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(engine_turn_watch)`)
	if err != nil {
		return err
	}
	hasType, hasStreak := false, false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		switch name {
		case "tool_err_type":
			hasType = true
		case "tool_err_streak":
			hasStreak = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if hasType && hasStreak {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !hasType {
		if _, err := tx.Exec(`ALTER TABLE engine_turn_watch ADD COLUMN tool_err_type TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !hasStreak {
		if _, err := tx.Exec(`ALTER TABLE engine_turn_watch ADD COLUMN tool_err_streak INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func migratePitfalls(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(pitfalls)`)
	if err != nil {
		return err
	}
	hasLastHitAt := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "last_hit_at" {
			hasLastHitAt = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if hasLastHitAt {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE pitfalls ADD COLUMN last_hit_at TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE pitfalls SET last_hit_at = updated_at WHERE last_hit_at = '' AND hits > 0`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateTriggerKeys(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(triggers)`)
	if err != nil {
		return err
	}
	hasKeyCol := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "key" {
			hasKeyCol = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var idxName string
	hasUniqueIdx := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='triggers_key_unique'`).Scan(&idxName) == nil
	if hasKeyCol && hasUniqueIdx {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !hasKeyCol {
		if _, err := tx.Exec(`ALTER TABLE triggers ADD COLUMN key TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE triggers SET key = COALESCE(json_extract(data, '$.key'), '') WHERE key = '' AND COALESCE(json_extract(data, '$.key'), '') <> ''`); err != nil {
		return err
	}
	// Clean up any historical duplicate non-empty keys before creating the
	// partial unique index, keeping the earliest trigger (lowest n, at, rowid).
	if _, err := tx.Exec(`UPDATE triggers
		SET key = '', data = json_remove(data, '$.key')
		WHERE key <> ''
		  AND rowid NOT IN (
			SELECT rowid FROM (
				SELECT rowid, ROW_NUMBER() OVER (PARTITION BY key ORDER BY n ASC, at ASC, rowid ASC) AS rn
				FROM triggers
				WHERE key <> ''
			) WHERE rn = 1
		  )`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS triggers_key_unique ON triggers(key) WHERE key <> ''`); err != nil {
		return err
	}
	return tx.Commit()
}

func sqliteAutoVacuumMode(mode int) string {
	switch mode {
	case 0:
		return "NONE"
	case 1:
		return "FULL"
	case 2:
		return "INCREMENTAL"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", mode)
	}
}

func ensureIncrementalAutoVacuum(db *sql.DB, path string) error {
	if isMemorySQLitePath(path) {
		return nil
	}
	var before int
	if err := db.QueryRow("PRAGMA auto_vacuum").Scan(&before); err != nil {
		return err
	}
	if before == 2 {
		return nil
	}
	start := time.Now()
	if _, err := db.Exec("PRAGMA auto_vacuum=INCREMENTAL; VACUUM;"); err != nil {
		return err
	}
	var after int
	if err := db.QueryRow("PRAGMA auto_vacuum").Scan(&after); err != nil {
		return err
	}
	log.Printf("sqlite auto_vacuum migrated: path=%s before=%d(%s) after=%d(%s) elapsed=%s",
		path, before, sqliteAutoVacuumMode(before), after, sqliteAutoVacuumMode(after), time.Since(start).Round(time.Millisecond))
	return nil
}

func isMemorySQLitePath(path string) bool {
	p := strings.TrimSpace(strings.ToLower(path))
	return p == "" || p == ":memory:" || strings.HasPrefix(p, ":memory:") || strings.Contains(p, "mode=memory")
}

// openReadOnlyDB opens a dedicated read-only SQLite pool (MaxOpenConns=4) for
// concurrent WAL readers. In-memory databases gracefully fall back to fallback.
func openReadOnlyDB(path string, fallback *sql.DB) (*sql.DB, error) {
	if isMemorySQLitePath(path) {
		return fallback, nil
	}
	roDB, err := openObservedSQLite(sqliteURI(path, "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"))
	if err != nil {
		return nil, err
	}
	roDB.SetMaxOpenConns(4)
	roDB.SetMaxIdleConns(4)
	if err := roDB.Ping(); err != nil {
		_ = roDB.Close()
		return nil, err
	}
	return roDB, nil
}

func idNum(id string) int64 {
	n, _ := strconv.ParseInt(strings.TrimLeft(id, "abcdefghijklmnopqrstuvwxyz"), 10, 64)
	return n
}

func loadRows[T any](db *sql.DB, q string, into func(*T), args ...any) error {
	return loadRowsContext(context.Background(), db, q, into, args...)
}

func loadRowsContext[T any](ctx context.Context, db *sql.DB, q string, into func(*T), args ...any) error {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return err
		}
		v := new(T)
		if json.Unmarshal([]byte(data), v) == nil {
			into(v)
		}
	}
	return rows.Err()
}

const upsertWorkerStarts = `INSERT INTO kv(k,v) VALUES('worker_starts',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`

// Older snapshots can have a pane instead of pane_id and no driver.
type storedWorker struct {
	Worker
	Pane string `json:"pane"`
}

func (row *storedWorker) historyView() *Worker {
	w := &row.Worker
	w.PaneID = firstNonEmpty(w.PaneID, row.Pane)
	if w.Driver == "" {
		w.Driver = "legacy"
	}
	if w.Driver == "legacy" && engineDriverName(kinds[w.Kind]) != "" {
		// Preserve the stored status and pane for display, without taking ownership.
		w.Ended, w.historicalPTY = true, true
	}
	return w
}

func readStoredWorker(ctx context.Context, db *sql.DB, name string) (*Worker, error) {
	var raw []byte
	if err := db.QueryRowContext(ctx, "SELECT data FROM workers WHERE name=?", name).Scan(&raw); err != nil {
		return nil, err
	}
	var row storedWorker
	if err := json.Unmarshal(raw, &row); err != nil {
		return nil, err
	}
	return row.historyView(), nil
}

func loadState(db *sql.DB, home string) (*State, error) {
	st := defaultState(home)
	kv := map[string]string{}
	rows, err := db.Query(`SELECT k, v FROM kv`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		kv[k] = v
	}
	rows.Close()
	if v, ok := kv["seq"]; ok {
		st.Seq, _ = strconv.Atoi(v)
	}
	if v, ok := kv["settings"]; ok {
		json.Unmarshal([]byte(v), &st.Settings)
		s := &st.Settings
		if s.RouterKind == "gemini" {
			s.RouterKind, s.RouterModel, s.RouterEffort, s.RouterArgs = "codex", "", "", nil
		}
		if s.WorkerKind == "gemini" {
			s.WorkerKind, s.WorkerModel, s.WorkerEffort = "codex", "", ""
		}
	}
	if v, ok := kv["policies"]; ok {
		json.Unmarshal([]byte(v), &st.Policies)
	}
	if v, ok := kv["dismissed"]; ok {
		var ids []string
		if json.Unmarshal([]byte(v), &ids) == nil {
			for _, id := range ids {
				if id != "" {
					st.Dismissed[id] = true
				}
			}
		}
	}

	if raw := kv["worker_starts"]; raw != "" {
		json.Unmarshal([]byte(raw), &st.WorkerStarts)
	}

	if raw := kv["restart_deliveries"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &st.restart); err != nil { return nil, err }
	}
	var trig []*Trigger
	err = loadRows(db, `SELECT data FROM (SELECT data, n FROM triggers ORDER BY n DESC LIMIT 600) ORDER BY n`, func(t *Trigger) { trig = append(trig, t) })
	if err != nil {
		return nil, err
	}
	// Keep older queued triggers in ascending ID order too.
	seen := map[string]bool{}
	for _, t := range trig {
		seen[t.ID] = true
	}
	var older []*Trigger
	err = loadRows(db, `SELECT data FROM triggers WHERE status='queued' ORDER BY n`, func(t *Trigger) {
		if !seen[t.ID] {
			older = append(older, t)
		}
	})
	if err != nil {
		return nil, err
	}
	st.Triggers = append(older, trig...)
	loadRows(db, `SELECT data FROM (SELECT data, n FROM entries ORDER BY n DESC LIMIT 600) ORDER BY n`, func(e *Entry) { st.Entries = append(st.Entries, e) })
	loadRows(db, `SELECT data FROM threads ORDER BY last_at DESC LIMIT 500`, func(t *Thread) { st.Threads[t.ID] = t })
	startsChanged := false
	loadWorker := func(row *storedWorker) {
		w := row.historyView()
		st.Workers[w.Name] = w
		// v0.2.61 wrote Note only on failure. stop changed the status to gone
		// but retained that diagnostic; a normal stop left Note empty.
		stoppedAfterFailure := w.Ended && w.Status == "gone" && strings.TrimSpace(w.Note) != "" &&
			w.LastReport == "" && w.ReportAt.IsZero()
		old, exists := st.WorkerStarts[w.Machine][kinds[w.Kind]]
		// v0.2.62 inferred "started" from a pane ID even for that stopped
		// worker. Correct only the matching attempt, preserving later history.
		repair := stoppedAfterFailure && old.Result == "started" && old.Name != "" && old.Name == w.Name &&
			!old.At.IsZero() && old.At.Equal(w.CreatedAt)
		if exists && !old.At.Before(w.CreatedAt) && !repair {
			return
		}
		result, detail := "unknown", ""
		switch {
		case w.LastReport != "":
			result = "replied"
		case w.Status == "failed" || stoppedAfterFailure:
			result, detail = "failed", w.Note
		case w.Status == "blocked":
			result = "blocked"
		case w.PaneID != "" || structuredDriver(w.Driver) && w.HandleID != "":
			result = "started"
		}
		st.recordWorkerStart(w, result, detail)
		startsChanged = true
	}
	// Retire workers with neither a structured driver nor a supported worker
	// pane before selecting the working set. Patch the stored JSON in place
	// so older fields (including "pane") survive the repair.
	_, err = db.Exec(`UPDATE workers SET data = json_set(data, '$.ended', json('true'), '$.status', 'gone')
		WHERE COALESCE(json_extract(data,'$.ended'), 0) = 0
		  AND (COALESCE(json_extract(data,'$.driver'), '') IN ('', 'legacy', 'rpc')
		       OR COALESCE(json_extract(data,'$.kind'), '') = 'pi')
		  AND COALESCE(json_extract(data,'$.kind'), '') <> 'claude'`)
	if err != nil {
		return nil, err
	}
	err = loadRows(db, `SELECT data FROM workers WHERE COALESCE(json_extract(data,'$.ended'), 0) = 0 ORDER BY created_at DESC`, loadWorker)
	if err != nil {
		return nil, err
	}
	err = loadRows(db, `SELECT data FROM workers WHERE json_extract(data,'$.ended') = 1 ORDER BY created_at DESC LIMIT ?`, loadWorker, keepEndedWorkers)
	if err != nil {
		return nil, err
	}
	for _, w := range st.Workers {
		if err := w.loadReports(db); err != nil {
			return nil, err
		}
	}
	if startsChanged {
		history, err := json.Marshal(st.WorkerStarts)
		if err != nil {
			return nil, err
		}
		if _, err := db.Exec(upsertWorkerStarts, string(history)); err != nil {
			return nil, err
		}
	}
	loadRows(db, `SELECT data FROM timers`, func(t *Timer) { st.Timers = append(st.Timers, t) })
	return st, nil
}

// stateDelta describes which entities changed since the last flush.
// When full is true, the entire in-memory working set is upserted.
type stateDelta struct {
	chat          *chatReceipt
	full          bool
	triggers      map[string]bool
	entries       map[string]bool
	workers       map[string]bool
	threads       map[string]bool
	timers        map[string]bool
	kv            map[string]bool
	deletedTimers []string
}

func (d *stateDelta) empty() bool {
	if d == nil {
		return false
	}
	return !d.full &&
		len(d.triggers) == 0 &&
		len(d.entries) == 0 &&
		len(d.workers) == 0 &&
		len(d.threads) == 0 &&
		len(d.timers) == 0 &&
		len(d.kv) == 0 &&
		len(d.deletedTimers) == 0
}

// saveState upserts the full in-memory working set in one transaction.
func saveState(db *sql.DB, st *State, deletedTimers []string) error {
	return saveStateDelta(db, st, &stateDelta{full: true, deletedTimers: deletedTimers})
}

// saveStateDelta incrementally upserts only dirty entities (or the full working
// set when delta is nil or delta.full is true) in one transaction using prepared statements.
func saveStateDelta(db *sql.DB, st *State, delta *stateDelta) error {
	if delta == nil {
		delta = &stateDelta{full: true}
	}
	if delta.empty() {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }

	if delta.full || len(delta.kv) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`)
		if err != nil {
			return err
		}
		putKV := func(k, v string) error {
			if !delta.full && !delta.kv[k] {
				return nil
			}
			_, err := stmt.Exec(k, v)
			return err
		}
		if err := putKV("seq", strconv.Itoa(st.Seq)); err != nil {
			stmt.Close()
			return err
		}
		if delta.kv["restart_deliveries"] || (delta.full && st.restart != nil) {
			if err := putKV("restart_deliveries", js(st.restart)); err != nil {
				stmt.Close()
				return err
			}
		}
		if delta.full || delta.kv["settings"] {
			if err := putKV("settings", js(st.Settings)); err != nil {
				stmt.Close()
				return err
			}
		}
		if delta.full || delta.kv["worker_starts"] {
			if err := putKV("worker_starts", js(st.WorkerStarts)); err != nil {
				stmt.Close()
				return err
			}
		}
		if delta.full || delta.kv["policies"] {
			if err := putKV("policies", js(st.Policies)); err != nil {
				stmt.Close()
				return err
			}
		}
		if delta.full || delta.kv["dismissed"] {
			dismissed := make([]string, 0, len(st.Dismissed))
			for id, on := range st.Dismissed {
				if on && id != "" {
					dismissed = append(dismissed, id)
				}
			}
			sort.Slice(dismissed, func(i, j int) bool {
				ni, nj := idNum(dismissed[i]), idNum(dismissed[j])
				if ni != nj {
					return ni < nj
				}
				return dismissed[i] < dismissed[j]
			})
			if err := putKV("dismissed", js(dismissed)); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	if delta.full || len(delta.triggers) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO triggers(id,n,at,status,source,thread,key,data) VALUES(?,?,?,?,?,?,?,?)
		     ON CONFLICT(id) DO UPDATE SET status=excluded.status, key=excluded.key, data=excluded.data`)
		if err != nil {
			return err
		}
		for _, t := range st.Triggers {
			if !delta.full && !delta.triggers[t.ID] {
				continue
			}
			if _, err := stmt.Exec(t.ID, idNum(t.ID), t.At.Unix(), t.Status, t.Source, t.Thread, t.Key, js(t)); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	if delta.full || len(delta.threads) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO threads(id,last_at,data) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET last_at=excluded.last_at, data=excluded.data`)
		if err != nil {
			return err
		}
		if delta.full {
			for _, th := range st.Threads {
				if _, err := stmt.Exec(th.ID, th.LastAt.Unix(), js(th)); err != nil {
					stmt.Close()
					return err
				}
			}
		} else {
			for id := range delta.threads {
				th := st.Threads[id]
				if th == nil {
					continue
				}
				if _, err := stmt.Exec(th.ID, th.LastAt.Unix(), js(th)); err != nil {
					stmt.Close()
					return err
				}
			}
		}
		stmt.Close()
	}

	if delta.full || len(delta.workers) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO workers(name,created_at,data) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET data=excluded.data`)
		if err != nil {
			return err
		}
		if delta.full {
			for _, w := range st.Workers {
				if w.historicalPTY {
					continue
				}
				if _, err := stmt.Exec(w.Name, w.CreatedAt.Unix(), js(w)); err != nil {
					stmt.Close()
					return err
				}
			}
		} else {
			for name := range delta.workers {
				w := st.Workers[name]
				if w == nil || w.historicalPTY {
					continue
				}
				if _, err := stmt.Exec(w.Name, w.CreatedAt.Unix(), js(w)); err != nil {
					stmt.Close()
					return err
				}
			}
		}
		stmt.Close()
	}

	if delta.full || len(delta.entries) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`)
		if err != nil {
			return err
		}
		for _, e := range st.Entries {
			if !delta.full && !delta.entries[e.ID] {
				continue
			}
			if _, err := stmt.Exec(e.ID, idNum(e.ID), e.At.Unix(), e.Thread, js(e)); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	if delta.full || len(delta.timers) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO timers(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`)
		if err != nil {
			return err
		}
		for _, t := range st.Timers {
			if !delta.full && !delta.timers[t.ID] {
				continue
			}
			if _, err := stmt.Exec(t.ID, js(t)); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	if len(delta.deletedTimers) > 0 {
		stmt, err := tx.Prepare(`DELETE FROM timers WHERE id=?`)
		if err != nil {
			return err
		}
		for _, id := range delta.deletedTimers {
			if _, err := stmt.Exec(id); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	if c := delta.chat; c != nil && c.clientID != "" {
		if _, err := tx.Exec(`INSERT INTO chat_receipts(client_id,digest,entry_id,trigger_id) VALUES(?,?,?,?)`, c.clientID, c.digest, c.entry, c.trigger); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// threadHistory reads older triggers of a thread straight from the DB, for
// recall beyond the in-memory working set.
func threadHistory(db *sql.DB, thread string, before int64, limit int) []*Trigger {
	var out []*Trigger
	loadRows(db, `SELECT data FROM triggers WHERE thread = ? AND n < ? ORDER BY n DESC LIMIT ?`,
		func(t *Trigger) { out = append(out, t) }, thread, before, limit)
	return out
}

// entryHistory reads a thread's chat from before entry number `before`,
// newest first, straight from the DB (memory keeps only the recent ones).
func entryHistory(db *sql.DB, thread string, before int64, limit int) []*Entry {
	var out []*Entry
	loadRows(db, `SELECT data FROM entries WHERE thread = ? AND n < ? ORDER BY n DESC LIMIT ?`,
		func(e *Entry) { out = append(out, e) }, thread, before, limit)
	return out
}
