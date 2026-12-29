package collie

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestStartupQuotaClassification(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{"API Error: 429 You've hit your usage limit · resets 14:00 UTC", "insufficient_quota", "credit balance is too low", "RESOURCE_EXHAUSTED: daily limit exceeded", "配额已耗尽", "5-hour limit: 0% remaining"} {
		if !startupQuotaExhausted(msg) || classifyWorkerAPIError(msg).Retryable || classifyEngineFailure("open_rejected", msg) != FailureQuotaExceeded {
			t.Error(msg)
		}
	}
	for _, msg := range []string{"HTTP 429", "rate limit exceeded", "quota exceeded for requests per minute", "API error: 429 Too Many Requests"} {
		if startupQuotaExhausted(msg) || !classifyWorkerAPIError(msg).Retryable || classifyEngineFailure("open_rejected", msg) != FailureRateLimited {
			t.Error(msg)
		}
	}
	for _, msg := range []string{"RESOURCE_EXHAUSTED", "weekly limit: 5% left", "quota not exceeded", "HTTP 503", "exceeded retry limit"} {
		if startupQuotaExhausted(msg) || classifyEngineFailure("open_rejected", msg) == FailureQuotaExceeded {
			t.Error(msg)
		}
	}
}

func TestStartupQuotaOpenFailureLedger(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status            int
		message, category string
	}{
		{503, "insufficient_quota", FailureQuotaExceeded},
		{429, "too many requests per minute", FailureRateLimited},
	} {
		t.Run(tc.category, func(t *testing.T) {
			f := engineFixture(t, 32)
			original := f.tunnel.handler
			f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				if r.URL.Path == enginePath+"open" {
					writeJSON(out, tc.status, map[string]string{"error": tc.message})
					return
				}
				original.ServeHTTP(out, r)
			})
			f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, 502)
			w := waitEngine(t, f, "runner", func(w Worker) bool { return w.Ended })
			var category string
			if err := f.sp.readDB().QueryRow("SELECT json_extract(payload_json,'$.category') FROM task_events WHERE scope_key=?", engineTerminalKey(w.AttemptID)).Scan(&category); err != nil || category != tc.category || w.LaunchPending {
				t.Fatalf("category %q, error %v, pending %v", category, err, w.LaunchPending)
			}
			checkFailureWake(t, f.sp.ledger, w, "failed", "pending")
		})
	}
}

func TestNativeProgressProtectsLongTurn(t *testing.T) {
	t.Parallel()
	sp, w, s := watchFixture(t)
	h := emptyEvent(w, 1).EventHeader
	s.ActiveTurn = &h.TurnRef
	now := time.Now()
	checkWatch(t, sp, w, &s, now.Add(-50*time.Minute))
	d := NewCodexAppServerDriver("")
	d.session = w.engineRef()
	d.turn = &engineTurn{id: h.TurnID}
	d.seq = 1
	frame := func(turn string) {
		params, _ := json.Marshal(map[string]string{"threadId": d.session.ThreadID, "turnId": turn, "delta": "output"})
		if err := d.onFrame(rpcFrame{Method: "item/commandExecution/outputDelta", Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	frame("old")
	if !d.turn.lastProgress.IsZero() {
		t.Fatal("foreign turn")
	}
	frame(h.TurnID)
	snap, err := d.Snapshot(t.Context())
	if err != nil || !snap.RecentProgress || snap.Sequence != 1 {
		t.Fatal("progress without event", snap, err)
	}
	if a, err := sp.watchEngineDB(*w, &snap, now); err != nil || a != nil {
		t.Fatal("active progress", a, err)
	}
	d.turn.lastProgress = now.Add(-16 * time.Minute)
	snap, _ = d.Snapshot(t.Context())
	if a, err := sp.watchEngineDB(*w, &snap, now); err != nil || a == nil || !a.abort {
		t.Fatal("stalled turn", a, err)
	}
	agy := NewAgyAcpDriver("")
	agy.session = w.engineRef()
	agy.turn = &engineTurn{id: h.TurnID}
	agy.sessionUpdate([]byte(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"progress"}}`))
	if snap, _ := agy.Snapshot(t.Context()); !snap.RecentProgress || snap.Sequence != 0 {
		t.Fatal(snap)
	}
}

func TestNativeProgressParallelTools(t *testing.T) {
	t.Parallel()
	sp, w, s := watchFixture(t)
	d := NewAgyAcpDriver("")
	d.session = w.engineRef()
	d.turn = &engineTurn{id: "turn"}
	for _, update := range []string{
		`{"sessionUpdate":"tool_call","toolCallId":"long","status":"pending"}`,
		`{"sessionUpdate":"tool_call","toolCallId":"short","status":"pending"}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"short","status":"completed"}`,
	} {
		d.sessionUpdate([]byte(update))
	}
	s, err := d.Snapshot(t.Context())
	if err != nil || s.ActiveTools != 1 {
		t.Fatal(s, err)
	}
	now := time.Now()
	checkWatch(t, sp, w, &s, now.Add(-16*time.Minute))
	if a, err := sp.watchEngineDB(*w, &s, now); err != nil || a == nil || a.abort {
		t.Fatal(a, err)
	}
}
