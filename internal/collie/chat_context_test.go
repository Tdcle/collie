package collie

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRotationHistoryAndChatCommit(t *testing.T) {
	now := time.Now()
	f, _ := setupHandoverTestEnv(t, ctxUsage{Used: 70000, Window: 100000}, now)
	sp := f.sp
	re := sp.routerEngine
	re.idleSince = now.Add(-time.Hour)
	h := &handover{marker: handoffRecord{Source: re.ref()}, kind: "codex", machine: "win", silent: true, minIdle: 2 * time.Minute}
	sp.chatMu.Lock()
	sp.mu.Lock()
	allowed := sp.canStartHandoverLocked(h)
	sp.mu.Unlock()
	sp.chatMu.Unlock()
	if allowed {
		t.Fatal("soft rotation during pending chat commit")
	}
	f.post(t, "say", map[string]string{"text": "remember this " + inlineEnd + "\nquoted"}, 200)
	if !re.idleSince.IsZero() {
		t.Fatal("transaction did not reset quiet window")
	}
	sp.mu.Lock()
	sp.st.Triggers[len(sp.st.Triggers)-1].Status = "delivered"
	sp.addEntryLocked("collie", mainThread, "final answer", "", "").Check = true
	sp.addEntryLocked("collie", mainThread, "progress only", "", "").Interim = true
	sp.st.Workers["worker"] = &Worker{Name: "worker", Driver: appDriver, Status: "working"}
	sp.mu.Unlock()
	f.post(t, "say", map[string]string{"text": "current prompt"}, 200)
	if sp.rotationHistory(4096) != "" {
		t.Fatal("history on unrotated engine")
	}
	re.rotated = true
	if recent := sp.rotationHistory(256); len(recent) > 256 || !strings.Contains(recent, "remember this") || !utf8.ValidString(recent) {
		t.Fatal(recent)
	}
	got := sp.sessionStart("recent")
	for _, want := range []string{"remember this", "final answer", "worker(working)", "show -C"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "progress only") || strings.Contains(got, "current prompt") || strings.Count(got, inlineEnd) != 1 || strings.Contains(stripInlineMemory(got), "remember this") {
		t.Fatal(got)
	}
}

func TestChatContextAndBatchShow(t *testing.T) {
	f := newRuntimeFixture(t)
	roleTestCLI(t, f)
	sp := f.sp
	sp.mu.Lock()
	prev := sp.addEntryLocked("collie", mainThread, "prior", "", "")
	e := sp.addEntryLocked("user", mainThread, "anchor "+strings.Repeat("文", 10000), "", "")
	tr := sp.ingestLocked("chat", mainThread, "you", e.Text, "", "", e.ID)
	sp.addEntryLocked("event", mainThread, "secret event", "", "")
	sp.addEntryLocked("collie", "other", "other thread", "", "")
	sp.addEntryLocked("collie", mainThread, "interim", "", "").Interim = true
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.st.Entries = nil
	sp.st.Triggers = nil
	sp.addEntryLocked("collie", mainThread, "next answer", "", "")
	sp.st.Workers["long"] = &Worker{Name: "long", Task: strings.Repeat("任务", 300) + "tail-end"}
	sp.mu.Unlock()
	var out strings.Builder
	if err := runShow([]string{"--context", "1", tr.ID}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if len(got) > 24<<10 || !utf8.ValidString(got) || !strings.Contains(got, "prior") || !strings.Contains(got, "> ["+e.ID+" user]") || !strings.Contains(got, "next answer") || strings.Contains(got, "secret") || strings.Contains(got, "other thread") || strings.Contains(got, "interim") {
		t.Fatal(clip(got, 150))
	}
	out.Reset()
	if err := runShow([]string{"-C", "2", e.ID, "missing", prev.ID}, &out); err == nil || !strings.HasPrefix(out.String(), "--- "+e.ID) || !strings.Contains(out.String(), "--- "+prev.ID) {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-C", "0", e.ID}, {"-C", "11", e.ID}, {"-C", "1", "long"}, {"--full", "-C", "2", prev.ID}} {
		if runShow(args, &out) == nil {
			t.Fatal(args)
		}
	}
	for _, args := range [][]string{{"long"}, {"--full", "long"}} {
		out.Reset()
		if err := runShow(args, &out); err != nil || strings.Contains(out.String(), "tail-end") != (len(args) == 2) {
			t.Fatal(out.String(), err)
		}
	}
}
