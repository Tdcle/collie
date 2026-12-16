package collie

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgyUpgradeWaitsForCompleteRecords(t *testing.T) {
	dir := t.TempDir()
	compact := filepath.Join(dir, "transcript.jsonl")
	full := filepath.Join(dir, "transcript_full.jsonl")
	line := func(text string) string {
		return fmt.Sprintf("{\"type\":\"PLANNER_RESPONSE\",\"content\":%q}\n", text)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The last record has no message of its own. Equal visible counts, or
	// a much larger full file, do not mean that the two logs are in sync.
	const result = "{\"type\":\"GENERIC\",\"content\":\"done\"}\n"
	write(compact, line("short")+line("second")+result)
	tr := newTranscript(compact, "agy")
	tr.openTail()
	var syncer msgSync
	syncer.patch(tr)
	long := strings.Repeat("x", 1<<20+100)
	data := line(long) + line("second") + strings.TrimSuffix(result, "\n")
	write(full, data)
	if tr.update() || tr.path != compact || tr.view()[0].Text != "short" {
		t.Fatal("live reader promoted a full file with an incomplete last record")
	}
	if first := newTranscript(full, "agy"); first.path != compact {
		t.Fatal("opening by session ID bypassed the catch-up check")
	}
	write(full, data+"\n")
	if !tr.update() || tr.path != full {
		t.Fatal("unchanged compact transcript did not promote after full caught up")
	}
	patch := syncer.patch(tr)
	if patch == nil || patch.From != patch.Base || len(patch.Msgs) != 2 || patch.Msgs[0].Text != long {
		t.Fatal("viewer did not receive the untruncated reply")
	}
	write(full, data+"\n"+line("third"))
	if !tr.update() || tr.msgs[len(tr.msgs)-1].Text != "third" || tr.update() {
		t.Fatal("reader did not continue at the correct full-file offset")
	}
}

func TestAgyPagingUsesOneFilePerCursor(t *testing.T) {
	dir := t.TempDir()
	compact := filepath.Join(dir, "transcript.jsonl")
	full := filepath.Join(dir, "transcript_full.jsonl")
	var shortLog, fullLog strings.Builder
	const n = 210
	for i := 0; i < n; i++ {
		fmt.Fprintf(&shortLog, "{\"type\":\"PLANNER_RESPONSE\",\"content\":\"short %d\"}\n", i)
		fmt.Fprintf(&fullLog, "{\"type\":\"PLANNER_RESPONSE\",\"content\":\"%d %s\"}\n", i, strings.Repeat("x", 8192))
	}
	if err := os.WriteFile(compact, []byte(shortLog.String()), 0600); err != nil {
		t.Fatal(err)
	}
	tr := newTranscript(compact, "agy")
	tr.openTail()
	shortCursor := tr.earlierCursor()
	var syncer msgSync
	syncer.patch(tr)
	if err := os.WriteFile(full, []byte(fullLog.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if !tr.update() {
		t.Fatal("expected path change")
	}
	// A page requested with the old compact cursor can arrive after the switch.
	msgs, _ := earlierMessages(full, "agy", shortCursor, 10)
	if len(msgs) != 10 || msgs[9].Text != fmt.Sprintf("short %d", n-maxMessages-1) {
		t.Fatal("old compact cursor was interpreted as a full-file offset")
	}
	patch := syncer.patch(tr)
	if patch == nil || patch.From != patch.Base || patch.Earlier <= int64(shortLog.Len()) {
		t.Fatal("viewer did not receive the new full-file cursor")
	}
	want := n - maxMessages
	for cursor := patch.Earlier; cursor > 0; {
		page, next := earlierMessages(compact, "agy", cursor, 19)
		if len(page) == 0 || next >= cursor {
			t.Fatalf("page at %d failed to advance: %d", cursor, next)
		}
		for i := len(page) - 1; i >= 0; i-- {
			want--
			if !strings.HasPrefix(page[i].Text, fmt.Sprintf("%d ", want)) || len(page[i].Text) < 8192 {
				t.Fatalf("missing or truncated full message %d", want)
			}
		}
		cursor = next
	}
	if want != 0 {
		t.Fatalf("first %d messages missing", want)
	}
}

func TestAgyErrorMessageFallbackAndFlag(t *testing.T) {
	t.Parallel()

	tr := transcriptAtPath("", "agy")

	// Empty content + empty error -> ignored.
	if tr.agyLine([]byte(`{"type":"ERROR_MESSAGE","content":"  ","error":""}`)) {
		t.Fatalf("empty ERROR_MESSAGE should be ignored")
	}

	// Empty content falls back to error field and marks Error=true.
	lineErrOnly := []byte(`{"type":"ERROR_MESSAGE","content":"","error":"NOT_FOUND (code 404): Requested entity was not found."}`)
	if !tr.agyLine(lineErrOnly) {
		t.Fatalf("ERROR_MESSAGE with error fallback should be parsed")
	}
	if len(tr.msgs) != 1 {
		t.Fatalf("msgs = %d, want 1", len(tr.msgs))
	}
	if !tr.msgs[0].Error || tr.msgs[0].Text != "⚠ NOT_FOUND (code 404): Requested entity was not found." {
		t.Fatalf("got msg %+v, want Error=true with fallback text", tr.msgs[0])
	}

	// Non-empty content wins over error and still marks Error=true.
	lineContent := []byte(`{"type":"ERROR_MESSAGE","content":"Agent execution terminated due to error","error":"secondary"}`)
	if !tr.agyLine(lineContent) {
		t.Fatalf("ERROR_MESSAGE with content should be parsed")
	}
	if len(tr.msgs) != 2 || !tr.msgs[1].Error || tr.msgs[1].Text != "⚠ Agent execution terminated due to error" {
		t.Fatalf("got msg[1] %+v, want Error=true with content text", tr.msgs[1])
	}

	// Sidebar observer also falls back to e.Error when e.Content is empty.
	recs := sidebarRecords("agy", lineErrOnly)
	if len(recs) != 1 || recs[0].Kind != "error" || !strings.Contains(recs[0].Value, "NOT_FOUND (code 404)") {
		t.Fatalf("sidebarRecords error fallback = %+v, want error record", recs)
	}
}
