package collie

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNativeHandoffTurnOne(t *testing.T) {
	for _, kind := range []string{"codex", "agy"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			first, next := newStubRouterDriver("old"), newStubRouterDriver("new")
			factory := func() EngineDriver {
				first.mu.Lock()
				defer first.mu.Unlock()
				if first.closed {
					return next
				}
				return first
			}
			srv, sp := newRouterEngineTestSuper(t, dir, factory)
			sp.snapshotHistoryFn = skipDreamHistory
			srv.engines.factories[acpDriver] = factory
			srv.fleet = newFleet("hub", dir)
			sp.st.Settings.RouterKind = kind
			if _, err := sp.openRouterEngine(ctx, &Machine{Local: true}, kind, sp.routerDir(), "", ""); err != nil {
				t.Fatal(err)
			}
			sp.routerLaunchAt = time.Now().Add(-time.Hour)
			sp.routerEngine.LastUsage = ctxUsage{Window: 100000, Used: 80000}
			sp.checkHandover(ctx, map[string]liveAgent{routerName: sp.routerEngine.liveView()}, true)
			if sp.handover == nil || len(first.sentTexts) != 1 || first.sentTexts[0] != handoffPrompt || len(handoffPrompt) > 512 {
				t.Fatal(first.sentTexts)
			}
			first.clearActiveTurn()
			first.emit(&TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: first.ref, TurnID: "turn-1"}, Sequence: 1}, Status: "completed", FinalText: "## Decided\n- Keep the user's branch."})
			deadline := time.Now().Add(15 * time.Second)
			for !sp.handover.completed && time.Now().Before(deadline) {
				sp.pollRouterEngine(ctx)
				time.Sleep(time.Millisecond * 10)
			}
			if !sp.handover.completed {
				t.Fatal("terminal event missing")
			}
			sp.checkHandover(ctx, map[string]liveAgent{routerName: sp.routerEngine.liveView()}, false)
			for {
				sp.mu.Lock()
				launching := sp.routerLaunching
				sp.mu.Unlock()
				if !launching {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("restart timeout")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !sp.routerFresh || sp.routerEngine == nil || !sp.routerEngine.rotated || sp.routerEngine.handoff == nil {
				t.Fatalf("no fresh handoff: %+v", sp.routerEngine)
			}
			if err := sp.sendRouterEngine(ctx, sp.sessionStart("recent"), []*Trigger{{Source: "chat"}}, false); err != nil {
				t.Fatal(err)
			}
			next.mu.Lock()
			got := next.sentTexts[0]
			next.mu.Unlock()
			if strings.Count(got, "Keep the user's branch.") != 1 || strings.Contains(stripInlineMemory(got), "Keep the user's branch.") || !strings.Contains(got, handoffEnd) {
				t.Fatal(got)
			}
			var n int
			if err := sp.db.QueryRow("SELECT count(*) FROM kv WHERE k=?", handoffKey).Scan(&n); err != nil || n != 0 {
				t.Fatalf("unconsumed handoff %d: %v", n, err)
			}
		})
	}
}

func TestHandoffCleanDelta(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"好的，收到。", "交接完成！", "OK", "Done, saved.", "Nothing to hand off.", "## Open\n- 无", "## Active\n- [none]", "API error: bad", "已取消", "Draft: partial", "## Open\n- important\nError: stopped", "--- collie:hub-memory end ---", "\x00"} {
		if got := handoffDelta(s); got != "" {
			t.Errorf("%q survived: %s", s, got)
		}
	}
	raw := "## Active\r\n- active\r\n" + strings.Repeat("- busy\n  continuation\n", 500) + "## Open\n- check\n## Decided (vetoes)\n- keep\n" + strings.Repeat("- 守住规则\n", 295)
	got := handoffDelta(raw)
	if len(got)+handoffFraming > 4096 || !utf8.ValidString(got) || !strings.Contains(got, "- active") || !strings.Contains(got, "- check") || strings.Count(got, "守住规则") < 260 || strings.Contains(got, "busy") {
		t.Fatalf("section priorities: %d", len(got))
	}
	if got := handoffDelta("## Open\n- token=supersecret123"); strings.Contains(got, "supersecret123") {
		t.Fatal(got)
	}
}

func TestHandoffRejectsAbnormalTranscript(t *testing.T) {
	t.Parallel()
	ref := SessionRef{WorkerID: routerName, HandleID: "old", Epoch: 1, ThreadID: "session"}
	for _, mode := range []string{"interrupted", "unconfirmed", "failed", "wrong session", "wrong turn", "error", "cancel", "tool", "fault", "draft"} {
		h := handover{marker: handoffRecord{Source: ref}, turn: "t"}
		ev := &TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: ref, TurnID: "t"}}, Status: "completed", FinalText: "- never inject"}
		switch mode {
		case "wrong session":
			ev.ThreadID = "another"
		case "wrong turn":
			ev.TurnID = "stale"
		case "error":
			ev.Error = []byte(`{"message":"boom"}`)
		case "tool":
			h.observe(&ToolActivity{EventHeader: ev.EventHeader}, false)
		case "fault":
			h.observe(&Fault{}, false)
		case "draft":
			h.observe(&Delta{EventHeader: ev.EventHeader, Text: ev.FinalText}, false)
			ev.FinalText = ""
		case "cancel":
		default:
			ev.Status = mode
		}
		h.observe(ev, mode == "cancel")
		if !h.invalid && h.reply != "" {
			t.Errorf("%s accepted", mode)
		}
	}
}

func TestHandoffRestartAndSessionIsolation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := &Server{home: dir}
	h := &handover{marker: handoffRecord{ID: "id", Source: SessionRef{ThreadID: "old", HandleID: "one"}, Started: time.Now(), Kind: "codex"}, completed: true, turn: "t", reply: "- pending"}
	var ticket *handoffRecord
	t.Run("crash before finalize", func(t *testing.T) {
		sp := openTestSuper(t, srv, dir)
		if err := sp.armHandoff(h); err != nil {
			t.Fatal(err)
		}
		var marker string
		if err := sp.readDB().QueryRow("SELECT v FROM kv WHERE k=?", handoffKey).Scan(&marker); err != nil || h.marker.PreHandoffHash == "" || marker != h.marker.encode() {
			t.Fatal("active fingerprint not persisted", err)
		}
	})
	t.Run("reserve", func(t *testing.T) {
		sp := openTestSuper(t, srv, dir)
		if sp.finalizeHandoff(h) != nil {
			t.Fatal("finalized an orphaned turn")
		}
		h.marker.ID = "new"
		if err := sp.armHandoff(h); err != nil {
			t.Fatal(err)
		}
		bad := *h
		bad.marker.PreHandoffHash = "foreign"
		if sp.finalizeHandoff(&bad) != nil {
			t.Fatal("finalized different preimage")
		}
		if ticket = sp.finalizeHandoff(h); ticket == nil {
			t.Fatal("missing ticket")
		}
	})
	sp := openTestSuper(t, srv, dir)
	w := Worker{Kind: "codex", Session: "new", HandleID: "two"}
	if sp.takeHandoff(ticket, w) != "" || sp.finalizeHandoff(h) != nil {
		t.Fatal("replayed after restart")
	}
	for _, tc := range []Worker{{Kind: "codex", Session: "old", HandleID: "two"}, {Kind: "agy", Session: "new", HandleID: "two"}, {Kind: "codex", Machine: "win", Session: "new", HandleID: "two"}, w} {
		if err := sp.armHandoff(h); err != nil {
			t.Fatal(err)
		}
		m := sp.finalizeHandoff(h)
		if got := sp.takeHandoff(m, tc); (got != "") != (tc.Session == "new" && tc.Kind == "codex" && tc.Machine == "") || sp.takeHandoff(m, w) != "" {
			t.Fatalf("wrong recipient %s: %q", tc.Kind, got)
		}
	}
}

func TestHandoffQuietWindowAndHumanReservation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		used  int
		delay time.Duration
	}{{61000, 5 * time.Minute}, {70000, 2 * time.Minute}} {
		t.Run(fmt.Sprint(tc.used), func(t *testing.T) {
			now := time.Now()
			f, sends := setupHandoverTestEnv(t, ctxUsage{Used: tc.used, Window: 100000}, now)
			sp := f.sp
			sp.nowFn = func() time.Time { return now }
			live := map[string]liveAgent{routerName: sp.routerEngine.liveView()}
			check := func() { sp.checkHandover(t.Context(), live, false) }
			check()
			now = now.Add(tc.delay - time.Second)
			check()
			if *sends != 0 {
				t.Fatal("premature rotation")
			}
			now = now.Add(time.Second)
			h := &handover{marker: handoffRecord{Source: sp.routerEngine.ref()}, kind: "codex", machine: "win", silent: true, minIdle: tc.delay}
			sp.mu.Lock()
			if !sp.canStartHandoverLocked(h) {
				sp.mu.Unlock()
				t.Fatal("quiet interval not recognized")
			}
			msg := sp.ingestLocked("chat", mainThread, "you", "wait", "", routerName, "")
			sp.mu.Unlock()
			if err := sp.sendRouterTurn(t.Context(), handoffPrompt, nil, false, h); err != errRouterEngineBusy || *sends != 0 || sp.handingOver() {
				t.Fatal("lost human race", err)
			}
			msg.Status = "delivered"
			check()
			now = now.Add(tc.delay)
			check()
			if *sends != 1 || !sp.handover.silent {
				t.Fatal("no quiet handover")
			}
		})
	}
}
