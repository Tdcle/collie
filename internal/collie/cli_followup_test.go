package collie

import (
	"strings"
	"testing"
	"time"
)

func TestSpawnOrSendNativeWorker(t *testing.T) {
	f := newRuntimeFixture(t)
	roleTestCLI(t, f)
	f.spawn(t, "running", "original")
	// A rework may hold requestMu while waiting for spawnMu. A live send
	// must never need spawnMu, or it could invert that order.
	f.sp.spawnMu.Lock()
	result := make(chan error, 1)
	go func() { result <- cliSpawn([]string{"--resume", "running", "--or-send", "more work"}) }()
	select {
	case err := <-result:
		f.sp.spawnMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		f.sp.spawnMu.Unlock()
		<-result
		t.Fatal("live follow-up blocked on spawnMu")
	}
	sp := f.sp
	sp.mu.Lock()
	var count int
	for _, tr := range sp.st.Triggers {
		if tr.Text == "more work" && tr.Status == "queued" && len(tr.Targets) == 1 && tr.Targets[0] == "running" {
			count++
		}
	}
	sp.mu.Unlock()
	if count != 1 {
		t.Fatalf("queued %d follow-ups", count)
	}
	for _, args := range [][]string{{"--or-send", "text"}, {"--resume", "running", "--or-send", "--role", "review", "text"}, {"--resume", "running", "--or-send", "--request-id", "x", "text"}, {"--resume", "missing", "--or-send", "text"}} {
		if err := cliSpawn(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if got, ok := sp.Show("running"); !ok || !strings.Contains(got, "collie send running") {
		t.Fatal(got)
	}
}

func TestSpawnOrSendEndedWorker(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	old := &Worker{Name: "previous", Kind: "codex", Driver: appDriver, Thread: "prior", Cwd: "C:/repo", Machine: "win", Session: "fixture-worker-session", Ended: true, Stopped: true}
	f.sp.st.Workers[old.Name] = old
	if got, ok := f.sp.Show(old.Name); !ok || !strings.Contains(got, "spawn --resume previous") {
		t.Fatal(got)
	}
	body := map[string]any{"resume": old.Name, "task": "resume work", "or_send": true}
	result := f.post(t, "spawn", body, 202)
	if result["worker"] != old.Name || result["thread"] != "prior" || result["action"] == "send" {
		t.Fatal(result)
	}
}

func TestReadOnlyListLimitAndTimerShow(t *testing.T) {
	f := newRuntimeFixture(t)
	roleTestCLI(t, f)
	sp := f.sp
	for i, name := range []string{"old", "new", "other"} {
		sp.st.Workers[name] = &Worker{Name: name, Kind: "agy", Ended: true, Status: "failed", CreatedAt: time.Unix(int64(i), 0)}
	}
	sp.st.Workers["other"].Status = "done"
	sp.st.Timers = []*Timer{{ID: "disabled", Text: strings.Repeat("note", 60), Spec: "every 2h"}}
	b, err := cliCall("GET", "/api/super/list?history=1&status=failed&limit=1", nil)
	if err != nil || strings.Contains(string(b), "old") || !strings.Contains(string(b), "new") || strings.Contains(string(b), "other") {
		t.Fatalf("%s %v", b, err)
	}
	if err := cliList([]string{"--history", "--limit", "1"}); err != nil {
		t.Fatal(err)
	}
	if err := cliList([]string{"--limit", "0"}); err == nil {
		t.Fatal("zero limit")
	}
	if err := cliList([]string{"--limit", "-1"}); err == nil {
		t.Fatal("negative limit")
	}
	if err := cliTimer([]string{"show", "disabled"}); err != nil {
		t.Fatal(err)
	}
	if err := cliTimer([]string{"show", "missing"}); err == nil {
		t.Fatal("missing timer")
	}
	if sp.st.Timers[0].Enabled || len(sp.st.Timers) != 1 {
		t.Fatal("timer changed")
	}
}
