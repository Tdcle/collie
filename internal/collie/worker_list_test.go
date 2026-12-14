package collie

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestListOverviewReduction(t *testing.T) {
	f := newRuntimeFixture(t)
	sp := f.sp
	var old strings.Builder
	now := time.Now()
	var open []string
	for i := range 65 {
		w := &Worker{Name: fmt.Sprintf("sample-%02d", i), CreatedAt: now.Add(-time.Duration(i) * time.Minute), Thread: mainThread, Kind: "claude", Task: strings.Repeat("匿名夹具任务描述", 10), Status: "gone", Stopped: true, Ended: true}
		if i < 2 {
			w.Ended = false
			w.Stopped = false
			w.Status = []string{"blocked", "unconfirmed"}[i]
			open = append(open, w.Name)
		}
		if i >= 2 && i < 8 {
			w.Status = "failed"
			w.Identity = &dispatchIdentity{ProjectID: "p"}
		}
		sp.st.Workers[w.Name] = w
		fmt.Fprintf(&old, "  %-14s %-8s %-8s thread=%s  %s\n", w.Name, w.Kind, w.Status, w.Thread, clip(firstLine(w.Task), 70))
	}
	sp.st.Entries = append(sp.st.Entries, &Entry{ID: "open-chat", Role: "collie", Thread: mainThread, Text: "check this", Check: true, At: now})
	open = append(open, "open-chat")
	got := sp.List()
	before, after := utf8.RuneCountInString(old.String()), utf8.RuneCountInString(got)
	t.Logf("legacy worker rows=%d runes, entire overview=%d, reduction %.1f%%", before, after, 100*(1-float64(after)/float64(before)))
	if after*2 > before || !strings.Contains(got, "已结束 63") || strings.Count(got, " failed ") != 3 || strings.Contains(got, "sample-05") {
		t.Fatal(got)
	}
	for _, name := range open {
		if !strings.Contains(got, name) {
			t.Fatal("missing", name)
		}
	}
	history := sp.list(listOptions{history: true, project: "p", status: "failed", details: true})
	if strings.Count(history, " failed ") != 6 || !strings.Contains(history, "sample-07") || strings.Contains(history, "sample-08") {
		t.Fatal(history)
	}
}

func TestUniqueContextAndMandatoryConstraints(t *testing.T) {
	c := ledgerContract()
	c.Acceptance = append(c.Acceptance, c.Acceptance[0])
	brief := uniqueBrief(c.Goal + "\n\n" + c.Goal)
	d := ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"project", "current", "live"}, Rev: 1, Content: "facts", Evidence: []string{"source-1", "source-1"}}
	req := ContextRequest{Binding: ProjectBinding{ProjectID: "project"}, Brief: brief, Contract: c, Documents: []ProjectMemoryDoc{d, d}}
	got := BuildContext(req)
	for _, s := range []string{"verify ledger", "go test -race", "source-1", "facts"} {
		if strings.Count(brief+got.Text, s) != 1 {
			t.Fatal(got)
		}
	}
	req.Brief = strings.Repeat("must keep constraints ", 400)
	got = BuildContext(req)
	if got.Tokens > got.Budget || len(got.Sources) == 0 || !strings.Contains(got.Text, "Permission ceiling") || !strings.Contains(got.Text, "go test -race") || !strings.Contains(got.Text, "facts") {
		t.Fatal(got)
	}
}
