package collie

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSelectionQuoteAPIAndPendingOwner(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	excerpt := strings.Repeat("🌲界", 180)
	first, _ := f.sp.Reply(mainThread, "prefix "+excerpt+" suffix", "", nil, true)
	other, _ := f.sp.Reply(mainThread, "Other pending card", "", nil, true)
	receipt := f.post(t, "say", map[string]string{"text": "yes", "re": first.ID, "quote_text": "  " + excerpt + "  ", "client_id": "0123456789abcdef0123456789abcdef"}, 200)
	entry := f.sp.historyEntryLocked(receipt["entry"].(string))
	q := entry.Re
	if q == nil || q.Entry != first.ID || !q.Excerpt || q.Text != strings.Repeat("🌲界", 150) || utf8.RuneCountInString(q.Text) != 300 {
		t.Fatalf("bad excerpt: %+v", q)
	}
	if first.Pick == nil || first.Pick.By != entry.ID || other.Pick != nil {
		t.Fatal("selection changed ownership")
	}
	trigger := f.sp.st.trigger(receipt["trigger"].(string))
	if !strings.Contains(trigger.Text, q.Text) || strings.Contains(trigger.Text, "suffix") {
		t.Fatal("router did not receive selection")
	}
	reply := f.post(t, "reply", map[string]string{"text": "Received", "re": entry.ID, "quote_text": "yes"}, 200)
	if q := f.sp.historyEntryLocked(reply["entry"].(string)).Re; q == nil || !q.Excerpt || q.Entry != entry.ID || q.Text != "yes" {
		t.Fatal(q)
	}
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	saved, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range saved.Entries {
		if e.ID == entry.ID && e.Re != nil && e.Re.Excerpt && e.Re.Entry == first.ID {
			return
		}
	}
	t.Fatal("selection missing from persisted history")
}
func TestSelectionQuoteRequiresTarget(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	v := f.post(t, "say", map[string]string{"text": "hello", "re": "unknown", "quote_text": "forged"}, 200)
	if f.sp.historyEntryLocked(v["entry"].(string)).Re != nil || strings.Contains(f.sp.st.trigger(v["trigger"].(string)).Text, "forged") {
		t.Fatal("excerpt created an unbound quote")
	}
	q := &Quote{Entry: "e1", Who: "Collie", Text: "whole message"}
	q.selectExcerpt(" \n ")
	if q.Excerpt || q.promptContext() != "[In reply to what you said earlier: \"whole message\"]" {
		t.Fatal(q)
	}
}

func TestSelectionQuoteHistoricalProject(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	task := ledgerContract()
	task.ProjectID = "repo-a"
	if _, err := f.sp.ledger.Dispatch("quote/project", task); err != nil {
		t.Fatal(err)
	}
	w := &Worker{Name: "agent", TaskID: task.TaskID, AttemptID: "a", Thread: mainThread, Topic: "deploy"}
	f.sp.st.Workers[w.Name] = w
	f.sp.st.Settings.NotifyLark = true
	f.sp.lastRouter = []*Trigger{{Source: "worker", Ref: w.Name, Thread: mainThread, SourceAttemptID: "a"}}
	check := func(project, origin, want string) {
		t.Helper()
		e := f.sp.addEntryLocked("user", mainThread, "repeat the deployment", "", "")
		e.ProjectID, e.Topic = project, "deploy"
		if origin != "" {
			e.Re = &Quote{Worker: origin}
		}
		r := f.post(t, "reply", map[string]string{"re": e.ID, "quote_text": "deployment", "text": "done"}, 200)
		q := f.sp.historyEntryLocked(r["entry"].(string)).Re
		if q == nil || !q.Excerpt || q.Entry != e.ID || q.Worker != want || f.sp.notifyBuf[len(f.sp.notifyBuf)-1].re.Worker != want {
			t.Fatalf("%s: %+v", project, q)
		}
	}
	check("repo-b", "", "")
	check("repo-a", "", "agent")
	check("repo-a", "other", "")
}
