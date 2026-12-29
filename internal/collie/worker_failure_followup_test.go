package collie

import (
	"net/http"
	"strings"
	"testing"
)

func TestTerminalFailureFollowupNotice(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"open_rejected", "handle_lost", "engine_exited", "send_rejected", "stop"} {
		t.Run(code, func(t *testing.T) {
			_, sp := newTestServerEnv(t)
			w := &Worker{Name: "runner", Thread: mainThread, AttemptID: "a", Driver: appDriver}
			sp.st.Workers[w.Name] = w
			for _, id := range []string{"t1", "t2", "brief", "rework", "cancelled", "timer", "multi", "delivered"} {
				tr := &Trigger{ID: id, Text: "sensitive", Source: "router", From: routerName, Targets: []string{w.Name}, Status: "queued"}
				switch id {
				case "brief":
					tr.Key = "brief/a"
				case "rework":
					tr.OutboxID = "rework"
				case "cancelled":
					tr.Status = "ignored"
				case "timer":
					tr.Source = "timer"
				case "multi":
					tr.Targets = append(tr.Targets, "other")
				case "delivered":
					tr.Status = "delivered"
				}
				sp.st.Triggers = append(sp.st.Triggers, tr)
			}
			if code == "stop" {
				w.Stopped = true
				sp.clearUnreachableWorkerQueueLocked(w.Name)
				if w.UndeliveredFollowups != "" || len(sp.st.Entries) != 0 {
					t.Fatal(w)
				}
				return
			}
			if code == "engine_exited" {
				w.Ended = true
			}
			snap := engineFailureSnap{found: true, code: code, msg: "failure"}
			sp.applyEngineFailureLocked(w, snap)
			sp.applyEngineFailureLocked(w, snap)
			if len(sp.st.Entries) != 1 || len(sp.st.Triggers) != 8 {
				t.Fatal("duplicate wake")
			}
			if code == "send_rejected" {
				if w.UndeliveredFollowups != "" || sp.st.Triggers[0].Status != "queued" {
					t.Fatal("nonterminal failure")
				}
				return
			}
			text := sp.st.Entries[0].Text
			if !strings.Contains(text, "未投递普通追问 2 条（t1, t2）") || strings.Contains(text, "sensitive") || sp.st.Triggers[0].Status != "ignored" {
				t.Fatal(text)
			}
		})
	}
}

func TestStartupFailureSingleRouterWakeWithFollowup(t *testing.T) {
	t.Parallel()
	f := engineFixture(t, 32)
	original := f.tunnel.handler
	f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == enginePath+"open" {
			f.sp.mu.Lock()
			f.sp.ingestLocked("router", mainThread, routerName, "private question", "", "runner", "")
			f.sp.mu.Unlock()
			writeJSON(out, 400, map[string]string{"error": "fixture rejected"})
			return
		}
		original.ServeHTTP(out, r)
	})
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, 502)
	waitEngine(t, f, "runner", func(w Worker) bool { return w.Ended })
	f.sp.tick(t.Context())
	f.sp.tick(t.Context())
	f.routerDriver.mu.Lock()
	defer f.routerDriver.mu.Unlock()
	sends := f.routerDriver.sentTexts
	if len(sends) != 1 || strings.Count(sends[0], "未投递普通追问 1 条") != 1 || strings.Contains(sends[0], "private question") {
		t.Fatal(sends)
	}
}

func TestLateEngineEOFUpdatesExistingFailure(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	w := &Worker{Name: "runner", Thread: mainThread, AttemptID: "a", Driver: appDriver}
	sp.st.Workers[w.Name] = w
	snap := engineFailureSnap{found: true, code: "turn_failed", msg: "failure"}
	sp.applyEngineFailureLocked(w, snap)
	sp.ingestLocked("router", mainThread, routerName, "sensitive", "", w.Name, "")
	wake := sp.ingestLocked("worker", mainThread, w.Name, "failure", "", routerName, w.Name)
	wake.OutboxID = engineTerminalKey(w.AttemptID)
	w.Ended = true
	sp.applyEngineFailureLocked(w, snap)
	if len(sp.st.Entries) != 1 || len(sp.st.Triggers) != 2 || !strings.Contains(wake.Text, "未投递普通追问 1 条") || !strings.Contains(sp.st.Entries[0].Text, "未投递普通追问 1 条") {
		t.Fatal(wake, sp.st.Entries)
	}
}
