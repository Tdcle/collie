package collie

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type parsedSSEFrame struct {
	ID    string
	Event string
	Data  string
}

func readNextSSEFrame(t *testing.T, br *bufio.Reader, timeout time.Duration) parsedSSEFrame {
	t.Helper()
	type result struct {
		frame parsedSSEFrame
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		var f parsedSSEFrame
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				ch <- result{err: err}
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" {
				if f.Event != "" || f.Data != "" || f.ID != "" {
					ch <- result{frame: f}
					return
				}
				continue
			}
			if v, ok := strings.CutPrefix(trimmed, "id: "); ok {
				f.ID = v
			} else if v, ok := strings.CutPrefix(trimmed, "event: "); ok {
				f.Event = v
			} else if v, ok := strings.CutPrefix(trimmed, "data: "); ok {
				if f.Data != "" {
					f.Data += "\n"
				}
				f.Data += v
			}
		}
	}()
	select {
	case out := <-ch:
		if out.err != nil {
			t.Fatalf("read SSE frame: %v", out.err)
		}
		return out.frame
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for SSE frame after %s", timeout)
		return parsedSSEFrame{}
	}
}

func TestSelectSSEFrameOrResync(t *testing.T) {
	t.Parallel()

	if defaultSSEMaxFrameBytes != 512<<10 {
		t.Fatalf("defaultSSEMaxFrameBytes = %d, want %d", defaultSSEMaxFrameBytes, 512<<10)
	}

	small := []byte(`{"ok":true}`)
	ev, data, down := selectSSEFrameOrResync("super", `"etag-1"`, small, 1024)
	if down || ev != "super" || string(data) != string(small) {
		t.Fatalf("small frame downgraded unexpectedly: ev=%q down=%v data=%s", ev, down, data)
	}

	big := []byte(`{"entries":"` + strings.Repeat("x", 2048) + `"}`)
	ev, data, down = selectSSEFrameOrResync("super", `"etag-big"`, big, 512)
	if !down || ev != "resync" {
		t.Fatalf("oversize frame should downgrade to resync: ev=%q down=%v", ev, down)
	}
	var sig sseResyncSignal
	if err := json.Unmarshal(data, &sig); err != nil {
		t.Fatalf("unmarshal resync signal: %v raw=%s", err, data)
	}
	if sig.Event != "super" || sig.Reason != "frame_too_large" || sig.Bytes != len(big) || sig.Limit != 512 || sig.ETag != `"etag-big"` {
		t.Fatalf("unexpected resync signal: %+v", sig)
	}
	if sseFrameWireLen(`"etag-big"`, ev, data) > 512 {
		t.Fatalf("resync frame itself exceeded limit: %d > 512", sseFrameWireLen(`"etag-big"`, ev, data))
	}

	// Exactly at the limit must NOT downgrade; 1 byte over MUST downgrade.
	exactLimit := sseFrameWireLen(`"e"`, "state", small)
	if ev, _, down := selectSSEFrameOrResync("state", `"e"`, small, exactLimit); down || ev != "state" {
		t.Fatalf("frame exactly at limit downgraded: ev=%q down=%v", ev, down)
	}
	if ev, _, down := selectSSEFrameOrResync("state", `"e"`, small, exactLimit-1); !down || ev != "resync" {
		t.Fatalf("frame 1 byte over limit did not downgrade: ev=%q down=%v", ev, down)
	}
}

func TestSSEOversizeEventsAndSuperEventsDowngradeAndRecover(t *testing.T) {
	t.Parallel()

	f := newRuntimeFixture(t)
	f.hub.sseTick = 20 * time.Millisecond
	f.hub.sseMaxFrameBytes = 320
	bc := f.hub.stateHub()

	f.sp.mu.Lock()
	f.sp.addEntryLocked("collie", mainThread, strings.Repeat("oversize-payload-", 40), "", "")
	f.sp.mu.Unlock()

	ts := httptest.NewServer(f.hub.Routes())
	defer ts.Close()

	doAuthGet := func(path, inm string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer fixture")
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. /api/events must downgrade both oversized super and state frames to event: resync.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	evReq.Header.Set("Authorization", "Bearer fixture")
	evResp, err := ts.Client().Do(evReq)
	if err != nil {
		t.Fatal(err)
	}
	defer evResp.Body.Close()

	br := bufio.NewReader(evResp.Body)
	var gotSuper, gotState sseResyncSignal
	var gotSuperID, gotStateID string
	for tries := 0; tries < 12 && (gotSuper.Event == "" || gotState.Event == ""); tries++ {
		frame := readNextSSEFrame(t, br, 3*time.Second)
		if frame.Event == "ping" {
			continue
		}
		if frame.Event == "super" || frame.Event == "state" {
			t.Fatalf("oversized %s frame (%d bytes) leaked directly over /api/events", frame.Event, len(frame.Data))
		}
		if frame.Event == "resync" {
			var sig sseResyncSignal
			if err := json.Unmarshal([]byte(frame.Data), &sig); err != nil {
				t.Fatalf("decode resync: %v raw=%s", err, frame.Data)
			}
			switch sig.Event {
			case "super":
				gotSuper, gotSuperID = sig, frame.ID
			case "state":
				gotState, gotStateID = sig, frame.ID
			}
		}
	}
	if gotSuper.Event != "super" || gotSuper.Reason != "frame_too_large" || gotSuper.Bytes <= 320 || gotSuper.Limit != 320 || gotSuper.ETag == "" || gotSuperID != gotSuper.ETag {
		t.Fatalf("unexpected super resync: sig=%+v id=%q", gotSuper, gotSuperID)
	}
	if gotState.Event != "state" || gotState.Reason != "frame_too_large" || gotState.Bytes <= 320 || gotState.Limit != 320 || gotState.ETag == "" || gotStateID != gotState.ETag {
		t.Fatalf("unexpected state resync: sig=%+v id=%q", gotState, gotStateID)
	}
	if bc.sseResyncs.Load() < 2 {
		t.Fatalf("expected sseResyncs >= 2, got %d", bc.sseResyncs.Load())
	}

	// 2. REST recovery works for both /api/super and /api/state with ETag/304.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/super", "oversize-payload-"},
		{"/api/state", `"ok":true`},
	} {
		r1 := doAuthGet(tc.path, "")
		b1, _ := io.ReadAll(r1.Body)
		r1.Body.Close()
		etag := r1.Header.Get("ETag")
		if r1.StatusCode != http.StatusOK || etag == "" || !strings.Contains(string(b1), tc.want) {
			t.Fatalf("GET %s = %d etag=%q body=%s", tc.path, r1.StatusCode, etag, string(b1))
		}
		r304 := doAuthGet(tc.path, etag)
		b304, _ := io.ReadAll(r304.Body)
		r304.Body.Close()
		if r304.StatusCode != http.StatusNotModified || len(b304) != 0 {
			t.Fatalf("GET %s If-None-Match %q = %d len=%d", tc.path, etag, r304.StatusCode, len(b304))
		}
	}

	// 3. Raising the frame limit resumes full SSE super snapshots without any delta/unchanged fields.
	bc.setMaxFrameBytes(1 << 20)
	f.sp.mu.Lock()
	f.sp.addEntryLocked("collie", mainThread, "after-resync-small", "", "")
	f.sp.mu.Unlock()

	var recovered parsedSSEFrame
	for tries := 0; tries < 12; tries++ {
		frame := readNextSSEFrame(t, br, 3*time.Second)
		if frame.Event == "super" {
			recovered = frame
			break
		}
	}
	if recovered.Event != "super" {
		t.Fatalf("expected normal super frame after limit recovery")
	}
	if strings.Contains(recovered.Data, "entries_unchanged") {
		t.Fatalf("unexpected delta field in full snapshot SSE frame: %s", recovered.Data)
	}
	if !strings.Contains(recovered.Data, "after-resync-small") {
		t.Fatalf("recovered super frame missing new entry: %s", recovered.Data)
	}
	cancel()

	// 4. /api/super/events also downgrades oversized super payloads cleanly.
	bc.setMaxFrameBytes(256)
	seCtx, seCancel := context.WithCancel(context.Background())
	defer seCancel()
	seReq, err := http.NewRequestWithContext(seCtx, http.MethodGet, ts.URL+"/api/super/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	seReq.Header.Set("Authorization", "Bearer fixture")
	seResp, err := ts.Client().Do(seReq)
	if err != nil {
		t.Fatal(err)
	}
	defer seResp.Body.Close()

	seFrame := readNextSSEFrame(t, bufio.NewReader(seResp.Body), 3*time.Second)
	if seFrame.Event != "resync" {
		t.Fatalf("/api/super/events got event=%q, want resync", seFrame.Event)
	}
	var seSig sseResyncSignal
	if err := json.Unmarshal([]byte(seFrame.Data), &seSig); err != nil {
		t.Fatalf("decode /api/super/events resync: %v", err)
	}
	if seSig.Event != "super" || seSig.Reason != "frame_too_large" || seSig.Limit != 256 || seSig.ETag == "" || seFrame.ID != seSig.ETag {
		t.Fatalf("unexpected /api/super/events resync: sig=%+v id=%q", seSig, seFrame.ID)
	}
}

func TestSSEOversizeConcurrentClientsRace(t *testing.T) {
	t.Parallel()

	f := newRuntimeFixture(t)
	f.hub.sseTick = 20 * time.Millisecond
	f.hub.sseMaxFrameBytes = 256

	f.sp.mu.Lock()
	f.sp.addEntryLocked("collie", mainThread, strings.Repeat("race-frame-", 50), "", "")
	f.sp.mu.Unlock()

	ts := httptest.NewServer(f.hub.Routes())
	defer ts.Close()

	const clients = 6
	var wg sync.WaitGroup
	wg.Add(clients)
	for i := range clients {
		endpoint := "/api/events"
		if i%2 == 1 {
			endpoint = "/api/super/events"
		}
		go func(ep string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+ep, nil)
			if err != nil {
				t.Errorf("new req: %v", err)
				return
			}
			req.Header.Set("Authorization", "Bearer fixture")
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Errorf("GET %s: %v", ep, err)
				return
			}
			defer resp.Body.Close()
			br := bufio.NewReader(resp.Body)
			for range 8 {
				frame := readNextSSEFrame(t, br, 3*time.Second)
				if frame.Event == "ping" {
					continue
				}
				if frame.Event == "super" || frame.Event == "state" {
					t.Errorf("%s leaked oversized %s frame (%d B)", ep, frame.Event, len(frame.Data))
					return
				}
				if frame.Event == "resync" {
					var sig sseResyncSignal
					if err := json.Unmarshal([]byte(frame.Data), &sig); err != nil {
						t.Errorf("%s bad resync json: %v", ep, err)
						return
					}
					if sig.Event == "super" && sig.Reason == "frame_too_large" && sig.Limit == 256 {
						return
					}
				}
			}
			t.Errorf("%s did not receive expected super resync frame", ep)
		}(endpoint)
	}
	wg.Wait()
}
