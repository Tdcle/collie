package collie

import (
	"testing"
	"time"
)

func TestControlledRestartDrainsAndRestores(t *testing.T) {
	srv, sp, _ := newMockHerdrEnv(t, nil)
	sent := sp.Ingest("chat", mainThread, "you", "first", "", "", "e1")
	queued := sp.Ingest("chat", mainThread, "you", "second", "", "", "e2")
	sp.deliveryGate.RLock()
	done := make(chan error, 1)
	go func() {
		release, err := sp.drainDeliveries()
		if err == nil {
			release()
		}
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("restart passed an outstanding submission")
	case <-time.After(20 * time.Millisecond):
	}
	sp.mu.Lock()
	sent.Status = "delivered"
	sp.markTriggerDirtyLocked(sent.ID)
	sp.routerAskedAt = time.Now()
	sp.routerAskedChat = true
	sp.lastRouter = []*Trigger{sent}
	sp.st.Workers["waiting"] = &Worker{Name: "waiting", AttemptID: "attempt", FirstTurn: "queued", DeliveryPending: true}
	sp.markWorkerDirtyLocked("waiting")
	sp.mu.Unlock()
	sp.deliveryGate.RUnlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	restored, err := newSuper(srv, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	if len(restored.lastRouter) != 1 || restored.lastRouter[0] != restored.st.trigger(sent.ID) || restored.lastRouter[0].Status != "delivered" || !restored.routerAskedChat || restored.routerAskedAt.IsZero() {
		t.Fatal("lost submitted turn")
	}
	if !restored.st.Workers["waiting"].DeliveryPending {
		t.Fatal("lost pending attempt receipt")
	}
	next := restored.Ingest("chat", mainThread, "you", "third", "", "", "e3")
	if got := restored.recoveryBatch([]*Trigger{next, restored.st.trigger(queued.ID)}); len(got) != 1 || got[0].ID != queued.ID {
		t.Fatal("new message overtook recovered queue")
	}
}
func TestControlledRestartAtomicCheckpoint(t *testing.T) {
	_, sp, _ := newMockHerdrEnv(t, nil)
	sp.Ingest("chat", mainThread, "you", "unsaved", "", "", "")
	if _, err := sp.db.Exec("CREATE TRIGGER fail_save BEFORE INSERT ON triggers BEGIN SELECT RAISE(ABORT,'test failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.drainDeliveries(); err == nil {
		t.Fatal("checkpoint succeeded without trigger")
	}
	var n int
	if err := sp.db.QueryRow("SELECT count(*) FROM kv WHERE k='restart_deliveries'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial checkpoint: %d %v", n, err)
	}
}
