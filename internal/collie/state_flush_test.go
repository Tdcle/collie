package collie

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// Occupy the only writer connection. WaitCount proves that flush has
// finished its snapshot and is waiting inside database/sql.
func blockStateFlush(t *testing.T, sp *Super) (func(), <-chan error) {
	t.Helper()
	conn := ledgerOK[*sql.Conn](t)(sp.db.Conn(context.Background()))
	release := func() { _ = conn.Close() }
	t.Cleanup(release)
	before := sp.db.Stats().WaitCount
	done := make(chan error, 1)
	go func() { done <- sp.flush() }()
	deadline := time.Now().Add(5 * time.Second)
	for sp.db.Stats().WaitCount == before {
		if time.Now().After(deadline) {
			t.Fatal("flush never reached the writer pool")
		}
		time.Sleep(time.Millisecond)
	}
	if !sp.mu.TryLock() {
		t.Fatal("flush holds global lock while waiting for writer")
	}
	sp.mu.Unlock()
	return release, done
}

func TestFlushUnlockedAndOrdered(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.mu.Lock()
	e := sp.addEntryOptsLocked("user", mainThread, "old", "", "", &Quote{Text: "old"}, []string{"old"})
	e.Pick = &DecisionPick{Choice: "old"}
	sp.mu.Unlock()
	// Record both commits, so the final value alone cannot mask aliasing.
	ledgerOK[sql.Result](t)(sp.db.Exec(`CREATE TABLE writes(v TEXT);
 CREATE TRIGGER capture BEFORE INSERT ON entries BEGIN
 INSERT INTO writes VALUES(json_extract(new.data,'$.text')||json_extract(new.data,'$.options[0]')||json_extract(new.data,'$.pick.choice')||json_extract(new.data,'$.re.text')); END`))
	release, first := blockStateFlush(t, sp)
	sp.mu.Lock()
	e.Text, e.Options[0], e.Pick.Choice, e.Re.Text = "new", "new", "new", "new"
	sp.markEntryDirtyLocked(e.ID)
	// The first success must not trim a row dirtied after capture.
	for i := 0; i < 600; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{ID: sp.st.nextID("e")})
	}
	sp.markKVDirtyLocked("seq")
	sp.mu.Unlock()
	second := make(chan error, 1)
	go func() { second <- sp.flush() }()
	release()
	for _, result := range []<-chan error{first, second} {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	var writes string
	if err := sp.db.QueryRow("SELECT group_concat(v, ',' ORDER BY rowid) FROM writes").Scan(&writes); err != nil || writes != "oldoldoldold,newnewnewnew" {
		t.Fatalf("commit order or snapshot changed: %q %v", writes, err)
	}
}

func TestFlushFailureMergesConcurrentMarks(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	exec := func(q string) { t.Helper(); ledgerOK[sql.Result](t)(sp.db.Exec(q)) }
	exec(`INSERT INTO timers VALUES ('m1','{}'),('m2','{}');
 CREATE TRIGGER abort_flush BEFORE INSERT ON entries BEGIN SELECT RAISE(ABORT,'failure'); END`)
	sp.mu.Lock()
	e := sp.addEntryLocked("user", mainThread, "old", "", "")
	sp.addEntryLocked("user", mainThread, "only in first snapshot", "", "")
	sp.deletedTimers = []string{"m1"}
	sp.mu.Unlock()
	release, result := blockStateFlush(t, sp)
	sp.mu.Lock()
	e.Text = "latest"
	sp.markEntryDirtyLocked(e.ID)
	newEntry := sp.addEntryLocked("user", mainThread, "second", "", "")
	sp.deletedTimers = append(sp.deletedTimers, "m2")
	sp.mu.Unlock()
	tr := sp.Ingest("chat", mainThread, "user", "queued", "", "", "")
	release()
	if err := <-result; err == nil {
		t.Fatal("expected failure")
	}
	if !sp.dirty || sp.dirtyFull || !sp.dirtyEntries[e.ID] || !sp.dirtyEntries[newEntry.ID] || !sp.dirtyTriggers[tr.ID] || len(sp.deletedTimers) != 2 || len(sp.flushTimes.snapshot(0)) != 0 {
		t.Fatal("failed delta was lost, widened, or counted as successful")
	}
	exec("DROP TRIGGER abort_flush")
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	st := ledgerOK[*State](t)(loadState(sp.db, sp.dir))
	if len(st.Entries) != 3 || st.Entries[0].Text != "latest" || st.Entries[1].Text != "only in first snapshot" || st.Entries[2].Text != "second" || st.trigger(tr.ID) == nil || len(st.Timers) != 0 || st.Seq != sp.st.Seq {
		t.Fatal("retry did not persist merged live state")
	}
}

func TestFlushFullSnapshotAndFailure(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.st.Workers["w"] = &Worker{Name: "w", Identity: &dispatchIdentity{Sources: map[string]string{"k": "old"}}, EngineOpen: &OpenSpec{Identity: &dispatchIdentity{Sources: map[string]string{"k": "old"}}}, Artifacts: []ReportArtifact{{Name: "old"}}}
	sp.st.WorkerStarts["a"] = map[string]workerStart{"k": {Name: "old"}}
	sp.st.Policies[0].Allow = []string{"old"}
	sp.st.Settings.RouterArgs = []string{"old"}
	sp.st.restart = &deliveryCheckpoint{TriggerIDs: []string{"old"}}
	sp.changed()
	d := sp.buildDeltaLocked()
	snap := sp.st.flushSnapshot(d)
	w := sp.st.Workers["w"]
	w.Identity.Sources["k"], w.EngineOpen.Identity.Sources["k"], w.Artifacts[0].Name = "new", "new", "new"
	sp.st.WorkerStarts["a"]["k"] = workerStart{Name: "new"}
	sp.st.Policies[0].Allow[0], sp.st.Settings.RouterArgs[0], sp.st.restart.TriggerIDs[0] = "new", "new", "new"
	sw := snap.Workers["w"]
	for _, v := range []string{sw.Identity.Sources["k"], sw.EngineOpen.Identity.Sources["k"], sw.Artifacts[0].Name, snap.WorkerStarts["a"]["k"].Name, snap.Policies[0].Allow[0], snap.Settings.RouterArgs[0], snap.restart.TriggerIDs[0]} {
		if v != "old" {
			t.Fatal("aliased full snapshot")
		}
	}
	ledgerOK[sql.Result](t)(sp.db.Exec("CREATE TRIGGER abort_full BEFORE INSERT ON workers BEGIN SELECT RAISE(ABORT,'failure'); END"))
	if err := sp.flush(); err == nil || !sp.dirtyFull {
		t.Fatal("full retry lost")
	}
	ledgerOK[sql.Result](t)(sp.db.Exec("DROP TRIGGER abort_full"))
	if err := sp.flush(); err != nil || sp.dirty {
		t.Fatal(err)
	}
}

func TestFlushNoImplicitFullWrite(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.st.Workers["untouched"] = &Worker{Name: "untouched"}
	ledgerOK[sql.Result](t)(sp.db.Exec("CREATE TRIGGER reject_full BEFORE INSERT ON workers BEGIN SELECT RAISE(ABORT,'unexpected worker write'); END"))
	sp.wakeSubscribers()
	if sp.dirty {
		t.Fatal("subscriber notification scheduled a write")
	}
	sp.dirty = true
	if err := sp.flush(); err != nil || len(sp.flushTimes.snapshot(0)) != 0 {
		t.Fatal("empty delta flushed", err)
	}
	for i := 0; i < 2; i++ {
		sp.Reply(mainThread, fmt.Sprint(i), "", []string{"yes", "no"}, false)
	}
	sp.Dismiss(sp.st.Entries[1].ID)
	if sp.dirty {
		t.Fatal("decision changes triggered a full write")
	}
	st := ledgerOK[*State](t)(loadState(sp.db, sp.dir))
	if len(st.Entries) != 2 || st.Entries[0].Pick == nil || st.Entries[1].Pick == nil || len(st.Dismissed) != 2 {
		t.Fatal("decision delta missing")
	}
}
