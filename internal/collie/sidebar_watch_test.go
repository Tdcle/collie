package collie

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSidebarTurnEvidence(t *testing.T) {
	t.Parallel()
	start := time.Unix(200, 0)
	user := sidebarRecord{"user", inputDigest("dispatch"), ""}
	other := sidebarRecord{"user", inputDigest("human"), ""}
	final := sidebarRecord{"final", "answer", ""}
	end := sidebarRecord{"end", "", "turn"}
	busy := sidebarRecord{"activity", "", ""}
	type step struct {
		seconds int
		status  string
		records []sidebarRecord
	}
	cases := []struct {
		name, turn, want string
		steps            []step
	}{
		{"initial idle", "", "", []step{{10, "idle", nil}}},
		{"busy before dispatch", "", "", []step{{1, "working", nil}, {9, "idle", nil}}},
		{"fast complete", "", "completed", []step{{4, "idle", []sidebarRecord{user, final}}}},
		{"next human after end", "turn", "completed", []step{{4, "working", []sidebarRecord{user, final, end, other}}}},
		{"human before end", "", "ambiguous", []step{{4, "idle", []sidebarRecord{user, other, final}}}},
		{"same text second input", "", "ambiguous", []step{{4, "idle", []sidebarRecord{user, user, final}}}},
		{"unrelated turn", "turn", "", []step{{4, "idle", []sidebarRecord{{"end", "other answer", "other"}}}}},
		{"native turn without input echo", "turn", "completed", []step{{4, "", []sidebarRecord{{"start", "", "turn"}, final, end}}}},
		{"aborted", "turn", "aborted", []step{{4, "", []sidebarRecord{{"abort", "", "turn"}}}}},
		{"agy error", "", "error", []step{{4, "", []sidebarRecord{user, {"error", "failed", ""}}}}},
		{"tool supersedes preamble", "", "", []step{{1, "idle", []sidebarRecord{user, final, busy}}}},
		{"blocked", "", "", []step{{4, "blocked", []sidebarRecord{user, final}}, {15, "blocked", nil}}},
		{"background waiting", "", "", []step{{4, "waiting", []sidebarRecord{user, final}}, {15, "waiting", nil}}},
		{"stable idle", "", "completed", []step{{1, "working", []sidebarRecord{user}}, {5, "idle", nil}, {10, "idle", nil}}},
		{"idle bounce", "", "", []step{{1, "working", []sidebarRecord{user}}, {5, "idle", nil}, {8, "", nil}, {10, "idle", nil}}},
		{"exit", "", "exited", []step{{1, "missing", nil}, {5, "missing", nil}, {9, "missing", nil}}},
		{"failed poll interrupts exit", "", "", []step{{1, "missing", nil}, {5, "", nil}, {9, "missing", nil}, {13, "missing", nil}}},
		{"idle across outage", "", "", []step{{1, "working", []sidebarRecord{user}}, {5, "idle", nil}, {90, "idle", nil}}},
		{"tool with stale idle", "", "", []step{{1, "idle", []sidebarRecord{user, busy}}, {10, "idle", nil}}},
		{"expires", "", "unconfirmed", []step{{3600, "", nil}}},
		{"reused identity", "", "superseded", []step{{4, "replaced", nil}}},
		{"partial trailing record", "", "", []step{{4, "partial", []sidebarRecord{user, final}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := sidebarProgress{LastProgress: start}
			a := sidebarAnchor{Turn: tc.turn, Input: user.Value}
			var got string
			for i, step := range tc.steps {
				got = p.advance(a, sidebarSample{Records: step.records, Status: step.status}, start.Add(time.Duration(step.seconds)*time.Second))
				if i < len(tc.steps)-1 && got != "" {
					t.Fatalf("early terminal %s", got)
				}
			}
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestSidebarOwnerCursor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, input, answer string }{
		{"codex", `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"dispatch"}]}}`, `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"text":"answer"}]}}`},
		{"agy", `{"type":"USER_INPUT","content":"dispatch"}`, `{"type":"PLANNER_RESPONSE","content":"answer","status":"DONE"}`},
		{"claude", `{"type":"user","message":{"content":"dispatch"}}`, `{"type":"assistant","message":{"content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn"}}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "transcript.jsonl")
			write := func(text string) {
				t.Helper()
				f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
				if e != nil {
					t.Fatal(e)
				}
				_, e = f.WriteString(text)
				f.Close()
				if e != nil {
					t.Fatal(e)
				}
			}
			write(tc.answer + "\n" + "incomplete")
			a := sidebarAnchor{Kind: tc.kind, Input: inputDigest("dispatch")}
			a.bind(path)
			write(" stale\n" + tc.input + "\n" + tc.answer)
			p := readSidebarPage(&a, a.Cursor)
			if p.Status != "partial" || len(p.Records) != 1 || p.Records[0].Kind != "user" {
				t.Fatalf("partial: %+v", p)
			}
			if tc.kind == "agy" {
				if e := os.WriteFile(filepath.Join(filepath.Dir(path), "transcript_full.jsonl"), []byte(tc.answer+"\n"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			write("\n")
			q := readSidebarPage(&a, p.Cursor)
			if len(q.Records) == 0 || q.Records[0] != (sidebarRecord{"final", "answer", ""}) {
				t.Fatal(q)
			}
			if err := os.WriteFile(path, []byte("rewritten"), 0600); err != nil {
				t.Fatal(err)
			}
			if got := readSidebarPage(&a, q.Cursor); got.Status != "replaced" {
				t.Fatal(got)
			}
		})
	}
	for _, line := range []string{`{"type":"PLANNER_RESPONSE","content":"draft","tool_calls":[{}]}`, `{"type":"PLANNER_RESPONSE","content":"draft","status":"RUNNING"}`} {
		if got := sidebarRecords("agy", []byte(line)); got[0].Kind != "activity" {
			t.Fatal(got)
		}
	}
	for _, phase := range []string{"commentary", "reasoning"} {
		line := `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"` + phase + `","content":[{"text":"draft"}]}}`
		if got := sidebarRecords("codex", []byte(line)); len(got) != 1 || got[0].Kind != "activity" {
			t.Fatal(got)
		}
	}
}

func TestSidebarDurableConsumption(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open := func() (*Server, *Super) {
		t.Helper()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		r, err := openSendReceipts(dir)
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{receipts: r}
		st, err := loadState(db, dir)
		if err != nil {
			t.Fatal(err)
		}
		sp := &Super{s: s, db: db, st: st}
		s.sup = sp
		return s, sp
	}
	s, sp := open()
	claim := func(id, thread string) {
		t.Helper()
		ok, e := s.claimSidebar(id, sidebarSend{To: "cx-test", Text: "dispatch", Thread: thread}, "hash", "unconfirmed")
		if e != nil || !ok {
			t.Fatal(ok, e)
		}
	}
	accept := func(id string) {
		t.Helper()
		ok, e := s.finishSidebar(sendReceipt{ID: id, To: "cx-test", Status: "accepted", Watch: &sidebarAnchor{Kind: "codex", Title: "title", Input: inputDigest("dispatch")}}, "unconfirmed")
		if e != nil || !ok {
			t.Fatal(ok, e)
		}
	}
	claim("old", "old")
	claim("new", "private")
	accept("new")
	accept("old")
	sp.db.Close()
	s.receipts.Close()
	s, sp = open()
	jobs, e := s.sidebarJobs()
	if e != nil || len(jobs) != 1 || jobs[0].ID != "new" || jobs[0].Thread != "private" {
		t.Fatal(jobs, e)
	}
	j := jobs[0]
	j.Progress.Final = "one answer"
	// A failure between the receipt update and INSERT must leave both the
	// in-memory queue and durable watch available for retry.
	_, e = s.receipts.Exec("CREATE TRIGGER fail_test BEFORE INSERT ON triggers BEGIN SELECT RAISE(ABORT,'fixture failure'); END")
	if e != nil {
		t.Fatal(e)
	}
	if e = sp.saveSidebarObservation(j, "completed"); e == nil || len(sp.st.Triggers) != 0 {
		t.Fatal(e)
	}
	if _, e = s.receipts.Exec("DROP TRIGGER fail_test"); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		if e = sp.saveSidebarObservation(j, "completed"); e != nil {
			t.Fatal(e)
		}
	}
	sp.db.Close()
	s.receipts.Close()
	s, sp = open()
	defer sp.db.Close()
	defer s.receipts.Close()
	if jobs, e = s.sidebarJobs(); e != nil || len(jobs) != 0 {
		t.Fatal(jobs, e)
	}
	// With no active watches this also works on a server with no remote RPC client.
	sp.scanSidebarWatches(context.Background())
	if len(sp.st.Triggers) != 1 {
		t.Fatal(sp.st.Triggers)
	}
	trig := sp.st.Triggers[0]
	if trig.Key != "sidebar-turn:new" || trig.Status != "queued" || trig.Thread != "private" || trig.Targets[0] != routerName || !strings.Contains(trig.Text, "one answer") {
		t.Fatal(trig)
	}
}

func TestSidebarObserveEndpoint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, e := openSendReceipts(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	node := &Server{receipts: db, node: true}
	path := filepath.Join(dir, "rollout")
	if e = os.WriteFile(path, nil, 0600); e != nil {
		t.Fatal(e)
	}
	a := sidebarAnchor{Session: "s", Kind: "codex", Input: inputDigest("x")}
	a.bind(path)
	_, e = node.claimSidebar("r", sidebarSend{To: "cx-s", Text: "x"}, "hash", "unconfirmed")
	if e != nil {
		t.Fatal(e)
	}
	_, e = node.finishSidebar(sendReceipt{ID: "r", To: "cx-s", Status: "accepted", Watch: &a}, "unconfirmed")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, []byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\",\"turn_id\":\"t\"}}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/sidebar/sends/r?observe=1", nil)
	req.SetPathValue("id", "r")
	w := httptest.NewRecorder()
	node.sidebarReceipt(w, req)
	var p sidebarSample
	if e = json.Unmarshal(w.Body.Bytes(), &p); e != nil || w.Code != 200 || len(p.Records) != 1 || p.Records[0].Turn != "t" {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	if strings.Contains(w.Body.String(), dir) {
		t.Fatal("leaked owner path")
	}
}

func TestSidebarReceiptSources(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openSendReceipts(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{receipts: db}
	for _, status := range []string{"rejected", "unconfirmed", "queued", "accepted"} {
		id := "older-" + status
		if _, err := s.claimSidebar(id, sidebarSend{To: "cx-old@win"}, "digest", "unconfirmed"); err != nil {
			t.Fatal(err)
		}
		// Older receivers can acknowledge the send but cannot prove its turn.
		if _, err := s.finishSidebar(sendReceipt{ID: id, To: "cx-old@win", Status: status}, "unconfirmed"); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := s.sidebarJobs()
	if err != nil || len(jobs) != 0 {
		t.Fatalf("armed unrelated watches: %v %v", jobs, err)
	}
	req := httptest.NewRequest("GET", "/api/super/sends/older-accepted", nil)
	req.SetPathValue("id", "older-accepted")
	w := httptest.NewRecorder()
	s.sidebarReceipt(w, req)
	var v sendReceipt
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Status != "accepted" || v.WatchState != "unobservable" {
		t.Fatal(w.Body.String(), err)
	}
}

func TestSidebarManagedPaneUsesWorkerMonitor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r, err := openSendReceipts(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	s := &Server{receipts: r}
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s.sup = &Super{s: s, db: db, st: defaultState(dir)}
	s.sup.st.Workers["owned"] = &Worker{Name: "owned", Thread: "origin", PaneID: "w1:p1@win"}
	s.fleet = newFleet("hub", dir)
	win := &Machine{ID: "win", Online: true}
	s.fleet.attach(win)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest("PUT", "/api/super/sends/one", strings.NewReader(`{"to":"w1:p1@win","text":"follow up"}`))
		req.SetPathValue("id", "one")
		w := httptest.NewRecorder()
		s.sidebarReceipt(w, req)
		var v sendReceipt
		if err = json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Status != "queued" {
			t.Fatal(w.Body.String(), err)
		}
	}
	if len(s.sup.st.Triggers) != 1 || s.sup.st.Triggers[0].Targets[0] != "owned" {
		t.Fatal(s.sup.st.Triggers)
	}
	if jobs, err := s.sidebarJobs(); err != nil || len(jobs) != 0 {
		t.Fatal(jobs, err)
	}
	s.fleet.detach("win", win)
	for _, target := range []string{"owned", "w1:p1@win"} {
		req := httptest.NewRequest("PUT", "/api/super/sends/offline", strings.NewReader(`{"to":"`+target+`","text":"follow up"}`))
		req.SetPathValue("id", "offline-"+strings.Split(target, ":")[0])
		w := httptest.NewRecorder()
		s.sidebarReceipt(w, req)
		var v sendReceipt
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Status != "rejected" || len(s.sup.st.Triggers) != 1 {
			t.Fatal(w.Body.String(), err)
		}
	}
}
