package collie

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPlanUpdateProtocolAndNormalize(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"completed":   "completed",
		"done":        "completed",
		"finished":    "completed",
		"in_progress": "in_progress",
		"in-progress": "in_progress",
		"running":     "in_progress",
		"active":      "in_progress",
		"failed":      "failed",
		"error":       "failed",
		"cancelled":   "failed",
		"skipped":     "skipped",
		"pending":     "pending",
		"todo":        "pending",
		"":            "pending",
	}
	for in, want := range cases {
		if got := NormalizePlanStatus(in); got != want {
			t.Fatalf("NormalizePlanStatus(%q) = %q, want %q", in, got, want)
		}
	}

	ev := PlanUpdate{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: SessionRef{WorkerID: "w1", HandleID: "h1", Epoch: 2, ThreadID: "th1"}, TurnID: "t1"},
			Sequence: 7,
		},
		Steps: []PlanStep{
			{Title: "Read files", Status: "completed"},
			{Title: "Edit code", Status: "in_progress"},
		},
		Summary: "Working through implementation",
	}
	raw, err := MarshalEngineEvent(ev)
	if err != nil {
		t.Fatalf("MarshalEngineEvent: %v", err)
	}
	gotEv, err := UnmarshalEngineEvent(raw)
	if err != nil {
		t.Fatalf("UnmarshalEngineEvent: %v", err)
	}
	got, ok := gotEv.(*PlanUpdate)
	if !ok {
		t.Fatalf("decoded type = %T, want *PlanUpdate", gotEv)
	}
	if got.TurnID != "t1" || got.Sequence != 7 || got.Summary != "Working through implementation" {
		t.Fatalf("unexpected decoded header/summary: %+v", got)
	}
	if len(got.Steps) != 2 || got.Steps[0].Title != "Read files" || got.Steps[1].Status != "in_progress" {
		t.Fatalf("unexpected decoded steps: %+v", got.Steps)
	}
}

func TestAgyPlanUpdatesACPAndToolCall(t *testing.T) {
	t.Parallel()
	d := NewAgyAcpDriver("agy")
	d.session = SessionRef{WorkerID: "w-agy", HandleID: "h-agy", Epoch: 1, ThreadID: "sess-1"}
	d.turn = &engineTurn{id: "turn-1"}

	// 1) Native ACP v1 sessionUpdate == "plan"
	d.sessionUpdate(json.RawMessage(`{
		"sessionUpdate": "plan",
		"summary": "Implementing feature",
		"entries": [
			{"content": "Inspect codebase", "status": "completed"},
			{"title": "Wire backend", "status": "in-progress"},
			{"content": "Run tests", "status": "pending"}
		]
	}`))

	ev1 := <-d.Events()
	p1, ok := ev1.(PlanUpdate)
	if !ok {
		t.Fatalf("expected PlanUpdate from ACP plan, got %T", ev1)
	}
	if p1.Summary != "Implementing feature" || len(p1.Steps) != 3 {
		t.Fatalf("unexpected ACP plan update: %+v", p1)
	}
	if p1.Steps[0].Status != "completed" || p1.Steps[1].Title != "Wire backend" || p1.Steps[1].Status != "in_progress" || p1.Steps[2].Status != "pending" {
		t.Fatalf("unexpected ACP plan steps: %+v", p1.Steps)
	}

	// 2) tool_call update_steps with rawInput.steps (must emit ToolActivity AND PlanUpdate)
	d.sessionUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-1",
		"kind": "tool",
		"title": "update_steps",
		"status": "completed",
		"rawInput": {
			"steps": [
				{"title": "Step A", "status": "done"},
				{"title": "Step B", "status": "in_progress"},
				{"title": "Step C", "status": "skipped"}
			]
		}
	}`))

	ev2 := <-d.Events()
	if _, ok := ev2.(ToolActivity); !ok {
		t.Fatalf("expected ToolActivity first, got %T", ev2)
	}
	ev3 := <-d.Events()
	p2, ok := ev3.(PlanUpdate)
	if !ok {
		t.Fatalf("expected PlanUpdate from update_steps tool_call, got %T", ev3)
	}
	if len(p2.Steps) != 3 || p2.Steps[0].Status != "completed" || p2.Steps[1].Status != "in_progress" || p2.Steps[2].Status != "skipped" {
		t.Fatalf("unexpected tool_call plan steps: %+v", p2.Steps)
	}

	// 3) tool_call_update update_plan with args.steps
	d.sessionUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call_update",
		"toolCallId": "tc-2",
		"kind": "tool",
		"name": "update_plan",
		"status": "completed",
		"args": {
			"steps": [
				{"title": "All done", "status": "completed"}
			]
		}
	}`))

	ev4 := <-d.Events()
	if _, ok := ev4.(ToolActivity); !ok {
		t.Fatalf("expected ToolActivity, got %T", ev4)
	}
	ev5 := <-d.Events()
	p3, ok := ev5.(PlanUpdate)
	if !ok {
		t.Fatalf("expected PlanUpdate from update_plan tool_call_update, got %T", ev5)
	}
	if len(p3.Steps) != 1 || p3.Steps[0].Title != "All done" || p3.Steps[0].Status != "completed" {
		t.Fatalf("unexpected tool_call_update plan steps: %+v", p3.Steps)
	}
}

func TestCodexTurnPlanUpdatedAndItemPlan(t *testing.T) {
	t.Parallel()
	d := NewCodexAppServerDriver("codex")
	d.session = SessionRef{WorkerID: "w-cx", HandleID: "h-cx", Epoch: 1, ThreadID: "thr-1"}
	d.turn = &engineTurn{id: "turn-1"}

	// 1) Native turn/plan/updated frame
	if err := d.onFrame(rpcFrame{
		Method: "turn/plan/updated",
		Params: json.RawMessage(`{
			"threadId": "thr-1",
			"turnId": "turn-1",
			"explanation": "Focusing on backend first",
			"plan": [
				{"step": "Add event types", "status": "completed"},
				{"step": "Wire SSE", "status": "in_progress"},
				{"step": "Verify tests", "status": "pending"}
			]
		}`),
	}); err != nil {
		t.Fatalf("onFrame turn/plan/updated: %v", err)
	}

	ev1 := <-d.Events()
	p1, ok := ev1.(PlanUpdate)
	if !ok {
		t.Fatalf("expected PlanUpdate from turn/plan/updated, got %T", ev1)
	}
	if p1.Summary != "Focusing on backend first" || len(p1.Steps) != 3 {
		t.Fatalf("unexpected codex plan update: %+v", p1)
	}
	if p1.Steps[0].Title != "Add event types" || p1.Steps[0].Status != "completed" || p1.Steps[1].Status != "in_progress" {
		t.Fatalf("unexpected codex plan steps: %+v", p1.Steps)
	}

	// 2) item/completed with todo_list / plan payload
	if err := d.onFrame(rpcFrame{
		Method: "item/completed",
		Params: json.RawMessage(`{
			"threadId": "thr-1",
			"turnId": "turn-1",
			"item": {
				"id": "it-plan",
				"type": "todo_list",
				"items": [
					{"text": "Build UI", "status": "completed"},
					{"text": "Run check-web", "status": "failed"}
				]
			}
		}`),
	}); err != nil {
		t.Fatalf("onFrame item/completed todo_list: %v", err)
	}

	ev2 := <-d.Events()
	p2, ok := ev2.(PlanUpdate)
	if !ok {
		t.Fatalf("expected PlanUpdate from todo_list item, got %T", ev2)
	}
	if len(p2.Steps) != 2 || p2.Steps[0].Title != "Build UI" || p2.Steps[1].Status != "failed" {
		t.Fatalf("unexpected todo_list plan steps: %+v", p2.Steps)
	}
}

func TestRouterPlanUpdateAndTurnCompletedClear(t *testing.T) {
	dir := t.TempDir()
	var driversMu sync.Mutex
	var drivers []*stubRouterDriver
	factory := func() EngineDriver {
		driversMu.Lock()
		defer driversMu.Unlock()
		d := newStubRouterDriver("router-plan-sess-1")
		drivers = append(drivers, d)
		return d
	}

	srv, sp := newRouterEngineTestSuper(t, dir, factory)
	ctx := context.Background()

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()

	target := &Machine{ID: "", Name: "hub", Local: true, Online: true}
	if _, err := sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "gpt-6.3-astra", "high"); err != nil {
		t.Fatalf("openRouterEngine: %v", err)
	}
	if err := sp.sendRouterEngine(ctx, "[collie] plan test", nil, false); err != nil {
		t.Fatalf("sendRouterEngine: %v", err)
	}

	driversMu.Lock()
	d1 := drivers[0]
	driversMu.Unlock()

	d1.emit(PlanUpdate{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: d1.ref, TurnID: "turn-1"},
			Sequence: 1,
		},
		Steps: []PlanStep{
			{Title: "Check nodes", Status: "completed"},
			{Title: "Dispatch worker", Status: "in_progress"},
		},
		Summary: "Coordinating tasks",
	})

	deadline := time.Now().Add(2 * time.Second)
	var view superView
	for time.Now().Before(deadline) {
		sp.pollRouterEngine(ctx)
		snap, _ := sp.liveSnapshot(ctx)
		view = srv.superStateWithLive(snap.live)
		if len(view.Router.Plan) == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(view.Router.Plan) != 2 || view.Router.Plan[1].Title != "Dispatch worker" || view.Router.Plan[1].Status != "in_progress" {
		t.Fatalf("expected routerView.Plan to contain 2 steps, got %+v", view.Router.Plan)
	}
	if view.Router.StartedAt <= 0 {
		t.Fatalf("expected routerView.StartedAt > 0, got %d", view.Router.StartedAt)
	}

	// Emit TurnCompleted and verify routerPlan is cleared
	d1.clearActiveTurn()
	d1.emit(TurnCompleted{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: d1.ref, TurnID: "turn-1"},
			Sequence: 2,
		},
		Status: "completed",
	})

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sp.pollRouterEngine(ctx)
		sp.mu.Lock()
		remPlan := len(sp.routerPlan)
		remStarted := sp.routerTurnStartedAt
		sp.mu.Unlock()
		if remPlan == 0 && remStarted == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected routerPlan & routerTurnStartedAt cleared on TurnCompleted")
}

func TestEngineChatSSEPlanAndClearOnTurnCompleted(t *testing.T) {
	srv, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "worker-plan", "h-worker-plan", "t-worker-plan", "a-worker-plan")

	sp.mu.Lock()
	sp.st.Workers[w.Name].Status = "working"
	sp.workerAskedAt[w.Name] = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()

	planRaw, err := MarshalEngineEvent(PlanUpdate{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: w.engineRef(), TurnID: "t-plan-1"},
			Sequence: 1,
		},
		Steps: []PlanStep{
			{Title: "Analyze logs", Status: "completed"},
			{Title: "Patch bug", Status: "in_progress"},
		},
		Summary: "Fixing SSE",
	})
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}
	if _, err := sp.ledger.consumeEnginePage(*w, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 1, Event: planRaw}},
		NextCursor: 1,
	}, SessionSnapshot{SessionRef: w.engineRef(), Sequence: 1}); err != nil {
		t.Fatalf("consumeEnginePage plan: %v", err)
	}

	// Verify engineChat.load populates plan and clears on TurnCompleted
	var c engineChat
	if err := c.load(sp.readDB(), *w); err != nil {
		t.Fatalf("engineChat.load: %v", err)
	}
	if len(c.plan) != 2 || c.plan[1].Title != "Patch bug" || c.startedAt <= 0 {
		t.Fatalf("unexpected engineChat plan/startedAt: plan=%+v startedAt=%d", c.plan, c.startedAt)
	}

	// Stream SSE and verify status event carries plan + started_at
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/external/"+w.engineExternalID()+"/chat", nil).WithContext(ctx)
	rec := newSyncResponseWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.streamEngineChat(rec, req, *w)
	}()

	deadline := time.Now().Add(2 * time.Second)
	var sawLivePlan bool
	for time.Now().Before(deadline) {
		body := rec.String()
		sc := bufio.NewScanner(strings.NewReader(body))
		var curEv string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				curEv = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") && curEv == "status" {
				var payload struct {
					Plan      []PlanStep `json:"plan"`
					StartedAt int64      `json:"started_at"`
				}
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload) == nil && len(payload.Plan) == 2 && payload.StartedAt > 0 {
					sawLivePlan = true
				}
			}
		}
		if sawLivePlan {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done

	if !sawLivePlan {
		t.Fatalf("expected SSE status event to contain plan & started_at, body:\n%s", rec.String())
	}

	// Append TurnCompleted and verify engineChat.load clears plan
	doneRaw, err := MarshalEngineEvent(TurnCompleted{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: w.engineRef(), TurnID: "t-plan-1"},
			Sequence: 2,
		},
		Status: "completed",
	})
	if err != nil {
		t.Fatalf("marshal turnCompleted: %v", err)
	}
	if _, err := sp.ledger.consumeEnginePage(*w, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 2, Event: doneRaw}},
		NextCursor: 2,
	}, SessionSnapshot{SessionRef: w.engineRef(), Sequence: 2}); err != nil {
		t.Fatalf("consumeEnginePage done: %v", err)
	}
	if err := c.load(sp.readDB(), *w); err != nil {
		t.Fatalf("engineChat.load after completion: %v", err)
	}
	if len(c.plan) != 0 || c.startedAt != 0 {
		t.Fatalf("expected plan & startedAt cleared after TurnCompleted, got plan=%+v startedAt=%d", c.plan, c.startedAt)
	}
}

func TestExternalTranscriptPlanExtractionAndClear(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1) Codex JSONL: update_plan + turn/plan/updated + task_complete clear
	cxPath := filepath.Join(dir, "codex.jsonl")
	cxLines := strings.Join([]string{
		`{"timestamp":"2026-12-16T10:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the bug"}]}}`,
		`{"timestamp":"2026-12-16T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"update_plan","call_id":"c1","arguments":"{\"plan\":[{\"step\":\"Reproduce\",\"status\":\"completed\"},{\"step\":\"Fix\",\"status\":\"in_progress\"}]}"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(cxPath, []byte(cxLines), 0644); err != nil {
		t.Fatal(err)
	}
	tr := newTranscript(cxPath, "codex")
	tr.update()
	steps, startedAt := tr.livePlan()
	if len(steps) != 2 || steps[0].Title != "Reproduce" || steps[1].Status != "in_progress" || startedAt <= 0 {
		t.Fatalf("codex update_plan extraction failed: steps=%+v startedAt=%d", steps, startedAt)
	}

	// Append turn/plan/updated
	f, err := os.OpenFile(cxPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"timestamp":"2026-12-16T10:00:05Z","type":"event_msg","payload":{"type":"plan_update","plan":[{"step":"Reproduce","status":"completed"},{"step":"Fix","status":"completed"},{"step":"Test","status":"in_progress"}]}}` + "\n")
	f.Close()
	tr.update()
	steps, _ = tr.livePlan()
	if len(steps) != 3 || steps[2].Title != "Test" || steps[2].Status != "in_progress" {
		t.Fatalf("codex plan_update extraction failed: %+v", steps)
	}

	// Append task_complete -> must clear plan
	f, err = os.OpenFile(cxPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"timestamp":"2026-12-16T10:00:09Z","type":"event_msg","payload":{"type":"task_complete"}}` + "\n")
	f.Close()
	tr.update()
	if steps, _ := tr.livePlan(); len(steps) != 0 {
		t.Fatalf("expected codex plan cleared on task_complete, got %+v", steps)
	}

	// 2) Agy JSONL: update_steps + new USER_INPUT clear
	agyPath := filepath.Join(dir, "transcript.jsonl")
	agyLines := strings.Join([]string{
		`{"timestamp":"2026-12-16T11:00:00Z","type":"USER_INPUT","content":"<USER_REQUEST>Build card</USER_REQUEST>"}`,
		`{"timestamp":"2026-12-16T11:00:03Z","type":"PLANNER_RESPONSE","content":"","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Write CSS","status":"completed"},{"title":"Wire JS","status":"in_progress"}]}}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(agyPath, []byte(agyLines), 0644); err != nil {
		t.Fatal(err)
	}
	agyTr := transcriptAtPath(agyPath, "agy")
	agyTr.update()
	steps, startedAt = agyTr.livePlan()
	if len(steps) != 2 || steps[0].Title != "Write CSS" || steps[1].Status != "in_progress" || startedAt <= 0 {
		t.Fatalf("agy update_steps extraction failed: steps=%+v startedAt=%d", steps, startedAt)
	}

	// New USER_INPUT starts a new turn -> must clear previous turn plan
	f, err = os.OpenFile(agyPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"timestamp":"2026-12-16T11:02:00Z","type":"USER_INPUT","content":"<USER_REQUEST>Next task</USER_REQUEST>"}` + "\n")
	f.Close()
	agyTr.update()
	if steps, _ := agyTr.livePlan(); len(steps) != 0 {
		t.Fatalf("expected agy plan cleared on new USER_INPUT, got %+v", steps)
	}
}
