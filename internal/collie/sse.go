package collie

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

var sseGzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func acceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	preferGzip, _ := staticEncodings(strings.Join(r.Header.Values("Accept-Encoding"), ","))
	return preferGzip
}

func addVaryHeader(h http.Header, token string) {
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}

type sseWriter struct {
	w  http.ResponseWriter
	f  http.Flusher
	gz *gzip.Writer
}

func newSSE(w http.ResponseWriter) (*sseWriter, bool) {
	return newSSERequest(w, nil)
}

func newSSERequest(w http.ResponseWriter, r *http.Request) (*sseWriter, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	addVaryHeader(h, "Accept-Encoding")
	var gz *gzip.Writer
	if acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		h.Del("Content-Length")
		gz, _ = sseGzipPool.Get().(*gzip.Writer)
		if gz != nil {
			gz.Reset(w)
		} else {
			gz, _ = gzip.NewWriterLevel(w, gzip.BestSpeed)
		}
	}
	w.WriteHeader(http.StatusOK)
	if gz != nil {
		_ = gz.Flush()
	}
	f.Flush()
	return &sseWriter{w: w, f: f, gz: gz}, true
}

func (s *sseWriter) send(event string, data []byte) error {
	var out io.Writer = s.w
	if s.gz != nil {
		out = s.gz
	}
	if _, err := fmt.Fprintf(out, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	if s.gz != nil {
		if err := s.gz.Flush(); err != nil {
			return err
		}
	}
	s.f.Flush()
	return nil
}

func (s *sseWriter) comment() {
	var out io.Writer = s.w
	if s.gz != nil {
		out = s.gz
	}
	_, _ = fmt.Fprint(out, "event: ping\ndata: {}\n\n")
	if s.gz != nil {
		_ = s.gz.Flush()
	}
	s.f.Flush()
}

func (s *sseWriter) Close() {
	if s == nil || s.gz == nil {
		return
	}
	_ = s.gz.Close()
	sseGzipPool.Put(s.gz)
	s.gz = nil
}
