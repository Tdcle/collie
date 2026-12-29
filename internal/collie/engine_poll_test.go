package collie

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSlowMachineIsolation(t *testing.T) {
	t.Parallel()
	for _, count := range []int{1, 4, 16} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			hub, sp := newTestServerEnv(t)
			var active atomic.Int32
			blocked := make(chan struct{}, 2)
			slow := &nodeHTTPTransport{handler: http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				if active.Add(1) > pollsPerMachine {
					t.Error("machine cap")
				}
				defer active.Add(-1)
				select {
				case blocked <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				http.Error(out, "cancelled", 503)
			})}
			hub.fleet.attach(&Machine{ID: "slow", Online: true, client: &http.Client{Transport: slow}})
			for i := range 4 {
				name := fmt.Sprintf("a%d", i)
				sp.st.Workers[name] = &Worker{Name: name, Machine: "slow", HandleID: name, Epoch: 1, Driver: appDriver}
			}
			got := make(chan string, 128)
			fast := &nodeHTTPTransport{handler: http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				if r.URL.Path != enginePath+"batch" {
					t.Error(r.URL.Path)
				}
				name := r.URL.Query().Get("worker")
				got <- name
				writeJSON(out, 200, engineBatch{Snapshot: SessionSnapshot{SessionRef: SessionRef{name, name, 1, "test"}}})
			})}
			hub.fleet.attach(&Machine{ID: "win", Online: true, EngineCaps: []string{batchCap}, client: &http.Client{Transport: fast}})
			for i := range count {
				name := fmt.Sprintf("b%d", i)
				sp.st.Workers[name] = &Worker{Name: name, Machine: "win", HandleID: name, Epoch: 1, Session: "test", Driver: appDriver}
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			wake := make(chan struct{}, 1)
			sp.engineWake = wake
			start := time.Now()
			go func() { defer close(done); sp.runEnginePolls(ctx, wake) }()
			defer func() { cancel(); <-done }()
			seen := map[string]bool{}
			deadline := time.After(3 * time.Second)
			for len(seen) < count {
				select {
				case name := <-got:
					seen[name] = true
				case <-deadline:
					t.Fatal("starvation", seen)
				}
			}
			select {
			case <-blocked:
			case <-deadline:
				t.Fatal("no slow request")
			}
			t.Log("all healthy handles polled in", time.Since(start))
		})
	}
}
func TestBridgeDisconnect100(t *testing.T) {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	pair := func() (net.Conn, net.Conn) {
		a, e := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
		if e != nil {
			t.Fatal(e)
		}
		b, e := ln.Accept()
		if e != nil {
			a.Close()
			t.Fatal(e)
		}
		return a, b
	}
	resources := func() (int, int) {
		sockets := 0
		entries, _ := os.ReadDir("/proc/self/fd")
		for _, entry := range entries {
			p, _ := os.Readlink("/proc/self/fd/" + entry.Name())
			if strings.HasPrefix(p, "socket:") {
				sockets++
			}
		}
		return sockets, runtime.NumGoroutine()
	}
	before, g := resources()
	for range 100 {
		a, b := pair()
		c, d := pair()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { bridgeNodeStream(ctx, b, c); close(done) }()
		d.SetReadDeadline(time.Now().Add(time.Second))
		if _, e := a.Write([]byte("ping")); e != nil {
			cancel()
			t.Fatal(e)
		}
		var buf [4]byte
		if _, e := io.ReadFull(d, buf[:]); e != nil {
			cancel()
			t.Fatal(e)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("bridge leaked")
		}
		a.Close()
		d.Close()
		if n := nodeRetryDelay(32 * time.Second); n > 30*time.Second || n < 22*time.Second {
			t.Fatal(n)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, n := resources()
		if f <= before && n <= g {
			t.Logf("socket FDs %d -> %d; goroutines %d -> %d", before, f, g, n)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after cancellation sockets %d -> %d, goroutines %d -> %d", before, f, g, n)
		}
		time.Sleep(10 * time.Millisecond)
	}

}

func TestBatchBoundsAndCursor(t *testing.T) {
	t.Parallel()
	h := &EngineHandle{driver: newSnapshotDriver{}, latest: 3, done: make(chan struct{})}
	event := json.RawMessage(`"` + strings.Repeat("x", batchBytes/2) + `"`)
	for i := range 3 {
		h.ring = append(h.ring, EngineRecord{Cursor: uint64(i + 1), Event: event})
	}
	close(h.done)
	for i := range 3 {
		b, err := h.batch(t.Context(), url.Values{"after": {fmt.Sprint(i)}})
		raw, e := json.Marshal(b)
		if err != nil || e != nil || len(raw) > batchBytes || len(b.Page.Records) != 1 || b.Page.NextCursor != uint64(i+1) || b.More != (i < 2) || b.Page.Done != (i == 2) {
			t.Fatal(i, len(raw), err, e)
		}
	}
}

type newSnapshotDriver struct{ EngineDriver }

func (newSnapshotDriver) Snapshot(context.Context) (SessionSnapshot, error) {
	return SessionSnapshot{}, nil
}
