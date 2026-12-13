package collie

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestStreamDialerRespectsContextDeadlineAndCancel(t *testing.T) {
	t.Parallel()

	t.Run("pre-cancelled context does not open stream", func(t *testing.T) {
		opened := false
		dial := streamDialer(func() (net.Conn, error) {
			opened = true
			c1, _ := net.Pipe()
			return c1, nil
		}, "http")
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
		dial := streamDialer(func() (net.Conn, error) { return c1, nil }, "http")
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
			_, _ = c2.Write([]byte("http\n"))
		}()
		got, err := readLineDeadline(c1, time.Second)
		if err != nil || got != "http" {
			t.Fatalf("readLineDeadline = (%q, %v), want (http, nil)", got, err)
		}
	})

	t.Run("nodeSession https honors cancelled context via tls.Dialer", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := nodeSession(ctx, nodeConfig{Hub: "https://127.0.0.1:1", Token: "t"}, "n", "h", "", "", http.NotFoundHandler())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("nodeSession err = %v, want context.Canceled", err)
		}
	})
}
