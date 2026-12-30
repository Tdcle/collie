package collie

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIGzipMiddleware(t *testing.T) {
	t.Parallel()
	largePayload := strings.Repeat(`{"msg":"collie-gzip-payload-check","n":42},`, 60)
	largeJSON := "[" + strings.TrimSuffix(largePayload, ",") + "]"
	smallJSON := `{"ok":true,"n":1}`
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, bytes.Repeat([]byte{0x00, 0x01, 0x02}, 600)...)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/large", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"large-v1"`)
		_, _ = io.WriteString(w, largeJSON)
	})
	mux.HandleFunc("GET /api/small", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"small-v1"`)
		_, _ = io.WriteString(w, smallJSON)
	})
	mux.HandleFunc("GET /api/direct304", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"d304"`)
		w.WriteHeader(http.StatusNotModified)
	})
	mux.HandleFunc("GET /api/png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	})
	mux.HandleFunc("GET /api/bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("A"), 2048))
	})
	mux.HandleFunc("GET /api/attach", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Disposition", `attachment; filename="a.txt"`)
		_, _ = io.WriteString(w, strings.Repeat("hello ", 400))
	})
	mux.HandleFunc("GET /api/precompressed", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "br")
		_, _ = io.WriteString(w, largeJSON)
	})
	mux.HandleFunc("OPTIONS /api/large", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/node/connect", func(w http.ResponseWriter, r *http.Request) {
		_, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijacker", 500)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	h := apiGzip(mux)

	do := func(method, path, accept, inm string, extra func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		if extra != nil {
			extra(req)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Large JSON with Accept-Encoding: gzip -> compressed, weak ETag, Vary: Accept-Encoding.
	rec := do("GET", "/api/large", "gzip", "", nil)
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Vary") != "Accept-Encoding" || rec.Header().Get("ETag") != `W/"large-v1"` {
		t.Fatalf("large gzip resp: code=%d headers=%v", rec.Code, rec.Header())
	}
	if rec.Body.Len()*3 >= len(largeJSON) {
		t.Fatalf("expected strong gzip ratio, raw=%d gz=%d", len(largeJSON), rec.Body.Len())
	}
	gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decoded, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || string(decoded) != largeJSON {
		t.Fatalf("gunzip mismatch: err=%v len=%d", err, len(decoded))
	}

	// 2. Weak & strong If-None-Match on >=1KB returns 304 without Content-Encoding or body.
	for _, inm := range []string{`W/"large-v1"`, `"large-v1"`, `"other", W/"large-v1"`} {
		r304 := do("GET", "/api/large", "gzip", inm, nil)
		if r304.Code != http.StatusNotModified || r304.Body.Len() != 0 || r304.Header().Get("Content-Encoding") != "" || r304.Header().Get("ETag") != `W/"large-v1"` {
			t.Fatalf("INM %q: code=%d body=%d headers=%v", inm, r304.Code, r304.Body.Len(), r304.Header())
		}
	}

	// 3. Direct handler 304 with weak If-None-Match weakens returned strong ETag.
	d304 := do("GET", "/api/direct304", "gzip", `W/"d304"`, nil)
	if d304.Code != http.StatusNotModified || d304.Header().Get("ETag") != `W/"d304"` || d304.Header().Get("Content-Encoding") != "" {
		t.Fatalf("direct304: code=%d headers=%v", d304.Code, d304.Header())
	}

	// 4. Small JSON (<1KB) stays uncompressed with strong ETag; 304 still works.
	small := do("GET", "/api/small", "gzip", "", nil)
	if small.Code != 200 || small.Header().Get("Content-Encoding") != "" || small.Header().Get("Vary") != "Accept-Encoding" || small.Header().Get("ETag") != `"small-v1"` || small.Body.String() != smallJSON {
		t.Fatalf("small: code=%d body=%q headers=%v", small.Code, small.Body.String(), small.Header())
	}
	if s304 := do("GET", "/api/small", "gzip", `"small-v1"`, nil); s304.Code != http.StatusNotModified || s304.Body.Len() != 0 {
		t.Fatalf("small 304: code=%d body=%d", s304.Code, s304.Body.Len())
	}

	// 5. Large JSON without gzip stays uncompressed.
	plain := do("GET", "/api/large", "identity", "", nil)
	if plain.Code != 200 || plain.Header().Get("Content-Encoding") != "" || plain.Header().Get("Vary") != "Accept-Encoding" || plain.Body.String() != largeJSON {
		t.Fatalf("plain large: code=%d headers=%v", plain.Code, plain.Header())
	}

	// 6. Skip binary, attachment, precompressed, Range, Upgrade, OPTIONS.
	for _, tc := range []struct {
		name, method, path string
		extra              func(*http.Request)
	}{
		{"png", "GET", "/api/png", nil},
		{"bin", "GET", "/api/bin", nil},
		{"attachment", "GET", "/api/attach", nil},
		{"precompressed", "GET", "/api/precompressed", nil},
		{"range", "GET", "/api/large", func(r *http.Request) { r.Header.Set("Range", "bytes=0-100") }},
		{"upgrade", "GET", "/api/large", func(r *http.Request) { r.Header.Set("Upgrade", "websocket") }},
		{"options", "OPTIONS", "/api/large", nil},
	} {
		resp := do(tc.method, tc.path, "gzip", "", tc.extra)
		if ce := resp.Header().Get("Content-Encoding"); ce == "gzip" {
			t.Fatalf("%s unexpectedly gzip-encoded: headers=%v", tc.name, resp.Header())
		}
	}

	// 7. /api/node/connect must bypass gzip wrapper to preserve http.Hijacker.
	req := httptest.NewRequest("GET", "/api/node/connect", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Vary") != "" {
		t.Fatalf("/api/node/connect should bypass apiGzip completely, headers=%v", rec.Header())
	}
}

func TestSSEStreamingGzipFlushAndRatio(t *testing.T) {
	t.Parallel()
	frame1Ready := make(chan struct{})
	sendFrame2 := make(chan struct{})
	closeStream := make(chan struct{})

	bigFrame1, _ := json.Marshal(map[string]any{
		"kind": "snapshot",
		"rows": strings.Repeat("worker-status-active-panel-entry-", 11000),
	})
	bigFrame2, _ := json.Marshal(map[string]any{
		"kind":  "patch",
		"delta": strings.Repeat("streaming-message-delta-chunk-", 5000),
	})

	h := apiGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse, ok := newSSERequest(w, r)
		if !ok {
			return
		}
		defer sse.Close()
		if err := sse.send("super", bigFrame1); err != nil {
			return
		}
		close(frame1Ready)
		<-sendFrame2
		if err := sse.send("patch", bigFrame2); err != nil {
			return
		}
		<-closeStream
	}))

	ts := httptest.NewServer(h)
	defer ts.Close()
	defer close(closeStream)

	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") ||
		resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("unexpected SSE headers: status=%d headers=%v", resp.StatusCode, resp.Header)
	}

	type countReader struct {
		r io.Reader
		n int64
	}
	cr := &countReader{r: resp.Body}
	counting := io.TeeReader(resp.Body, writerFunc(func(p []byte) (int, error) {
		cr.n += int64(len(p))
		return len(p), nil
	}))
	gr, err := gzip.NewReader(counting)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gr.Close()
	br := bufio.NewReader(gr)

	readEvent := func() (event, data string) {
		t.Helper()
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("ReadString: %v", err)
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				return event, data
			}
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				event = v
			} else if v, ok := strings.CutPrefix(line, "data: "); ok {
				data = v
			}
		}
	}

	<-frame1Ready
	ev1, d1 := readEvent()
	if ev1 != "super" || d1 != string(bigFrame1) {
		t.Fatalf("frame1 mismatch: ev=%q len=%d want=%d", ev1, len(d1), len(bigFrame1))
	}
	frame1Wire := cr.n
	if frame1Wire >= int64(len(bigFrame1))*3/10 {
		t.Fatalf("expected >70%% compression on frame1: raw=%d wire=%d", len(bigFrame1), frame1Wire)
	}

	close(sendFrame2)
	ev2, d2 := readEvent()
	if ev2 != "patch" || d2 != string(bigFrame2) {
		t.Fatalf("frame2 mismatch: ev=%q len=%d want=%d", ev2, len(d2), len(bigFrame2))
	}
	frame2Wire := cr.n - frame1Wire
	if frame2Wire >= int64(len(bigFrame2))*3/10 {
		t.Fatalf("expected >70%% compression on frame2: raw=%d wire=%d", len(bigFrame2), frame2Wire)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
