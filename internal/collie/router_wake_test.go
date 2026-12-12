package collie

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func waitingResult(t *testing.T) (*runtimeFixture, *Trigger) {
	t.Helper()
	f := newRuntimeFixture(t)
	id := f.spawn(t, "worker", "req")["attempt_id"].(string)
	f.report(t, id, "result", "verified conclusion")
	f.sp.mu.Lock()
	defer f.sp.mu.Unlock()
	if err := f.sp.projectOutboxLocked(); err != nil {
		t.Fatal(err)
	}
	for _, tr := range f.sp.st.Triggers {
		if tr.SourceAttemptID == id {
			return f, tr
		}
	}
	t.Fatal("no result")
	return nil, nil
}

func TestWakeTimeout45sAndRecovery(t *testing.T) {
	f, tr := waitingResult(t)
	f.sp.st.Settings.RouterModel = "pinned"
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := f.sp.waitCodexSession(context.Background(), "r:p1")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 45*time.Second {
			t.Fatal(err, time.Since(start))
		}
	})
	if len(f.router.prompts) != 0 || f.sp.st.Settings.RouterModel != "pinned" {
		t.Fatal("sent task or changed model")
	}
	now := time.Now()
	if _, err := f.sp.db.Exec("UPDATE task_outbox SET created_at=? WHERE outbox_id=?", now.UnixMilli(), tr.OutboxID); err != nil {
		t.Fatal(err)
	}
	if f.sp.wakeWait(now.Add(29*time.Second)).Message != "" || !strings.Contains(f.sp.wakeWait(now.Add(30*time.Second)).Message, "结果已到") || !strings.Contains(f.sp.wakeWait(now.Add(120*time.Second)).Message, "人工检查") {
		t.Fatal("thresholds")
	}
	if f.hub.superStateWithLive(nil).WakeWait.Count != 1 {
		t.Fatal("requires herdr")
	}
	f.sp.deliver(t.Context(), routerName, "r:p1", []*Trigger{tr, tr})
	f.sp.deliver(t.Context(), routerName, "r:p1", []*Trigger{tr})
	if len(f.router.prompts) != 1 || strings.Count(f.router.prompts[0].text, "verified conclusion") != 1 || f.sp.wakeWait(time.Now()) != nil {
		t.Fatal("duplicate or missing result")
	}
}

func TestWakeStalePaneRequiresSession(t *testing.T) {
	f, tr := waitingResult(t)
	f.router.promptErr["r:p1"] = &HerdrError{Code: "agent_not_found"}
	f.sp.tick(t.Context())
	if tr.Status != "queued" || f.sp.routerInvalidPane == "" || len(f.router.sentKeys) != 0 {
		t.Fatal("stale pane")
	}
	delete(f.router.promptErr, "r:p1")
	f.router.panes[0].paneID = "new-router:p2"
	f.sp.tick(t.Context())
	if len(f.router.prompts) != 0 {
		t.Fatal("sent before session ready")
	}
	f.router.panes[0].session = "native"
	f.sp.tick(t.Context())
	if tr.Status != "delivered" || len(f.router.prompts) != 1 || f.router.prompts[0].target != "new-router:p2" {
		t.Fatal(tr, f.router.prompts)
	}
}

func TestWakeLostCommitAndRestart(t *testing.T) {
	f, tr := waitingResult(t)
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.db.Exec(`CREATE TRIGGER drop_ack BEFORE UPDATE ON task_outbox WHEN NEW.event_kind='report_result' AND NEW.status='delivered' BEGIN SELECT RAISE(ABORT,'lost ack'); END`); err != nil {
		t.Fatal(err)
	}
	f.sp.deliver(t.Context(), routerName, "r:p1", []*Trigger{tr})
	if tr.Status != "unknown" || f.sp.wakeWait(time.Now()).Unknown != 1 {
		t.Fatal("false acknowledgement")
	}
	st, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	st.Settings.DreamAt = "off"
	f.sp.st = st
	f.sp.tick(t.Context())
	if len(f.router.prompts) != 1 || st.trigger(tr.ID).Status != "unknown" {
		t.Fatal("blind replay")
	}
}

func TestWakePolicyIgnoreIsNotDelivery(t *testing.T) {
	f, tr := waitingResult(t)
	if err := f.sp.recordWake([]*Trigger{tr}, "ignored"); err != nil {
		t.Fatal(err)
	}
	if len(f.sp.pendingWakes([]*Trigger{tr})) != 0 || tr.Status != "ignored" {
		t.Fatal("ignored policy")
	}
}

func TestHerdrFailureIdentityAndRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.sock")
	t.Cleanup(func() { herdrOutages.Delete(socketID(path)) })
	if herdrLaunchAllowed(t.Context(), path) || socketErrno(&net.OpError{Err: syscall.EACCES}) != int(syscall.EACCES) || strings.Contains(socketID(path), "private") {
		t.Fatal("unsafe launch or diagnostic")
	}
	if _, err := dialHerdr(t.Context(), path); err == nil {
		t.Fatal("unexpected connection")
	}
	if _, ok := herdrOutages.Load(socketID(path)); !ok {
		t.Fatal("no outage")
	}
	if runtime.GOOS == "windows" {
		t.Skip("herdr unix socket transport test is unix-only")
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	c, err := dialHerdr(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, ok := herdrOutages.Load(socketID(path)); ok {
		t.Fatal("outage not cleared")
	}
}
