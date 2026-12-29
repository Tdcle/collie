package collie

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func finishMockTurn1(t *testing.T, f *runtimeFixture, name string) Worker {
	t.Helper()
	w := waitEngine(t, f, name, func(w Worker) bool { return w.Status == "blocked" })
	cards, err := engineCards(f.sp.db, w)
	if err != nil || len(cards) != 2 {
		t.Fatalf("expected 2 cards for %s, got %d (%v)", name, len(cards), err)
	}
	for _, c := range cards {
		choice := "accept"
		if string(c.Input.NativeID) == `"0"` {
			choice = "blue"
		}
		f.post(t, "answer", workerAnswer{Worker: name, Choice: choice, RequestID: c.ID, Version: 1}, 200)
	}
	return waitEngine(t, f, name, func(w Worker) bool { return w.Status == "idle" })
}

func waitEngineTurns(t *testing.T, f *runtimeFixture, name string, wantTurns int) Worker {
	t.Helper()
	return waitEngine(t, f, name, func(w Worker) bool {
		if w.Status != "idle" {
			return false
		}
		var n int
		_ = f.sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE handle_id=? AND json_extract(event,'$.kind')='turnCompleted'", w.HandleID).Scan(&n)
		return n >= wantTurns
	})
}

func TestWorkerQueueBatchDequeueAndOrder(t *testing.T) {
	f := engineFixture(t, 128)
	roleTestCLI(t, f)
	res := f.post(t, "spawn", map[string]string{
		"resume": "cx-" + fixtureNativeThread + "@win",
		"task":   "initial turn",
		"name":   "batcher",
		"model":  "mock-model",
		"effort": "high",
	}, 202)
	attempt1 := res["attempt_id"].(string)

	// Wait until worker is busy/blocked in turn-1 before queueing follow-ups.
	w := waitEngine(t, f, "batcher", func(w Worker) bool { return w.Status == "blocked" })

	// Enqueue 4 follow-ups while worker is busy; cancel #2 before dequeue.
	rids := []string{uuid4(), uuid4(), uuid4(), uuid4()}
	texts := []string{"first follow-up alpha", "second cancelled beta", "third follow-up gamma", "fourth follow-up delta"}
	triggerIDs := make([]string, len(texts))
	for i, text := range texts {
		mode := "queue"
		if i == 0 {
			mode = "warn"
		}
		if err := cliSend([]string{"--id", rids[i], "--if-busy", mode, "batcher", text}); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		var v sendReceipt
		b, err := cliCall("GET", "/api/super/sends/"+rids[i], nil)
		if err != nil || json.Unmarshal(b, &v) != nil || v.Status != "queued" || v.Detail == "" {
			t.Fatalf("receipt %d: %s (%v)", i, string(b), err)
		}
		triggerIDs[i] = v.Detail
	}

	// Verify queue list sees all 4 queued triggers while busy.
	body := getTriggerFeed(t, f.hub, "?queued=1&target=batcher", 200)
	var page queuePage
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Triggers) != 4 {
		t.Fatalf("expected 4 queued triggers, got %s (%v)", body, err)
	}

	// Cancel #2 before dequeue.
	if err := cliQueue([]string{"cancel", triggerIDs[1]}); err != nil {
		t.Fatalf("cancel #2: %v", err)
	}

	// Simulate minor wall-clock skew: give #3 an earlier timestamp than #1.
	// Dequeue order must still follow ascending trigger ID order: #1, #3, #4.
	f.sp.mu.Lock()
	f.sp.st.trigger(triggerIDs[2]).At = f.sp.st.trigger(triggerIDs[0]).At.Add(-5 * time.Second)
	f.sp.mu.Unlock()

	// Unblock turn-1; worker becomes idle and should batch [#1, #3, #4] into turn-2.
	cards, err := engineCards(f.sp.db, w)
	if err != nil || len(cards) != 2 {
		t.Fatalf("cards: %v %v", cards, err)
	}
	for _, c := range cards {
		choice := "accept"
		if string(c.Input.NativeID) == `"0"` {
			choice = "blue"
		}
		f.post(t, "answer", workerAnswer{Worker: "batcher", Choice: choice, RequestID: c.ID, Version: 1}, 200)
	}

	w2 := waitEngineTurns(t, f, "batcher", 2)
	if w2.AttemptID == attempt1 {
		t.Fatalf("expected new ledger attempt for batched follow-up, still %s", attempt1)
	}
	wantTaskID := "t-" + hashToken("followup/"+triggerIDs[0])
	wantAttemptID := "a-" + hashToken("followup/"+triggerIDs[0])
	if w2.TaskID != wantTaskID || w2.AttemptID != wantAttemptID {
		t.Fatalf("unexpected ledger binding: task=%s attempt=%s (want %s / %s)", w2.TaskID, w2.AttemptID, wantTaskID, wantAttemptID)
	}

	// Verify merged prompt content and ordering.
	var prompt string
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=? AND turn_id='turn-2'", w2.HandleID).Scan(&prompt); err != nil {
		t.Fatalf("read turn-2 prompt: %v", err)
	}
	if !strings.Contains(prompt, "[Collie 合并跟进 · 共 3 条") {
		t.Fatalf("missing batch header in prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, texts[1]) {
		t.Fatalf("cancelled trigger leaked into batch prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "#"+triggerIDs[0]) {
		t.Fatalf("internal trigger ID leaked into worker prompt:\n%s", prompt)
	}
	i0 := strings.Index(prompt, texts[0])
	i2 := strings.Index(prompt, texts[2])
	i3 := strings.Index(prompt, texts[3])
	if i0 < 0 || i2 < 0 || i3 < 0 || !(i0 < i2 && i2 < i3) {
		t.Fatalf("expected strict ascending ID order (alpha < gamma < delta), got:\n%s", prompt)
	}

	// Verify trigger states, queue visibility, cancel refusal, receipts, and delivery_triggers table.
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	body = getTriggerFeed(t, f.hub, "?queued=1&target=batcher", 200)
	page = queuePage{}
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Triggers) != 0 {
		t.Fatalf("expected empty queue after batch delivery, got %s (%v)", body, err)
	}
	for i, tid := range triggerIDs {
		wantStatus := "delivered"
		if i == 1 {
			wantStatus = "ignored"
		}
		var dbStatus string
		if err := f.sp.readDB().QueryRow("SELECT status FROM triggers WHERE id=?", tid).Scan(&dbStatus); err != nil || dbStatus != wantStatus {
			t.Fatalf("trigger %s status=%q want %q (%v)", tid, dbStatus, wantStatus, err)
		}
		if err := cliQueue([]string{"cancel", tid}); err == nil {
			t.Fatalf("expected cancel to fail for %s (%s)", tid, wantStatus)
		}
		var v sendReceipt
		b, err := cliCall("GET", "/api/super/sends/"+rids[i], nil)
		if err != nil || json.Unmarshal(b, &v) != nil || v.Status != "queued" || v.Detail != tid {
			t.Fatalf("receipt %d changed unexpectedly: %s (%v)", i, string(b), err)
		}
	}

	// Verify engine_delivery_triggers recorded all 3 merged triggers in order.
	opID, attID, recorded, err := lookupEngineDeliveryBatch(f.sp.readDB(), triggerIDs[2])
	if err != nil || opID == "" || attID != wantAttemptID {
		t.Fatalf("lookupEngineDeliveryBatch: op=%q att=%q err=%v", opID, attID, err)
	}
	wantRecorded := []string{triggerIDs[0], triggerIDs[2], triggerIDs[3]}
	if !slices.Equal(recorded, wantRecorded) {
		t.Fatalf("recorded batch triggers = %v, want %v", recorded, wantRecorded)
	}
}

func TestWorkerQueueBatchCaps(t *testing.T) {
	t.Parallel()
	// 1. Count cap: 13 queued follow-ups split into 10 + 3.
	f := engineFixture(t, 128)
	f.post(t, "spawn", map[string]string{
		"resume": "cx-" + fixtureNativeThread + "@win",
		"task":   "initial",
		"name":   "capped",
		"model":  "mock-model",
		"effort": "high",
	}, 202)
	w := waitEngine(t, f, "capped", func(w Worker) bool { return w.Status == "blocked" })
	for i := 1; i <= maxWorkerBatchCount+3; i++ {
		if _, err := f.sp.queueWorker("capped", fmt.Sprintf("msg-%02d", i), mainThread); err != nil {
			t.Fatalf("queue %d: %v", i, err)
		}
	}
	cards, err := engineCards(f.sp.db, w)
	if err != nil || len(cards) != 2 {
		t.Fatal(cards, err)
	}
	for _, c := range cards {
		choice := "accept"
		if string(c.Input.NativeID) == `"0"` {
			choice = "blue"
		}
		f.post(t, "answer", workerAnswer{Worker: "capped", Choice: choice, RequestID: c.ID, Version: 1}, 200)
	}

	// Turn-2 takes first 10, turn-3 takes remaining 3.
	w3 := waitEngineTurns(t, f, "capped", 3)
	var p2, p3 string
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=? AND turn_id='turn-2'", w3.HandleID).Scan(&p2); err != nil {
		t.Fatal(err)
	}
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=? AND turn_id='turn-3'", w3.HandleID).Scan(&p3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p2, fmt.Sprintf("共 %d 条", maxWorkerBatchCount)) || !strings.Contains(p2, "msg-01") || !strings.Contains(p2, "msg-10") || strings.Contains(p2, "msg-11") {
		t.Fatalf("unexpected turn-2 batch:\n%s", p2)
	}
	if !strings.Contains(p3, "共 3 条") || !strings.Contains(p3, "msg-11") || !strings.Contains(p3, "msg-13") {
		t.Fatalf("unexpected turn-3 batch:\n%s", p3)
	}

	// 2. Rune size cap and single oversized message admission (unit check on selector).
	now := time.Now()
	sp := &Super{st: &State{Triggers: []*Trigger{
		{ID: "t1", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: strings.Repeat("a", 15000)},
		{ID: "t2", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: strings.Repeat("b", 15000)},
		{ID: "t3", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: strings.Repeat("c", 15000)},
	}}}
	wk := &Worker{Name: "w", Driver: appDriver}
	got := sp.selectWorkerBatchLocked(wk, "w")
	if len(got) != 2 || got[0].ID != "t1" || got[1].ID != "t2" {
		t.Fatalf("rune cap expected [t1, t2], got %d triggers", len(got))
	}

	// Single oversized message (> maxWorkerBatchRunes) must still be admitted alone.
	sp.st.Triggers = []*Trigger{
		{ID: "t4", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: strings.Repeat("x", maxWorkerBatchRunes+5000)},
		{ID: "t5", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: "small"},
	}
	got = sp.selectWorkerBatchLocked(wk, "w")
	if len(got) != 1 || got[0].ID != "t4" {
		t.Fatalf("oversized head must be admitted alone, got %d triggers", len(got))
	}
}

func TestWorkerQueueBatchSpecialTriggerIsolation(t *testing.T) {
	t.Parallel()
	now := time.Now()
	mkFollowup := func(id, text string) *Trigger {
		return &Trigger{ID: id, Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: text}
	}
	specials := []struct {
		name string
		tr   *Trigger
	}{
		{"rework", &Trigger{ID: "t3", Source: "router", From: routerName, Key: "rework/r1", OutboxID: "rework/r1", AttemptID: "a1", Targets: []string{"w"}, Ref: "w", Status: "queued", At: now, Text: "rework"}},
		{"approval-reason", &Trigger{ID: "t3", Source: "router", From: routerName, Key: "approval-reason/q1", Targets: []string{"w"}, Ref: "w", Status: "queued", At: now, Text: "declined"}},
		{"request-resolved", &Trigger{ID: "t3", Source: "router", From: "you", OutboxID: "ob-1", AttemptID: "a1", Targets: []string{"w"}, Ref: "w", Status: "queued", At: now, Text: "resolved"}},
		{"timer", &Trigger{ID: "t3", Source: "timer", From: "tm1", Ref: "tm1", Targets: []string{"w"}, Status: "queued", At: now, Text: "tick"}},
		{"multi-target", &Trigger{ID: "t3", Source: "router", From: routerName, Targets: []string{"w", "w2"}, Status: "queued", At: now, Text: "broadcast"}},
	}

	for _, tc := range specials {
		t.Run(tc.name, func(t *testing.T) {
			wk := &Worker{Name: "w", Driver: appDriver, AttemptID: "a1"}
			sp := &Super{st: &State{Triggers: []*Trigger{
				mkFollowup("t5", "f4"),
				mkFollowup("t2", "f2"),
				tc.tr,
				mkFollowup("t1", "f1"),
				mkFollowup("t4", "f3"),
			}}}

			// Batch 1: [t1, t2] — stops before special t3.
			b1 := sp.selectWorkerBatchLocked(wk, "w")
			if len(b1) != 2 || b1[0].ID != "t1" || b1[1].ID != "t2" {
				t.Fatalf("batch 1 = %v, want [t1, t2]", triggerIDList(b1))
			}
			for _, tr := range b1 {
				tr.Status = "delivered"
			}

			// Batch 2: [t3] — isolated standalone.
			b2 := sp.selectWorkerBatchLocked(wk, "w")
			if len(b2) != 1 || b2[0].ID != "t3" {
				t.Fatalf("batch 2 = %v, want [t3]", triggerIDList(b2))
			}
			if got := formatWorkerTriggerBatch(b2); strings.Contains(got, "合并跟进") {
				t.Fatalf("standalone trigger should not get batch wrapper: %q", got)
			}
			b2[0].Status = "delivered"

			// Batch 3: [t4, t5].
			b3 := sp.selectWorkerBatchLocked(wk, "w")
			if len(b3) != 2 || b3[0].ID != "t4" || b3[1].ID != "t5" {
				t.Fatalf("batch 3 = %v, want [t4, t5]", triggerIDList(b3))
			}
		})
	}

	// FirstTurn == "queued": brief must go alone even when follow-ups are already queued.
	wk := &Worker{Name: "w", Driver: appDriver, AttemptID: "a1", FirstTurn: "queued"}
	sp := &Super{st: &State{Triggers: []*Trigger{
		mkFollowup("t1", "early followup"),
		{ID: "t2", Source: "system", From: routerName, Key: "brief/a1", Targets: []string{"w"}, Ref: "w", Status: "queued", At: now, Text: "initial brief"},
		mkFollowup("t3", "another followup"),
	}}}
	b := sp.selectWorkerBatchLocked(wk, "w")
	if len(b) != 1 || b[0].ID != "t2" {
		t.Fatalf("first turn must select only brief t2, got %v", triggerIDList(b))
	}
}

func TestWorkerQueueBatchCrashRecoveryAndLostACK(t *testing.T) {
	f := engineFixture(t, 128)
	roleTestCLI(t, f)
	f.post(t, "spawn", map[string]string{
		"resume": "cx-" + fixtureNativeThread + "@win",
		"task":   "initial",
		"name":   "recover",
		"model":  "mock-model",
		"effort": "high",
	}, 202)
	w1 := finishMockTurn1(t, f, "recover")

	// Queue t1 and t2, then simulate Hub crash after binding + claiming [t1, t2] in SQLite
	// but before marking t1 and t2 as delivered, with a brand new t3 arriving post-crash.
	t1, err := f.sp.queueWorkerTarget("recover", "recovered-1", mainThread, "", &followupPolicy{mode: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := f.sp.queueWorkerTarget("recover", "recovered-2", mainThread, "", &followupPolicy{mode: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := f.sp.queueWorkerTarget("recover", "post-crash-3", mainThread, "", &followupPolicy{mode: "queue"})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate pre-crash bind for followup/t1 and durable engine_deliveries claim for [t1, t2].
	bound, err := f.sp.prepareExistingSessionBind(w1, "recovered-1\nrecovered-2", "followup/"+t1)
	if err != nil {
		t.Fatal(err)
	}
	f.sp.mu.Lock()
	f.sp.applyExistingSessionBindLocked(f.sp.st.Workers["recover"], bound)
	f.sp.mu.Unlock()
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}

	claimedOpID := "worker/" + bound.AttemptID + "/" + t1 + "," + t2
	inserted, err := f.sp.claimEngineDelivery(bound, claimedOpID, []string{t1, t2})
	if err != nil || !inserted {
		t.Fatalf("claimEngineDelivery: inserted=%v err=%v", inserted, err)
	}

	// Even if an old queued snapshot still has t2.Revocable == true, cancel must be refused!
	if err := cliQueue([]string{"cancel", t2}); err == nil {
		t.Fatal("expected cancel to be refused for trigger already claimed in engine_delivery_triggers")
	}

	// Poll: recovery must pin the replay batch to [t1, t2] (NOT pull t3 into the claimed batch!).
	// Turn-2 executes [t1, t2]; turn-3 executes [t3].
	w3 := waitEngineTurns(t, f, "recover", 3)
	var p2, p3 string
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=? AND turn_id='turn-2'", w3.HandleID).Scan(&p2); err != nil {
		t.Fatal(err)
	}
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=? AND turn_id='turn-3'", w3.HandleID).Scan(&p3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p2, "recovered-1") || !strings.Contains(p2, "recovered-2") || strings.Contains(p2, "post-crash-3") {
		t.Fatalf("claimed batch was mutated on replay:\n%s", p2)
	}
	if p3 != "post-crash-3" {
		t.Fatalf("post-crash trigger should run cleanly in turn-3, got %q", p3)
	}
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []string{t1, t2, t3} {
		var status string
		if err := f.sp.readDB().QueryRow("SELECT status FROM triggers WHERE id=?", tid).Scan(&status); err != nil || status != "delivered" {
			t.Fatalf("recovered trigger %s status=%q want delivered (%v)", tid, status, err)
		}
	}

	// Also verify recoverySeq prevents post-restart triggers from mixing with pre-restart triggers.
	now := time.Now()
	sp := &Super{
		recoverySeq: 12,
		st: &State{Triggers: []*Trigger{
			{ID: "t11", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: "old1"},
			{ID: "t12", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: "old2"},
			{ID: "t13", Source: "router", From: routerName, Targets: []string{"w"}, Status: "queued", At: now, Text: "new1"},
		}},
	}
	wk := &Worker{Name: "w", Driver: appDriver}
	got := sp.selectWorkerBatchLocked(wk, "w")
	if !slices.Equal(triggerIDList(got), []string{"t11", "t12"}) {
		t.Fatalf("recoverySeq batch = %v, want [t11, t12]", triggerIDList(got))
	}
}

func TestWorkerQueueBatchConcurrentRace(t *testing.T) {
	t.Parallel()
	f := engineFixture(t, 128)
	f.post(t, "spawn", map[string]string{
		"resume": "cx-" + fixtureNativeThread + "@win",
		"task":   "initial",
		"name":   "racer",
		"model":  "mock-model",
		"effort": "high",
	}, 202)
	_ = finishMockTurn1(t, f, "racer")

	const totalMsgs = 16
	var (
		mu       sync.Mutex
		enqueued []string
		wg       sync.WaitGroup
	)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Concurrent producers.
	for i := 0; i < totalMsgs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := f.sp.queueWorkerTarget("racer", fmt.Sprintf("race-msg-%02d", i), mainThread, "", &followupPolicy{mode: "queue"})
			if err != nil || id == "" {
				t.Errorf("queueWorkerTarget %d: id=%q err=%v", i, id, err)
				return
			}
			mu.Lock()
			enqueued = append(enqueued, id)
			mu.Unlock()
		}(i)
	}

	// Concurrent queue lister + canceller.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			_ = getTriggerFeed(t, f.hub, "?queued=1&target=racer", 200)
			mu.Lock()
			var cand string
			if len(enqueued) > 2 {
				cand = enqueued[len(enqueued)-1]
			}
			mu.Unlock()
			if cand != "" {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/super/queue/cancel/"+cand, nil)
				req.SetPathValue("id", cand)
				f.hub.cancelFollowup(w, req)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	// Concurrent poller draining the worker while producers and canceller run.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20 && ctx.Err() == nil; i++ {
			f.sp.mu.Lock()
			w := *f.sp.st.Workers["racer"]
			f.sp.mu.Unlock()
			_ = f.sp.pollEngine(ctx, w)
			time.Sleep(5 * time.Millisecond)
		}
	}()

	wg.Wait()

	// Drain any remaining queued triggers until idle and empty.
	waitEngine(t, f, "racer", func(w Worker) bool {
		if w.Status != "idle" {
			return false
		}
		f.sp.mu.Lock()
		defer f.sp.mu.Unlock()
		for _, tr := range f.sp.st.Triggers {
			if tr.Status == "queued" && contains(tr.Targets, "racer") {
				return false
			}
		}
		return true
	})

	// Verify every enqueued trigger ended cleanly in either delivered or ignored,
	// and every delivered trigger was claimed in engine_delivery_triggers exactly once.
	delivered := 0
	for _, tid := range enqueued {
		f.sp.mu.Lock()
		tr := f.sp.st.trigger(tid)
		status := ""
		if tr != nil {
			status = tr.Status
		}
		f.sp.mu.Unlock()
		if status != "delivered" && status != "ignored" {
			t.Fatalf("trigger %s ended in unexpected status %q", tid, status)
		}
		var claimCount int
		if err := f.sp.readDB().QueryRow("SELECT count(*) FROM engine_delivery_triggers WHERE trigger_id=?", tid).Scan(&claimCount); err != nil {
			t.Fatal(err)
		}
		if status == "delivered" {
			delivered++
			if claimCount != 1 {
				t.Fatalf("delivered trigger %s has %d claims, want 1", tid, claimCount)
			}
		} else if claimCount != 0 {
			t.Fatalf("cancelled trigger %s has %d claims, want 0", tid, claimCount)
		}
	}
	if delivered == 0 {
		t.Fatal("expected at least one delivered trigger")
	}
}

func triggerIDList(list []*Trigger) []string {
	out := make([]string, 0, len(list))
	for _, t := range list {
		out = append(out, t.ID)
	}
	return out
}
