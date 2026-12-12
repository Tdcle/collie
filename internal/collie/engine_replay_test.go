package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestReplayDriverBoundaries(t *testing.T) {
	cx, agy, pi := NewCodexAppServerDriver(""), NewAgyAcpDriver(""), NewPiRpcDriver("")
	for name, d := range map[string]*stdioEngine{"codex": cx.stdioEngine, "agy": agy.stdioEngine, "pi": pi.stdioEngine} {
		t.Run(name, func(t *testing.T) {
			l, w := failureWorker(t)
			d.session = w.engineRef()
			d.turn = &engineTurn{id: "native", cancel: func() {}}
			for range 128 {
				d.emit(Delta{d.header("native"), "id", "a"})
			}
			if d.overflow || len(d.events) != 128 {
				t.Fatal("early overflow")
			}
			d.complete("completed", "answer", nil, "")
			if !d.overflow {
				t.Fatal("missing overflow")
			}
			db := ledgerOK[*sql.DB](t)(openSendReceipts(t.TempDir()))
			defer db.Close()
			s := Server{receipts: db}
			m := EngineManager{journal: db}
			h := &EngineHandle{identity: d.session, driver: map[string]EngineDriver{"codex": cx, "agy": agy, "pi": pi}[name], ring: make([]EngineRecord, 512), done: make(chan struct{})}
			for e := range d.events {
				m.publish(h, e)
			}
			if h.latest != 3 {
				t.Fatal("delta merge or outcome lost", h.latest)
			}
			for i := 4; i <= 515; i++ {
				m.publish(h, ToolActivity{d.header("native"), "tool", "test", "completed", json.RawMessage("{}")})
				if i >= 511 && h.After(0, 0).Truncated != (i > 512) {
					t.Fatal(i)
				}
			}
			close(h.done)
			if !h.After(0, 0).Truncated {
				t.Fatal("legacy ring")
			}
			for _, after := range []int{0, 2} {
				q := url.Values{"after": {fmt.Sprint(after)}}
				b := ledgerOK[engineBatch](t)(s.replayBatch(t.Context(), h, d.session, q))
				if !b.More || b.Page.NextCursor != uint64(max(2, after+1)) {
					t.Fatal(b.Page.NextCursor)
				}
				b.Page.more = true
				ledgerOK[string](t)(l.consumeEnginePage(w, b.Page, b.Snapshot))
				// A node restart and a lost ACK must return the same boundary.
				again := ledgerOK[engineBatch](t)(s.replayBatch(t.Context(), nil, d.session, q))
				if again.Page.NextCursor != b.Page.NextCursor || !again.Snapshot.Closed {
					t.Fatal(again)
				}
			}
			if task := ledgerOK[Task](t)(l.GetTask(w.TaskID)); task.ReviewState != ReviewSubmitted {
				t.Fatal(task)
			}
			if err := expireReplay(db, time.Now().Add(2*replayGrace)); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM engine_replay").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if err := ackReplay(db, d.session, 3); err != nil {
				t.Fatal(err)
			}
			if err := expireReplay(db, time.Now().Add(2*replayGrace)); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT count(*) FROM engine_replay").Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		})
	}
}
func TestUnknownStopAndEOF(t *testing.T) {
	for _, kind := range []string{"codex", "agy", "pi"} {
		t.Run(kind, func(t *testing.T) {
			l, w := failureWorker(t)
			v := TurnCompleted{EventHeader: EventHeader{TurnRef{w.engineRef(), "turn"}, 1}, Status: "unexpected", FinalText: "partial"}
			switch kind {
			case "codex":
				d := NewCodexAppServerDriver("")
				d.session = w.engineRef()
				d.turn = &engineTurn{id: "turn", cancel: func() {}}
				if err := d.onFrame(rpcFrame{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"session","turn":{"id":"turn","status":"unexpected"}}`)}); err != nil {
					t.Fatal(err)
				}
				v = (<-d.events).(TurnCompleted)
			case "agy":
				d := NewAgyAcpDriver("")
				d.session = w.engineRef()
				d.turn = &engineTurn{id: "turn", cancel: func() {}}
				d.finishPrompt(rpcReply{data: json.RawMessage(`{"stopReason":"unknown"}`)})
				v = (<-d.events).(TurnCompleted)
			case "pi":
				d := NewPiRpcDriver("")
				d.session = w.engineRef()
				d.turn = &engineTurn{id: "turn", cancel: func() {}}
				d.reason = "length"
				if err := d.onFrame(rpcFrame{Method: "agent_settled", Params: json.RawMessage("{}")}); err != nil {
					t.Fatal(err)
				}
				v = (<-d.events).(TurnCompleted)
				if v.Status != "unconfirmed" || !strings.Contains(string(v.Error), "length") {
					t.Fatal(v)
				}
			}
			p := failurePage(t, w, 2, "transport_closed", "done")
			p.Records = append([]EngineRecord{{1, ledgerOK[[]byte](t)(MarshalEngineEvent(v))}}, p.Records...)
			for range 2 {
				ledgerOK[string](t)(l.consumeEnginePage(w, p, SessionSnapshot{}))
			}
			var n int
			if err := l.db.QueryRow("SELECT count(*) FROM task_outbox WHERE event_kind='attempt_attention' AND status='pending'").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			checkFailureWake(t, l, w, "", "")
		})
	}
}
func TestReplayMergeBarriers(t *testing.T) {
	d := NewAgyAcpDriver("")
	d.turn = &engineTurn{id: "turn", cancel: func() {}}
	m := EngineManager{}
	h := &EngineHandle{ring: make([]EngineRecord, 512)}
	for _, status := range []string{"failed", "completed"} {
		m.publish(h, Delta{d.header("turn"), "id", "x"})
		d.sessionUpdate(json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"id","status":"` + status + `"}`))
		if len(d.events) == 0 {
			t.Fatal("missing tool")
		}
		e := <-d.events
		if e.(ToolActivity).Phase != status {
			t.Fatal(e)
		}
		m.publish(h, e)
	}
	m.publish(h, Delta{d.header("turn"), "id", "x"})
	m.publish(h, InputRequest{d.header("turn"), InputDetails{json.RawMessage("1"), "confirm", json.RawMessage("{}")}, "requested"})
	m.publish(h, Delta{d.header("turn"), "id", "x"})
	if h.latest != 7 {
		t.Fatal(h.latest)
	}
	for range 9 {
		m.publish(h, Delta{d.header("turn"), "id", strings.Repeat("x", 1<<20)})
	}
	if h.bytes > ringBytes || !h.After(0, 0).Truncated {
		t.Fatal(h.bytes)
	}
}
