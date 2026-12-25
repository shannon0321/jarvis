package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type heldReply struct {
	entered chan struct{}
	allow   chan struct{}
	once    sync.Once
}

func (w *heldReply) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.allow
	return len(p), nil
}

func TestAfterReplyWaitsForWriteEvenWhenCallerCancels(t *testing.T) {
	writer := &heldReply{entered: make(chan struct{}), allow: make(chan struct{})}
	peer := New("n", writer)
	peer.TrackReplies = true
	released := make(chan struct{})
	peer.OnRequest = func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		if !AfterReply(ctx, func() { close(released) }) {
			t.Error("reply hook was not registered")
		}
		return map[string]bool{"ok": true}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() { defer close(finished); peer.handle(ctx, message{ID: "h1", Method: "write"}) }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("reply did not start")
	}
	cancel()
	select {
	case <-released:
		t.Fatal("an admitted operation was released before its reply write")
	default:
	}
	close(writer.allow)
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("reply completion did not release the operation")
	}
	<-finished
}

func TestAfterReplyRequiresTrackedHandlerContext(t *testing.T) {
	if AfterReply(context.Background(), func() { t.Error("unexpected hook") }) {
		t.Fatal("a direct handler call pretended to have a reply boundary")
	}
}

func TestResultWrittenSkipsErrorReplies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		result any
		err    error
	}{
		{"handler", true, errors.New("refused")},
		{"encoding", make(chan int), nil},
		{"frame budget", strings.Repeat("x", 512), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wire bytes.Buffer
			peer := New("n", &wire)
			peer.Limits.FrameBytes = 256
			peer.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return tc.result, tc.err }
			peer.OnResultWritten = func(string, any) { t.Fatal("observed a result for an error reply") }
			peer.handle(t.Context(), message{ID: "h1", Method: "write"})
			var reply message
			if err := json.Unmarshal(wire.Bytes(), &reply); err != nil || reply.Error == nil {
				t.Fatalf("expected an error reply, got %s (%v)", &wire, err)
			}
		})
	}
}
