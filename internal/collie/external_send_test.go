package collie

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestCodexRPCCleansUpPendingCall(t *testing.T) {
	for _, mode := range []string{"write failure", "cancel after write"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.CloseNow()
				if _, _, err := ws.Read(ctx); err == nil {
					cancel()
				}
			}))
			defer s.Close()
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			if mode == "write failure" {
				ws.CloseNow()
			}
			other := make(chan codexReply, 1)
			c := &codexRPC{ctx: ctx, ws: ws, pending: map[int64]chan codexReply{0: other}}
			err = c.call("test", nil, nil)
			if err == nil || (mode == "cancel after write" && !errors.Is(err, context.Canceled)) {
				t.Fatalf("call error: %v", err)
			}
			if len(c.pending) != 1 || c.pending[0] != other {
				t.Fatalf("pending calls after %v: %v", err, c.pending)
			}
		})
	}
}
