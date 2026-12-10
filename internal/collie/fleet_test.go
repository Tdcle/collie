package collie

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
)

func TestPanesOnMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("remote failure returns error instead of empty slice even when hub is healthy", func(t *testing.T) {
		s, _, _ := newMockHerdrEnv(t, []mockHerdrPane{
			{paneID: "w1:p1", wsID: "w1", kind: "codex", status: "idle"},
		})
		dialErr := errors.New("win rpc timeout")
		s.herdr.attach(&Machine{
			ID:     "win",
			Online: true,
			conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				return nil, dialErr
			}},
		})

		panes, err := s.herdr.PanesOnMachine(ctx, "win")
		if err == nil {
			t.Fatalf("PanesOnMachine(win) err = nil (panes=%+v), want error", panes)
		}
		if len(panes) != 0 {
			t.Fatalf("PanesOnMachine(win) panes = %+v, want nil/empty on error", panes)
		}
	})

	t.Run("remote query targets only target machine without hub fan-out and suffixes IDs", func(t *testing.T) {
		var hubCalls atomic.Int32
		h := newHerdr("", "hub", "")
		h.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
			hubCalls.Add(1)
			return nil, errors.New("hub should not be called")
		}}
		node := &mockHerdrEnv{
			panes: []mockHerdrPane{
				{paneID: "w2:p1", wsID: "w2", kind: "codex", status: "working"},
			},
		}
		h.attach(&Machine{
			ID:     "win",
			Online: true,
			conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				client, server := net.Pipe()
				go node.serveConn(server)
				return client, nil
			}},
		})

		panes, err := h.PanesOnMachine(ctx, "win")
		if err != nil {
			t.Fatalf("PanesOnMachine(win) unexpected err: %v", err)
		}
		if hubCalls.Load() != 0 {
			t.Fatalf("hub dial calls = %d, want 0 (no fan-out)", hubCalls.Load())
		}
		if len(panes) != 1 || panes[0].ID != "w2:p1@win" || panes[0].WorkspaceID != "w2@win" {
			t.Fatalf("PanesOnMachine(win) = %+v, want suffixed w2:p1@win / w2@win", panes)
		}
	})

	t.Run("offline or unknown machine returns machine_offline error", func(t *testing.T) {
		h := newHerdr("", "hub", "")
		_, err := h.PanesOnMachine(ctx, "missing")
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "machine_offline" {
			t.Fatalf("PanesOnMachine(missing) err = %v, want HerdrError(machine_offline)", err)
		}
	})

	t.Run("local failure returns error even when remote is healthy", func(t *testing.T) {
		h := newHerdr("", "hub", "")
		h.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
			return nil, errors.New("local herdr down")
		}}
		node := &mockHerdrEnv{
			panes: []mockHerdrPane{
				{paneID: "w3:p1", wsID: "w3", kind: "claude", status: "idle"},
			},
		}
		h.attach(&Machine{
			ID:     "win",
			Online: true,
			conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				client, server := net.Pipe()
				go node.serveConn(server)
				return client, nil
			}},
		})

		panes, err := h.PanesOnMachine(ctx, "")
		if err == nil {
			t.Fatalf("PanesOnMachine(local) err = nil (panes=%+v), want error", panes)
		}
	})
}
