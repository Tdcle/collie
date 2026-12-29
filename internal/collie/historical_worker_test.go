package collie

import "testing"

func TestHistoricalWorkerEvidence(t *testing.T) {
	t.Parallel()
	e := &Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "A"}
	w := &Worker{Name: "w", Thread: mainThread, Topic: "B", AttemptID: "a"}
	report := &Trigger{ID: "t2", Source: "worker", Ref: "w", SourceAttemptID: "a", Thread: mainThread}
	sp := &Super{st: &State{Entries: []*Entry{e}, Workers: map[string]*Worker{"w": w}}, lastRouter: []*Trigger{report}}
	check := func(want string) {
		t.Helper()
		q := sp.quoteLocked("e1")
		if q.Entry != "e1" || sp.historicalWorkerLocked(e, mainThread) != want {
			t.Fatalf("wrong attribution, want %q", want)
		}
	}
	check("")
	w.Topic = "A"
	check("w")
	w.Topic = ""
	check("")
	w.OriginEntry = e.ID
	check("w")
	human := &Trigger{Source: "chat", Ref: "e1", Thread: mainThread}
	sp.routerDelivering = []*Trigger{human}
	check("")
	sp.routerDelivering = nil
	sp.lastRouter = append(sp.lastRouter, human)
	check("")
	sp.lastRouter = []*Trigger{report}
	report.SourceAttemptID = "older"
	check("")
}
