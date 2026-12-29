package collie

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNativeQueuePolicyAndCancel(t *testing.T) {
	f := newRuntimeFixture(t)
	roleTestCLI(t, f)
	f.spawn(t, "active", "req")
	sp := f.sp
	if err := cliSend([]string{"--if-busy", "fail", "active", "do not send"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatal(err)
	}
	if err := cliSend([]string{"--if-busy", "interrupt", "active", "do not send"}); err == nil {
		t.Fatal("invalid policy")
	}
	for _, mode := range []string{"warn", "queue"} {
		rid := uuid4()
		args := []string{"--id", rid, "--if-busy", mode, "active", "more"}
		for range 2 {
			if err := cliSend(args); err != nil {
				t.Fatal(err)
			}
		}
		var v sendReceipt
		b, err := cliCall("GET", "/api/super/sends/"+rid, nil)
		if err != nil || json.Unmarshal(b, &v) != nil || v.Status != "queued" {
			t.Fatal(string(b), err)
		}
		sp.mu.Lock()
		tr := sp.st.trigger(v.Detail)
		if tr == nil || !tr.Revocable {
			sp.mu.Unlock()
			t.Fatal(tr)
		}
		tr.At = time.Now().Add(-time.Minute)
		trID := tr.ID
		sp.mu.Unlock()
		b, err = cliCall("GET", "/api/super/triggers?queued=1&target=active", nil)
		if err != nil || !strings.Contains(string(b), `"overdue":true`) || strings.Contains(string(b), "more") {
			t.Fatal(string(b), err)
		}
		if err := cliQueue([]string{"cancel", trID}); err != nil {
			t.Fatal(err)
		}
		if err := cliQueue([]string{"cancel", trID}); err == nil {
			t.Fatal("double cancellation")
		}
		var status string
		if err := sp.readDB().QueryRow("SELECT status FROM triggers WHERE id=?", trID).Scan(&status); err != nil || status != "ignored" {
			t.Fatal(status, err)
		}
	}
	sp.mu.Lock()
	var queuedIDs []string
	for _, tr := range sp.st.Triggers {
		if tr.Text == "do not send" || tr.Text == "more" && tr.Status != "ignored" {
			sp.mu.Unlock()
			t.Fatal("duplicate or rejected send queued")
		}
		if tr.Status == "queued" {
			queuedIDs = append(queuedIDs, tr.ID)
		}
	}
	sp.mu.Unlock()
	for _, qid := range queuedIDs {
		if cliQueue([]string{"cancel", qid}) == nil {
			t.Fatal("cancelled worker brief")
		}
	}
	plain, err := sp.queueWorker("active", "unmarked", mainThread)
	if err != nil || cliQueue([]string{"cancel", plain}) == nil {
		t.Fatal("unmarked send", err)
	}
	result := f.post(t, "spawn", map[string]any{"or_send": true, "resume": "active", "task": "later"}, 202)
	id := result["trigger"].(string)
	if result["warning"] == nil {
		t.Fatal(result)
	}
	sp.mu.Lock()
	tr := sp.st.trigger(id)
	tr.Revocable = false // selection has won, but no DB claim exists yet
	sp.mu.Unlock()
	if cliQueue([]string{"cancel", id}) == nil {
		t.Fatal("cancelled in-flight follow-up")
	}
	sp.mu.Lock()
	tr.Revocable = true // model a restart with an old queued snapshot
	sp.mu.Unlock()
	if _, err := sp.db.Exec("INSERT INTO engine_deliveries VALUES(?,?,?,0,0)", "lost-ack", "old", id); err != nil {
		t.Fatal(err)
	}
	if cliQueue([]string{"cancel", id}) == nil {
		t.Fatal("cancelled after durable send claim")
	}
	human := f.post(t, "say", map[string]string{"text": "human"}, 200)
	if cliQueue([]string{"cancel", human["trigger"].(string)}) == nil {
		t.Fatal("cancelled chat")
	}
}

func TestQueueRouterScopeAndIdle(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	sp := f.sp
	f.hub.token = "fixture"
	sp.routerActiveMachine = "win"
	d := &Device{ID: "win", Kind: "machine"}
	r := httptest.NewRequest(http.MethodGet, "/api/super/triggers", nil)
	r.Pattern = "GET /api/super/triggers"
	r.Header.Set("X-Collie-Router-CLI", f.hub.machineGrant("router/cli/", "win"))
	if f.hub.machineAllowed(r, d) {
		t.Fatal("machine got unfiltered inbox")
	}
	r.URL.RawQuery = "queued=1"
	if !f.hub.machineAllowed(r, d) {
		t.Fatal("missing queue grant")
	}
	r.Pattern = "POST /api/super/queue/cancel/{id}"
	if !f.hub.machineAllowed(r, d) {
		t.Fatal("missing cancel grant")
	}
	sp.routerActiveMachine = "other"
	if f.hub.machineAllowed(r, d) {
		t.Fatal("stale grant")
	}
	sp.st.Workers["idle"] = &Worker{Name: "idle", Driver: appDriver, Status: "idle", Thread: mainThread}
	p := &followupPolicy{mode: "fail"}
	id, err := sp.queueWorkerTarget("idle", "first", "", "", p)
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	if _, err = sp.queueWorkerTarget("idle", "second", "", "", p); err == nil {
		t.Fatal("queued follow-up not detected")
	}
}
