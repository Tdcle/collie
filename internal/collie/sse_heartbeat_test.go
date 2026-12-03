package collie

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSSEWriterCommentEmitsNamedPing(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sse, ok := newSSE(rec)
	if !ok || sse == nil {
		t.Fatalf("expected non-nil sseWriter")
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if buf := rec.Header().Get("X-Accel-Buffering"); buf != "no" {
		t.Fatalf("unexpected X-Accel-Buffering: %q", buf)
	}

	sse.comment()
	got := rec.Body.String()
	const wantPing = "event: ping\ndata: {}\n\n"
	if got != wantPing {
		t.Fatalf("sseWriter.comment() = %q, want %q", got, wantPing)
	}
	if strings.HasPrefix(got, ":") {
		t.Fatalf("sseWriter.comment() must not emit legacy comment ping: %q", got)
	}

	if err := sse.send("super", []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("sseWriter.send after comment failed: %v", err)
	}
	if !strings.HasSuffix(rec.Body.String(), "event: super\ndata: {\"ok\":true}\n\n") {
		t.Fatalf("unexpected stream body after send: %q", rec.Body.String())
	}
}
