package collie

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"
)

type localUIRoundTripFunc func(*http.Request) (*http.Response, error)

func (f localUIRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLocalUITransientReadRetry(t *testing.T) {
	for _, tc := range []struct {
		method  string
		failure error
		want    int
	}{
		{"GET", io.ErrUnexpectedEOF, 2}, {"HEAD", syscall.ECONNRESET, 2}, {"POST", io.EOF, 1}, {"PUT", syscall.EPIPE, 1}, {"GET", context.DeadlineExceeded, 1},
	} {
		calls := 0
		tr := localUITransport{base: localUIRoundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return nil, tc.failure
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})}
		r := httptest.NewRequest(tc.method, "/api/session", nil)
		_, err := tr.RoundTrip(r)
		if calls != tc.want || (err == nil) != (tc.want == 2) {
			t.Errorf("%v calls=%d err=%v", tc, calls, err)
		}
	}
	if !localUIRefused(syscall.ECONNREFUSED) || !localUIRefused(syscall.Errno(10061)) || localUIRefused(io.EOF) {
		t.Fatal("dial error classification")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if waitLocalUIRetry(ctx, time.Now(), 0, false) || waitLocalUIRetry(t.Context(), time.Now().Add(-3*time.Second), 0, false) || waitLocalUIRetry(t.Context(), time.Now(), 5, false) {
		t.Fatal("retry must honor cancellation, elapsed budget and attempts")
	}
}

func TestLocalUIErrorSanitized(t *testing.T) {
	for _, path := range []string{"/api/session", "/"} {
		w := httptest.NewRecorder()
		localUIProxyError(w, httptest.NewRequest("GET", path, nil), errors.New("dial tcp private-host:1234"))
		if w.Code != 502 || strings.Contains(w.Body.String(), "private-host") || (path != "/" && !strings.Contains(w.Body.String(), "hub_unreachable")) {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestLocalUIDialRetryBeforePost(t *testing.T) {
	calls := 0
	base := hubDirectTransport().Clone()
	base.DialContext = func(context.Context, string, string) (net.Conn, error) {
		calls++
		if calls == 1 {
			return nil, syscall.ECONNREFUSED
		}
		return nil, io.EOF
	}
	tr := newLocalUITransport(base)
	// Call the wrapped dialer directly so no actual listener, ephemeral port,
	// platform-specific TCP refusal timeout or concurrent Happy Eyeballs is needed.
	_, err := tr.base.(*http.Transport).DialContext(t.Context(), "tcp", "localhost:1234")
	if !errors.Is(err, io.EOF) || calls != 2 {
		t.Fatalf("dial attempts=%d err=%v", calls, err)
	}
}
