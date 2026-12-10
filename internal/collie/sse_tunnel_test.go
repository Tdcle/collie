package collie

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSSEBroadcasterSingleSamplerSharesAgentList(t *testing.T) {
	t.Parallel()

	s, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
		{name: "collie", paneID: "w1:p1", wsID: "w1", kind: "codex", status: "idle"},
		{name: "wk1", paneID: "w1:p2", wsID: "w1", kind: "claude", status: "working"},
	})
	s.sseTick = 5 * time.Second // keep test deterministic: 1 initial sample + 1 super-triggered sample

	var agentListCalls atomic.Int32
	origDial := s.herdr.local.conn.dial
	s.herdr.local.conn = &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
		c, srv := net.Pipe()
		go func() {
			defer srv.Close()
			br := bufio.NewReader(srv)
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			if strings.Contains(string(line), `"method":"agent.list"`) {
				agentListCalls.Add(1)
			}
			// Replay the line into mock.serveConn via a pipe.
			p1, p2 := net.Pipe()
			go mock.serveConn(p2)
			defer p1.Close()
			_, _ = p1.Write(line)
			go func() {
				buf := make([]byte, 4096)
				for {
					n, err := br.Read(buf)
					if n > 0 {
						_, _ = p1.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}()
			buf := make([]byte, 4096)
			for {
				n, err := p1.Read(buf)
				if n > 0 {
					_, _ = srv.Write(buf[:n])
				}
				if err != nil {
					return
				}
			}
		}()
		return c, nil
	}}
	_ = origDial

	ts := httptest.NewServer(http.HandlerFunc(s.streamState))
	defer ts.Close()

	const numClients = 3
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type clientEv struct {
		gotSuper atomic.Int32
		gotState atomic.Int32
	}
	clients := make([]*clientEv, numClients)
	var wg sync.WaitGroup
	readyCh := make(chan struct{}, numClients)

	for i := 0; i < numClients; i++ {
		clients[i] = &clientEv{}
		ce := clients[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL, nil)
			resp, err := ts.Client().Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			sc := bufio.NewScanner(resp.Body)
			signaled := false
			for sc.Scan() {
				line := sc.Text()
				if line == "event: super" {
					ce.gotSuper.Add(1)
				} else if line == "event: state" {
					ce.gotState.Add(1)
				}
				if !signaled && ce.gotSuper.Load() >= 1 && ce.gotState.Load() >= 1 {
					signaled = true
					readyCh <- struct{}{}
				}
			}
		}()
	}

	// Wait for all 3 clients to receive initial super + state frames.
	for i := 0; i < numClients; i++ {
		select {
		case <-readyCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for client %d initial SSE frames", i)
		}
	}

	if got := s.activeSSE.Load(); got != numClients {
		t.Fatalf("active SSE connections = %d, want %d", got, numClients)
	}

	// Single sampler should have executed agent.list once (at most 2 if a race on first tick),
	// never 2*numClients = 6.
	if calls := agentListCalls.Load(); calls > 2 {
		t.Fatalf("agent.list called %d times for %d concurrent SSE clients; want single shared sampler (<=2)", calls, numClients)
	}

	// Trigger a super state change; all 3 clients should receive a second super event.
	sp.mu.Lock()
	sp.addEntryLocked("collie", mainThread, "broadcast-update", "", "")
	sp.mu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		allUpdated := true
		for _, ce := range clients {
			if ce.gotSuper.Load() < 2 {
				allUpdated = false
				break
			}
		}
		if allUpdated {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for i, ce := range clients {
		if ce.gotSuper.Load() < 2 {
			t.Fatalf("client %d did not receive broadcast super update (count=%d)", i, ce.gotSuper.Load())
		}
	}

	// Disconnect all clients and verify broadcaster stops cleanly.
	cancel()
	wg.Wait()

	hub := s.stateHub()
	stopDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(stopDeadline) {
		hub.mu.Lock()
		running := hub.running
		hub.mu.Unlock()
		if !running && s.activeSSE.Load() == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("stateBroadcaster stayed running after all SSE clients disconnected")
}

func TestStreamDialerRespectsContextDeadlineAndCancel(t *testing.T) {
	t.Parallel()

	t.Run("pre-cancelled context does not open stream", func(t *testing.T) {
		opened := false
		dial := streamDialer(func() (net.Conn, error) {
			opened = true
			c1, _ := net.Pipe()
			return c1, nil
		}, "herdr")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := dial(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if opened {
			t.Fatal("open() should not be called when ctx is already cancelled")
		}
	})

	t.Run("blocked write honors ctx deadline", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()
		dial := streamDialer(func() (net.Conn, error) { return c1, nil }, "herdr")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := dial(ctx)
		if err == nil {
			t.Fatal("expected deadline error on blocked write")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("blocked write took %s, expected ~60ms", elapsed)
		}
	})

	t.Run("blocked write honors ctx cancel", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()
		dial := streamDialer(func() (net.Conn, error) { return c1, nil }, "http")
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(40 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		_, err := dial(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("cancel took %s, expected ~40ms", elapsed)
		}
	})
}

func TestReadLineDeadlineAndNodeSessionCancel(t *testing.T) {
	t.Parallel()

	t.Run("readLineDeadline times out on silent peer", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		start := time.Now()
		_, err := readLineDeadline(c1, 60*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error from readLineDeadline")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("readLineDeadline took %s, expected ~60ms", elapsed)
		}
	})

	t.Run("readLineDeadline reads valid header", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()
		go func() {
			_, _ = c2.Write([]byte("herdr\n"))
		}()
		got, err := readLineDeadline(c1, time.Second)
		if err != nil || got != "herdr" {
			t.Fatalf("readLineDeadline = (%q, %v), want (herdr, nil)", got, err)
		}
	})

	t.Run("nodeSession https honors cancelled context via tls.Dialer", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := nodeSession(ctx, nodeConfig{Hub: "https://127.0.0.1:1", Token: "t"}, "n", "h", "", "", "", http.NotFoundHandler())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("nodeSession err = %v, want context.Canceled", err)
		}
	})
}
