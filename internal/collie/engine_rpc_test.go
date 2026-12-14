package collie

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEngineEventWireFormat(t *testing.T) {
	h := EventHeader{TurnRef{SessionRef{"w", "h", 4, "thread"}, "turn"}, 3}
	for _, e := range []EngineEvent{
		Ready{EventHeader: h, RunInfo: RunInfo{Model: "m"}}, Delta{h, "item", "text"},
		ToolActivity{h, "item", "fileChange", "completed", json.RawMessage(`{"id":"item"}`)},
		InputRequest{h, InputDetails{json.RawMessage("0"), codexApproval, json.RawMessage("{}")}, "requested"},
		TurnCompleted{EventHeader: h, Usage: &Usage{}}, TurnCompleted{EventHeader: h},
		Fault{h, "fault", "message"},
	} {
		b, err := MarshalEngineEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		var envelope map[string]json.RawMessage
		if err = json.Unmarshal(b, &envelope); err != nil {
			t.Fatal(err)
		}
		if len(envelope) != 4 || string(envelope["schemaVersion"]) != "1" || bytes.Contains(envelope["payload"], []byte("sequence")) {
			t.Fatal(string(b))
		}
		decoded, err := UnmarshalEngineEvent(b)
		if err != nil || !reflect.DeepEqual(reflect.ValueOf(decoded).Elem().Interface(), e) {
			t.Fatal(decoded, err)
		}
		reencoded, err := MarshalEngineEvent(decoded)
		if err != nil || !bytes.Equal(b, reencoded) {
			t.Fatalf("pointer round trip: %s, %v", reencoded, err)
		}
	}
	for _, bad := range []string{
		`{"schemaVersion":2,"kind":"delta","header":{},"payload":{}}`,
		`{"schemaVersion":1,"kind":"unknown","header":{},"payload":{}}`,
		`{"schemaVersion":1,"kind":"fault","payload":{}}`,
		`{"schemaVersion":1,"kind":"inputRequest","header":{},"payload":{"nativeId":null}}`,
	} {
		if _, err := UnmarshalEngineEvent([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestEngineRPCWaiterCleanup(t *testing.T) {
	ctx := engineTestContext(t)
	in, peerOut := io.Pipe()
	peerIn, out := io.Pipe()
	defer in.Close()
	defer out.Close()
	defer peerIn.Close()
	defer peerOut.Close()
	r := newEngineRPC(out)
	r.start(in, func(rpcFrame) error { return nil })
	requests := bufio.NewReader(peerIn)
	expectRequest := func() {
		t.Helper()
		if _, err := requests.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.waiters) != want {
			t.Fatalf("got %d waiters, expected %d", len(r.waiters), want)
		}
	}
	for _, timeout := range []bool{false, true} {
		var cancel context.CancelFunc
		var callCtx context.Context
		if timeout {
			callCtx, cancel = context.WithTimeout(ctx, 150*time.Millisecond)
		} else {
			callCtx, cancel = context.WithCancel(ctx)
		}
		result := make(chan error, 1)
		go func() { result <- r.call(callCtx, "hold", nil, nil) }()
		expectRequest()
		if !timeout {
			cancel()
		}
		err := <-result
		cancel()
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		check(0)
	}
	// A late reply to a canceled call cannot satisfy another waiter.
	if _, err := io.WriteString(peerOut, "{\"id\":1,\"result\":{}}\n"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 3)
	for range cap(results) {
		go func() { results <- r.call(ctx, "hold", nil, nil) }()
	}
	for range cap(results) {
		expectRequest()
	}
	check(cap(results))
	peerOut.Close()
	for range cap(results) {
		if err := <-results; !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	}
	check(0)
	<-r.readDone
	<-r.writeDone
}

func TestEngineRPCFrameLimitAndStderr(t *testing.T) {
	r := newEngineRPC(io.Discard)
	if err := r.readLoop(strings.NewReader(strings.Repeat("x", engineRPCLineLimit+1)), nil); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatal(err)
	}
	var stderr engineStderr
	stderr.collect(strings.NewReader(strings.Repeat("ok\n", 4000) + "Authorization: Bearer foo\n" + strings.Repeat("long", 3000) + "leaked-tail\nlast diagnostic"))
	output := stderr.String()
	if len(output) > stderrLimit || strings.Contains(output, "foo") || strings.Contains(output, "leaked-tail") || !strings.Contains(output, "Authorization: Bearer [***]") || !strings.HasSuffix(output, "last diagnostic") {
		t.Fatalf("incorrect bounded redaction (%d bytes)", len(output))
	}
}
