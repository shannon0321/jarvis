package node

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// refusedWatchList is a runtime's list with the watched session at status. It names no time, so the node stamps each one
// afresh, which is no change of the session.
func refusedWatchList(status string) map[string]any {
	return map[string]any{"sessions": []map[string]any{{"session_id": runtimeRetrySession, "status": status}}}
}

// answerWatches has host answer every session.watch with what watch returns.
func answerWatches(host *fakeRuntime, watch func() error) {
	host.mu.Lock()
	defer host.mu.Unlock()
	host.answer = func(method string, _ json.RawMessage) (any, error) {
		if method == "session.watch" {
			if err := watch(); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, nil
	}
}

func refuseWatch() error { return &rpc.Error{Code: proto.CodeNoFolder, Message: "the folder is gone"} }

// watchesBegun counts the watches the node began on h. It begins one while it takes a list in, so the count is final
// once the list is in, though the watch itself goes out later.
func watchesBegun(h *runtimeConn) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nextWatchToken
}

// refusedAutomaticWatch is a node whose runtime has refused the automatic watch of the session it lists.
func refusedAutomaticWatch(t *testing.T) (*Node, *runtimeHub, *fakeRuntime, *runtimeConn) {
	t.Helper()
	n, hub, host := automaticRetryWatch(t)
	answerWatches(host, refuseWatch)
	h := runtimeRetryConn(n)
	failed := runtimeRetryWatchFailed(h)
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusOffline))
	<-failed
	return n, hub, host, h
}

// A refusal with a code is the runtime's answer about the session as it is listed, and the same row gets the same answer.
// Lists come about every second, so asking at each of them would go on for as long as the chat is open.
func TestARefusedWatchWaitsForItsSessionToChange(t *testing.T) {
	_, _, host, h := refusedAutomaticWatch(t)
	for range 5 {
		pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusOffline))
	}
	if got := watchesBegun(h); got != 1 {
		t.Fatalf("after five unchanged lists the node had asked %d times, want 1", got)
	}

	answerWatches(host, func() error { return nil })
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusIdle))
	waitFor(t, "a watch of the changed session", func() bool { return len(host.got("session.watch")) == 2 })
	var asked struct {
		SinceSeq int `json:"since_seq"`
	}
	if err := json.Unmarshal(host.got("session.watch")[1], &asked); err != nil || asked.SinceSeq != 7 {
		t.Fatalf("the watch resumed from %d (%v), want 7", asked.SinceSeq, err)
	}
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusWorking))
	if got := watchesBegun(h); got != 2 {
		t.Fatalf("a change of a session already watched asked again: %d times, want 2", got)
	}
}

func TestARefusedWatchIsAskedOfTheNextRunner(t *testing.T) {
	n, _, host, _ := refusedAutomaticWatch(t)
	_ = host.conn.Close()
	waitFor(t, "the refusing runtime to leave", func() bool { return runtimeGone(n, "dsh") })
	next := dialRuntime(t, n, dshHello())
	pushRuntimeRetryList(t, next, refusedWatchList(proto.StatusOffline))
	waitFor(t, "the next runner's watch", func() bool { return len(next.got("session.watch")) == 1 })
}

// The refusal is about the row the watch was sent for. One that arrives after a newer row was listed says nothing of
// that row, so the next list asks once more.
func TestARefusalOfAnOlderRowDoesNotHoldBackTheNewerOne(t *testing.T) {
	n, _, host := automaticRetryWatch(t)
	sent, release := make(chan struct{}, 4), make(chan struct{})
	answerWatches(host, func() error {
		sent <- struct{}{}
		<-release
		return refuseWatch()
	})
	h := runtimeRetryConn(n)
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusOffline))
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the automatic watch was not sent")
	}
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusIdle))
	if got := watchesBegun(h); got != 1 {
		t.Fatalf("a list asked again while the watch was out: %d times, want 1", got)
	}
	failed := runtimeRetryWatchFailed(h)
	close(release)
	<-failed

	failed = runtimeRetryWatchFailed(h)
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusIdle))
	<-failed
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusIdle))
	if got := watchesBegun(h); got != 2 {
		t.Fatalf("the node asked %d times, want 2: once for each row", got)
	}
}

// Whoever opens the chat is not held back: their watch goes to the runtime, and its refusal reaches them.
func TestAnOpenedChatIsAskedAboutAgainAfterARefusal(t *testing.T) {
	_, hub, host, h := refusedAutomaticWatch(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := hub.nodePeer.Call(ctx, "session.watch", map[string]any{"session_id": runtimeRetrySession, "since_seq": 7}, nil)
	if rpcCode(err) != proto.CodeNoFolder {
		t.Fatalf("the opened chat's watch answered %v, want the runtime's refusal", err)
	}
	pushRuntimeRetryList(t, host, refusedWatchList(proto.StatusOffline))
	if got := watchesBegun(h); got != 2 || len(host.got("session.watch")) != 2 {
		t.Fatalf("the node asked %d times (%d reached the runtime), want 2: its own watch and the opened chat's", got, len(host.got("session.watch")))
	}
}
