package collie

import (
	"context"
	"database/sql/driver"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHubDirectoryExclusiveLock(t *testing.T) {
	t.Parallel()
	const env = "GO_TEST_COLLIE_LOCK_DIR"
	if dir := os.Getenv(env); dir != "" {
		if f, err := acquireHubDirLock(dir); err == nil {
			f.Close()
			t.Fatal("second process acquired lock")
		}
		return
	}
	dir := t.TempDir()
	f, err := acquireHubDirLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHubDirectoryExclusiveLock$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := acquireHubDirLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

func TestSQLiteReconnectImmediateAndPragmas(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	other, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		t.Fatal(err)
	}
	conn.Close()
	for key, want := range map[string]string{"busy_timeout": "5000", "synchronous": "1", "journal_mode": "wal", "auto_vacuum": "2", "journal_size_limit": "16777216", "wal_autocheckpoint": "1000"} {
		var got string
		if err := db.QueryRow("PRAGMA " + key).Scan(&got); err != nil || got != want {
			t.Fatalf("%s=%s want %s: %v", key, got, want, err)
		}
	}
	if _, err := other.Exec("PRAGMA busy_timeout=1"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = other.Exec("INSERT INTO kv VALUES('external','1')"); err == nil || poolStats(other).Busy == 0 {
		t.Fatalf("second writer not excluded: %v", err)
	}
	if _, err = tx.Exec("INSERT INTO kv VALUES('first','1')"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil || poolStats(db).Transactions == 0 {
		t.Fatal("transaction observation", err)
	}
	if _, err = other.Exec("INSERT INTO kv VALUES('external','2')"); err != nil {
		t.Fatal(err)
	}
}

// Cancel precisely while modernc is handing a stepped statement to the
// observer. A leaked cursor makes the next checkpoint fail with LOCKED (6).
type cancelOnQuery struct {
	sqliteConn
	cancel context.CancelFunc
}

func (c cancelOnQuery) QueryContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Rows, error) {
	r, err := c.sqliteConn.QueryContext(ctx, q, a)
	c.cancel()
	return r, err
}

type cancelOnStmt struct {
	driver.Stmt
	cancel context.CancelFunc
}

func (c cancelOnStmt) QueryContext(ctx context.Context, a []driver.NamedValue) (driver.Rows, error) {
	r, err := c.Stmt.(driver.StmtQueryContext).QueryContext(ctx, a)
	c.cancel()
	return r, err
}
func TestSQLiteCancelledRowsReleaseWAL(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	other, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for _, prepared := range []bool{false, true} {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		err = conn.Raw(func(raw any) error {
			c := raw.(*observedConn)
			const q = "SELECT name FROM sqlite_master"
			if prepared {
				stmt, err := c.sqliteConn.PrepareContext(ctx, q)
				if err != nil {
					return err
				}
				defer stmt.Close()
				s := observedStmt{cancelOnStmt{stmt, cancel}, c.pool}
				_, err = s.QueryContext(ctx, nil)
				return err
			}
			wrapper := observedConn{cancelOnQuery{c.sqliteConn, cancel}, c.pool, c.id}
			_, err := wrapper.QueryContext(ctx, q, nil)
			return err
		})
		cancel()
		conn.Close()
		if !errors.Is(err, context.Canceled) {
			t.Fatal("expected cancellation", err)
		}
		var busy, frames, done int
		if err := db.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done); err != nil || busy != 0 {
			t.Fatal("locked checkpoint", err)
		}
		if _, err := other.Exec("INSERT OR REPLACE INTO kv VALUES('external','ok')"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT OR REPLACE INTO kv VALUES('local','ok')"); err != nil {
			t.Fatal("poisoned writer", err)
		}
	}
}

func TestChatInboxWriterContention(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	body := chatRequest{ClientID: inboxID, Text: "hello"}
	conn, err := sp.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err = sp.chatReceipt(ctx, body); err != nil {
		t.Fatal("receipt waited for writer", err)
	}
	before := sp.db.Stats().WaitCount
	done := make(chan int, 2)
	for range 2 {
		go func() {
			w := httptest.NewRecorder()
			s.superSay(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"client_id":"`+inboxID+`","text":"hello"}`)))
			done <- w.Code
		}()
	}
	for sp.db.Stats().WaitCount == before {
		if ctx.Err() != nil {
			t.Fatal("chat did not reach writer")
		}
		time.Sleep(time.Millisecond)
	}
	if !sp.mu.TryLock() {
		t.Fatal("chat held state lock waiting for writer")
	}
	sp.addEntryLocked("user", mainThread, "concurrent", "", "")
	sp.mu.Unlock()
	conn.Close()
	for range 2 {
		if code := <-done; code != 200 {
			t.Fatal(code)
		}
	}
	if len(sp.st.Triggers) != 1 || len(sp.st.Entries) != 2 || sp.st.Entries[0].Text != "hello" || sp.st.Entries[1].Text != "concurrent" {
		t.Fatal("lost or duplicate chat")
	}
}

func TestSQLitePinnedReaderAllowsChatAndPassiveCheckpoint(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	tx, err := sp.readDB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRow("SELECT count(*) FROM entries").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err = sp.db.Exec("INSERT INTO kv VALUES('wal-test',zeroblob(32768))"); err != nil {
		t.Fatal(err)
	}
	prev := storageWALCheckpointThreshold
	storageWALCheckpointThreshold = 1
	defer func() { storageWALCheckpointThreshold = prev }()
	triggered, busy, frames, done, err := maybeCheckpointWAL(t.Context(), sp.db)
	if err != nil || !triggered || busy != 0 || done >= frames {
		t.Fatalf("pinned reader: %v busy=%d frames=%d done=%d err=%v", triggered, busy, frames, done, err)
	}
	w := httptest.NewRecorder()
	s.superSay(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"text":"still writable"}`)))
	if w.Code != 200 {
		t.Fatal(w)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, _, frames, done, err = maybeCheckpointWAL(t.Context(), sp.db); err != nil || frames != done {
		t.Fatal(frames, done, err)
	}
}

func TestNotebookCacheReaderReplacement(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	db := sp.readDB()
	idx, err := sp.notebookCache.read(t.Context(), db, sp.notebookRev.Load())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxIdleConns(0)
	db.SetMaxIdleConns(4)
	if _, err = sp.db.Exec("INSERT INTO kv VALUES('new-version','1')"); err != nil {
		t.Fatal(err)
	}
	next, err := sp.notebookCache.read(t.Context(), db, sp.notebookRev.Load())
	if err != nil || idx != next {
		t.Fatal("notebookCache should reuse index across connection replacements and unrelated kv writes", err)
	}
	sp.bumpNotebookRev()
	reloaded, err := sp.notebookCache.read(t.Context(), db, sp.notebookRev.Load())
	if err != nil || reloaded == idx {
		t.Fatal("notebookCache failed to invalidate when notebookRev incremented", err)
	}
}
