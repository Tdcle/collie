package collie

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type sseFrame struct {
	Event string
	Data  string
}

func parseSSEFrames(body string) []sseFrame {
	var frames []sseFrame
	var cur sseFrame
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			if cur.Event != "" || cur.Data != "" {
				frames = append(frames, cur)
				cur = sseFrame{}
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			cur.Event = v
		} else if v, ok := strings.CutPrefix(line, "data: "); ok {
			if cur.Data != "" {
				cur.Data += "\n"
			}
			cur.Data += v
		}
	}
	if cur.Event != "" || cur.Data != "" {
		frames = append(frames, cur)
	}
	return frames
}

func TestStreamEngineChatCatchUpAndStreamingLifecycle(t *testing.T) {
	f := newRuntimeFixture(t)
	w := Worker{
		Name:      "stream-w",
		Kind:      "codex",
		Machine:   "win",
		Driver:    appDriver,
		HandleID:  "h-stream-1",
		AttemptID: "a-stream-1",
		Epoch:     1,
		Session:   "00000000-0000-4000-8000-000000000099",
		Status:    "working",
	}
	f.sp.mu.Lock()
	f.sp.st.Workers[w.Name] = &w
	f.sp.mu.Unlock()

	ref := SessionRef{WorkerID: w.Name, HandleID: w.HandleID, Epoch: w.Epoch, ThreadID: w.Session}
	tref := TurnRef{SessionRef: ref, TurnID: "turn-1"}
	insertEvents := func(startSeq uint64, events ...EngineEvent) {
		t.Helper()
		tx, err := f.sp.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for i, ev := range events {
			raw, err := MarshalEngineEvent(ev)
			if err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			cur := startSeq + uint64(i)
			if _, err := tx.Exec(`INSERT INTO engine_events(machine,attempt_id,handle_id,epoch,seq,cursor,event) VALUES(?,?,?,?,?,?,?)`,
				w.Machine, w.AttemptID, w.HandleID, w.Epoch, cur, cur, raw); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		f.sp.ledger.notifyEngineEvents(w.HandleID)
	}

	// More than one page (512 rows) of deltas in the same turn -> catchUp must merge into 1 patch.
	var batch []EngineEvent
	for i := 1; i <= 540; i++ {
		batch = append(batch, Delta{
			EventHeader: EventHeader{TurnRef: tref, Sequence: uint64(i)},
			ItemID:      "msg-1",
			Text:        fmt.Sprintf("w%d ", i),
		})
	}
	insertEvents(1, batch...)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan struct{})
	fw := newFlushPipeWriter(pw)
	req := httptest.NewRequest("GET", "/api/external/"+join("cx-"+w.Session, "win")+"/chat", nil).WithContext(ctx)
	go func() {
		defer close(done)
		defer pw.Close()
		f.hub.streamEngineChat(fw, req, w)
	}()

	var mu sync.Mutex
	var raw strings.Builder
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		br := bufio.NewReader(pr)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				mu.Lock()
				raw.WriteString(line)
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	waitFor := func(desc string, pred func([]sseFrame) bool) []sseFrame {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			s := raw.String()
			mu.Unlock()
			frames := parseSSEFrames(s)
			if pred(frames) {
				return frames
			}
			time.Sleep(15 * time.Millisecond)
		}
		mu.Lock()
		s := raw.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for %s; frames=%v", desc, parseSSEFrames(s))
		return nil
	}

	frames := waitFor("initial catch-up patch and status", func(fs []sseFrame) bool {
		var hasPatch, hasStatus bool
		for _, fr := range fs {
			if fr.Event == "patch" {
				hasPatch = true
			}
			if fr.Event == "status" {
				hasStatus = true
			}
		}
		return hasPatch && hasStatus
	})

	patchCount := 0
	statusCount := 0
	metaCount := 0
	liveCount := 0
	for _, fr := range frames {
		switch fr.Event {
		case "patch":
			patchCount++
			var p struct {
				Msgs []struct {
					Kind      string `json:"kind"`
					Text      string `json:"text"`
					Phase     string `json:"phase"`
					Streaming bool   `json:"streaming"`
				} `json:"msgs"`
			}
			if err := json.Unmarshal([]byte(fr.Data), &p); err != nil {
				t.Fatal(err)
			}
			if len(p.Msgs) != 1 {
				t.Fatalf("expected 1 merged message in initial patch, got %d", len(p.Msgs))
			}
			m := p.Msgs[0]
			if !m.Streaming || m.Phase != "" {
				t.Fatalf("growing delta must have streaming=true and empty phase, got %+v", m)
			}
			if !strings.HasPrefix(m.Text, "w1 ") || !strings.HasSuffix(m.Text, "w540 ") {
				t.Fatalf("expected merged text w1..w540, got len=%d", len(m.Text))
			}
		case "status":
			statusCount++
		case "meta":
			metaCount++
		case "live":
			liveCount++
		}
	}
	if patchCount != 1 {
		t.Fatalf("expected exactly 1 merged patch on >512 backlog catch-up, got %d", patchCount)
	}
	if metaCount != 1 || statusCount != 1 || liveCount != 0 {
		t.Fatalf("expected meta=1 status=1 live=0, got meta=%d status=%d live=%d", metaCount, statusCount, liveCount)
	}

	// ToolActivity settles growing commentary message.
	insertEvents(541, ToolActivity{
		EventHeader: EventHeader{TurnRef: tref, Sequence: 541},
		ItemID:      "tool-1",
		Type:        "commandExecution",
		Phase:       "started",
		Item:        json.RawMessage(`{"command":"go test"}`),
	})
	waitFor("tool settles commentary", func(fs []sseFrame) bool {
		return strings.Contains(joinFrameData(fs, "patch"), `"phase":"commentary"`)
	})

	// Second assistant delta followed by TurnCompleted settles final_answer.
	insertEvents(542,
		Delta{EventHeader: EventHeader{TurnRef: tref, Sequence: 542}, ItemID: "msg-2", Text: "done answer"},
		TurnCompleted{EventHeader: EventHeader{TurnRef: tref, Sequence: 543}, Status: "completed", FinalText: "done answer"},
	)
	waitFor("turn completed final_answer", func(fs []sseFrame) bool {
		return strings.Contains(joinFrameData(fs, "patch"), `"phase":"final_answer"`)
	})

	cancel()
	<-done
	<-readDone
}

func joinFrameData(frames []sseFrame, event string) string {
	var b strings.Builder
	for _, fr := range frames {
		if fr.Event == event {
			b.WriteString(fr.Data)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

type flushPipeWriter struct {
	mu     sync.Mutex
	header http.Header
	code   int
	w      *io.PipeWriter
}

func newFlushPipeWriter(pw *io.PipeWriter) *flushPipeWriter {
	return &flushPipeWriter{header: make(http.Header), code: 200, w: pw}
}

func (f *flushPipeWriter) Header() http.Header        { return f.header }
func (f *flushPipeWriter) WriteHeader(statusCode int) { f.code = statusCode }
func (f *flushPipeWriter) Flush()                     {}
func (f *flushPipeWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.Write(p)
}

func TestForegroundEnginePollPriorityAndSlotBorrowing(t *testing.T) {
	f := newRuntimeFixture(t)
	f.machine.EngineCaps = []string{batchCap}

	bgBlocked := make(chan string, 2)
	fgHits := make(chan time.Time, 32)
	releaseBG := make(chan struct{})
	defer close(releaseBG)

	f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("worker")
		if name == "bg1" || name == "bg2" {
			select {
			case bgBlocked <- name:
			default:
			}
			select {
			case <-releaseBG:
			case <-r.Context().Done():
			}
			http.Error(out, "blocked", 503)
			return
		}
		if name == "fg" && r.URL.Path == enginePath+"batch" {
			select {
			case fgHits <- time.Now():
			default:
			}
		}
		ref := SessionRef{name, name, 1, "test"}
		writeJSON(out, 200, engineBatch{Snapshot: SessionSnapshot{SessionRef: ref, ActiveTurn: &TurnRef{SessionRef: ref, TurnID: "t1"}}})
	})

	f.sp.mu.Lock()
	f.sp.st.Workers["bg1"] = &Worker{Name: "bg1", Machine: "win", HandleID: "bg1", Epoch: 1, Generation: 1, Driver: appDriver, Status: "working"}
	f.sp.st.Workers["bg2"] = &Worker{Name: "bg2", Machine: "win", HandleID: "bg2", Epoch: 1, Generation: 2, Driver: appDriver, Status: "working"}
	fg := &Worker{Name: "fg", Machine: "win", HandleID: "fg", Epoch: 1, Generation: 3, Session: "test", Driver: appDriver, Status: "working"}
	f.sp.st.Workers["fg"] = fg
	wake := make(chan struct{}, 1)
	f.sp.engineWake = wake
	f.sp.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.sp.runEnginePolls(ctx, wake) }()
	defer func() { cancel(); <-done }()

	// Wait for both background slots to be occupied.
	seenBG := map[string]bool{}
	deadline := time.After(3 * time.Second)
	for len(seenBG) < 2 {
		select {
		case n := <-bgBlocked:
			seenBG[n] = true
		case <-deadline:
			t.Fatalf("expected 2 blocked background polls, got %v", seenBG)
		}
	}

	// Unwatched fg must remain blocked behind pollsPerMachine=2.
	select {
	case <-fgHits:
		t.Fatal("unwatched fg should not borrow the foreground slot")
	case <-time.After(150 * time.Millisecond):
	}

	// Watching fg borrows the extra slot and polls at ~foregroundPoll (125ms).
	unwatch := f.sp.watchEngineChat(*fg)
	var t1, t2 time.Time
	select {
	case t1 = <-fgHits:
	case <-time.After(2 * time.Second):
		unwatch()
		t.Fatal("watched fg was starved behind 2 blocked bg polls")
	}
	select {
	case t2 = <-fgHits:
	case <-time.After(2 * time.Second):
		unwatch()
		t.Fatal("watched fg did not re-poll quickly")
	}
	if gap := t2.Sub(t1); gap < 80*time.Millisecond || gap > 400*time.Millisecond {
		unwatch()
		t.Fatalf("expected foreground poll cadence ~125ms, got %v", gap)
	}

	// Wait briefly if pollDelay hasn't settled yet, then verify unwatch relaxes to normalPoll.
	delayDeadline := time.Now().Add(300 * time.Millisecond)
	var watchedDelay time.Duration
	for time.Now().Before(delayDeadline) {
		f.sp.mu.Lock()
		watchedDelay = fg.pollDelay
		f.sp.mu.Unlock()
		if watchedDelay == foregroundPoll {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if watchedDelay != foregroundPoll {
		unwatch()
		t.Fatalf("expected pollDelay=%v while watched, got %v", foregroundPoll, watchedDelay)
	}

	unwatch()
	f.sp.mu.Lock()
	delayAfter := fg.pollDelay
	f.sp.mu.Unlock()
	if delayAfter != normalPoll {
		t.Fatalf("expected pollDelay relaxed to %v after unwatch, got %v", normalPoll, delayAfter)
	}
}

func TestCodexSteerKeepsWSAliveAndStreamExternalThrottles(t *testing.T) {
	sockDir, err := os.MkdirTemp("", "cx*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	home := sockDir

	codexHome := filepath.Join(home, ".codex")
	ctrlDir := filepath.Join(codexHome, "app-server-control")
	if err := os.MkdirAll(ctrlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(ctrlDir, "app-server-control.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Skipf("AF_UNIX listen unavailable (path len=%d): %v", len(sockPath), err)
	}
	defer ln.Close()

	threadID := "00000000-0000-4000-8000-000000000777"
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "12", "29")
	if err := os.MkdirAll(rolloutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(rolloutDir, "rollout-"+threadID+".jsonl")
	if err := os.WriteFile(rolloutPath, []byte(`{"type":"turn_started","turn_id":"turn-steer-1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var conns []*websocket.Conn
	var steerCount atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		conns = append(conns, ws)
		mu.Unlock()
		defer ws.CloseNow()
		ctx := r.Context()
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID     *int64 `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(b, &req) != nil || req.ID == nil {
				continue
			}
			reply := func(res any) {
				msg := map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": res}
				raw, _ := json.Marshal(msg)
				_ = ws.Write(ctx, websocket.MessageText, raw)
			}
			switch req.Method {
			case "initialize":
				reply(map[string]any{})
			case "thread/loaded/list":
				reply(map[string]any{"data": []string{threadID}})
			case "thread/resume":
				reply(map[string]any{})
			case "thread/read":
				reply(map[string]any{
					"thread": map[string]any{
						"path": rolloutPath,
						"turns": []map[string]any{
							{"id": "turn-steer-1", "status": "inProgress"},
						},
					},
				})
			case "turn/steer":
				n := steerCount.Add(1)
				reply(map[string]any{"turnId": "turn-steer-1"})
				go func(conn *websocket.Conn, seq int32) {
					time.Sleep(25 * time.Millisecond)
					for i := 0; i < 4; i++ {
						notif := map[string]any{
							"jsonrpc": "2.0",
							"method":  "item/agentMessage/delta",
							"params": map[string]any{
								"threadId": threadID,
								"itemId":   fmt.Sprintf("item-%d", seq),
								"delta":    fmt.Sprintf("s%d-%d ", seq, i),
							},
						}
						raw, _ := json.Marshal(notif)
						_ = conn.Write(ctx, websocket.MessageText, raw)
						time.Sleep(5 * time.Millisecond)
					}
				}(ws, n)
			case "thread/unsubscribe":
				reply(map[string]any{})
			default:
				reply(map[string]any{})
			}
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	s := &Server{home: home}
	t.Cleanup(func() {
		cancelCodexWatcher(threadID)
		clearCodexStream(threadID)
	})

	// First turn/steer keeps WS open and captures deltas.
	if err := s.codexDaemonSend(context.Background(), threadID, "steer one", "", "", false, nil); err != nil {
		t.Fatalf("first turn/steer: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		txt, _ := getCodexStreamSnapshot(threadID)
		if strings.Contains(txt, "s1-3") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if txt, _ := getCodexStreamSnapshot(threadID); !strings.Contains(txt, "s1-3") {
		t.Fatalf("expected deltas from first turn/steer, got %q", txt)
	}

	// Second turn/steer supersedes the first watcher cleanly without leaking old deltas.
	if err := s.codexDaemonSend(context.Background(), threadID, "steer two", "", "", false, nil); err != nil {
		t.Fatalf("second turn/steer: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		txt, _ := getCodexStreamSnapshot(threadID)
		if strings.Contains(txt, "s2-3") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if txt, _ := getCodexStreamSnapshot(threadID); !strings.Contains(txt, "s2-3") {
		t.Fatalf("expected deltas from second turn/steer, got %q", txt)
	}
	if steerCount.Load() != 2 {
		t.Fatalf("expected 2 steer RPCs, got %d", steerCount.Load())
	}

	// Verify streamExternal throttles 20 rapid deltas in 30ms into <= 3 streaming frames.
	extThread := "00000000-0000-4000-8000-000000000888"
	t.Cleanup(func() { clearCodexStream(extThread) })
	extID := "cx-test-throttle"
	externalCache.Lock()
	externalCache.at = time.Now()
	externalCache.list = []*External{{
		ID:      extID,
		Session: extThread,
		Kind:    "codex",
		PID:     os.Getpid(),
		desktop: true,
		Live:    true,
		Status:  "working",
	}}
	externalCache.Unlock()
	t.Cleanup(func() {
		externalCache.Lock()
		externalCache.at = time.Time{}
		externalCache.list = nil
		externalCache.Unlock()
	})

	sctx, scancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	fw := newFlushPipeWriter(pw)
	req := httptest.NewRequest("GET", "/api/external/"+extID+"/stream", nil).WithContext(sctx)
	req.SetPathValue("id", extID)
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		defer pw.Close()
		s.streamExternal(fw, req)
	}()

	var smu sync.Mutex
	var sbuf strings.Builder
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		br := bufio.NewReader(pr)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				smu.Lock()
				sbuf.WriteString(line)
				smu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	// Wait for initial meta frame.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		smu.Lock()
		ok := strings.Contains(sbuf.String(), "event: meta")
		smu.Unlock()
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i := 0; i < 20; i++ {
		appendCodexStreamDelta(extThread, "item-fast", fmt.Sprintf("d%d ", i), "")
		time.Sleep(1500 * time.Microsecond)
	}
	time.Sleep(180 * time.Millisecond)
	scancel()
	<-streamDone
	<-readDone

	smu.Lock()
	frames := parseSSEFrames(sbuf.String())
	smu.Unlock()
	var streamFrames []sseFrame
	for _, fr := range frames {
		if fr.Event == "streaming" {
			streamFrames = append(streamFrames, fr)
		}
	}
	if len(streamFrames) == 0 || len(streamFrames) > 3 {
		t.Fatalf("expected 1..3 throttled streaming frames for 20 rapid deltas, got %d: %+v", len(streamFrames), streamFrames)
	}
	last := streamFrames[len(streamFrames)-1].Data
	if !strings.Contains(last, "d19") {
		t.Fatalf("expected final throttled frame to contain d19, got %q", last)
	}
}

func TestRouterFastPollAndReplyStepNoDeltaLeak(t *testing.T) {
	// 1) Command variants recognized as "正在整理回复…"
	for _, cmd := range []string{
		"collie reply 'hello'",
		`/usr/local/bin/collie reply "ok"`,
		`C:\tools\collie.exe reply --to t1 "hi"`,
		`echo prep && collie reply "done"`,
		`(collie reply "wrapped")`,
		`bash -c 'collie reply "nested"'`,
	} {
		ev := &ToolActivity{Item: json.RawMessage(fmt.Sprintf(`{"command":%q}`, cmd))}
		if got := routerStepFromToolActivity(ev); got != "正在整理回复…" {
			t.Fatalf("routerStepFromToolActivity(%q) = %q, want 正在整理回复…", cmd, got)
		}
	}
	if got := routerStepFromToolActivity(&ToolActivity{Item: json.RawMessage(`{"command":"go test ./..."}`)}); got == "正在整理回复…" {
		t.Fatalf("unrelated command wrongly mapped to reply step: %q", got)
	}

	// 2) pollRouterEngine updates plan/step and drops *Delta.
	f := newRuntimeFixture(t)
	re := &routerEngineState{
		HandleID:     "router-fast-1",
		Epoch:        1,
		Driver:       appDriver,
		Kind:         "codex",
		Machine:      "win",
		SessionID:    "sess-r1",
		Status:       "working",
		ActiveTurnID: "turn-r1",
		TurnSeq:      1,
	}
	f.sp.mu.Lock()
	f.sp.st.Settings.RouterKind = "codex"
	f.sp.routerEngine = re
	f.sp.mu.Unlock()

	var eventsPolls atomic.Int32
	f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case enginePath + "events":
			eventsPolls.Add(1)
			deltaRaw, _ := MarshalEngineEvent(Delta{
				EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: re.ref(), TurnID: "turn-r1"}, Sequence: 1},
				ItemID:      "secret-item",
				Text:        "PRIVATE ROUTER DELTA MUST NOT LEAK",
			})
			planRaw, _ := MarshalEngineEvent(PlanUpdate{
				EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: re.ref(), TurnID: "turn-r1"}, Sequence: 2},
				Steps:       []PlanStep{{Title: "Inspect logs", Status: "in_progress"}},
			})
			toolRaw, _ := MarshalEngineEvent(ToolActivity{
				EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: re.ref(), TurnID: "turn-r1"}, Sequence: 3},
				ItemID:      "tc-reply",
				Type:        "commandExecution",
				Phase:       "started",
				Item:        json.RawMessage(`{"command":"collie reply 'status ok'"}`),
			})
			writeJSON(out, 200, EngineEventPage{
				NextCursor: 3,
				Records: []EngineRecord{
					{Cursor: 1, Event: deltaRaw},
					{Cursor: 2, Event: planRaw},
					{Cursor: 3, Event: toolRaw},
				},
			})
		case enginePath + "snapshot":
			writeJSON(out, 200, SessionSnapshot{
				SessionRef: re.ref(),
				ActiveTurn: &TurnRef{SessionRef: re.ref(), TurnID: "turn-r1"},
			})
		default:
			http.NotFound(out, r)
		}
	})

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.sp.runRouterPolls(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if eventsPolls.Load() >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runRouterPolls did not drain on cancel")
	}

	if eventsPolls.Load() < 2 {
		t.Fatalf("expected runRouterPolls to poll rapidly while working, got %d polls", eventsPolls.Load())
	}
	f.sp.mu.Lock()
	step := f.sp.routerStep
	plan := append([]PlanStep(nil), f.sp.routerPlan...)
	entries := len(f.sp.st.Entries)
	f.sp.mu.Unlock()

	if step != "正在整理回复…" {
		t.Fatalf("expected routerStep=正在整理回复…, got %q", step)
	}
	if len(plan) != 1 || plan[0].Title != "Inspect logs" {
		t.Fatalf("unexpected routerPlan: %+v", plan)
	}
	if entries != 0 {
		t.Fatalf("router delta leaked into chat entries: %d", entries)
	}
}
