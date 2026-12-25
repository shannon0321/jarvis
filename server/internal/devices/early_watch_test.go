package devices

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
)

// slowListNode is a node whose first session list is held until released, as a busy computer's takes many seconds.
func slowListNode(t *testing.T) (*testNode, func()) {
	t.Helper()
	held := make(chan struct{})
	release := func() {
		select {
		case <-held:
		default:
			close(held)
		}
	}
	t.Cleanup(release)
	return &testNode{refuseWatch: map[string]int{}, sessionsListHook: func() error { <-held; return nil }}, release
}

func watchCalls(t *testing.T, n *testNode) []string {
	t.Helper()
	var out []string
	for _, call := range n.seen("session.watch ") {
		var p struct {
			SessionID string `json:"session_id"`
			SinceSeq  int    `json:"since_seq"`
			History   string `json:"history"`
		}
		if err := json.Unmarshal([]byte(call[len("session.watch "):]), &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s@%d/%s", p.SessionID, p.SinceSeq, p.History))
	}
	return out
}

// The hub asks a manager that just started to follow the open chats before the computer is connected. The watch goes
// out once the node is configured: the first session list may take longer than the hub waits.
func TestAWatchMadeBeforeTheConnectionDoesNotWaitForTheList(t *testing.T) {
	old := firstWait
	firstWait = 5 * time.Second
	t.Cleanup(func() { firstWait = old })
	d := newTestDevices(t)
	n, _ := slowListNode(t)
	m := newMachine(d, MachineConfig{ID: "box", Name: "box", Kind: "ssh"})
	m.dialNode = n.dial
	d.addEntry(m)
	done := make(chan error, 1)
	go func() {
		_, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: "box", Method: "session.watch",
			Params: json.RawMessage(`{"session_id":"main","since_seq":12,"history":"h1"}`), TimeoutMS: 5000})
		done <- err
	}()
	eventually(t, 5*time.Second, "the hub's position noted", func() bool { seq, _ := seqOf(m, "main"); return seq == 12 })
	runMachine(t, m)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch waited for the session list")
	}
	if got := n.seen("node.configure"); len(got) == 0 {
		t.Fatal("the watch went out before the node was configured")
	}
	for _, got := range watchCalls(t, n) {
		if got != "main@12/h1" {
			t.Fatalf("watched %s, want the hub's position main@12/h1", got)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessionsListed {
		t.Fatal("the list was not held")
	}
}

// What was followed on the last connection is followed again beside the first session list, from the last item seen in
// its transcript, and a watch the node refuses that early is asked again as soon as the list is in.
func TestAConnectionFollowsAgainBesideItsFirstList(t *testing.T) {
	wait := rewatchWait
	rewatchWait = time.Hour // only the list can be what asks again
	t.Cleanup(func() { rewatchWait = wait })
	d := newTestDevices(t)
	n, release := slowListNode(t)
	n.refuseWatch["late"] = 1
	m := newMachine(d, MachineConfig{ID: "box", Name: "box", Kind: "ssh"})
	m.dialNode = n.dial
	d.addEntry(m)
	m.noteWatch("session.watch", json.RawMessage(`{"session_id":"late","since_seq":3}`))
	m.noteWatch("session.watch", json.RawMessage(`{"session_id":"main","since_seq":5,"history":"h1"}`))
	m.onEvent("session.items", json.RawMessage(`{"session_id":"main","history":"h1","items":[{"seq":7}],"to_seq":8}`))
	runMachine(t, m)
	want := []string{"late@3/", "main@8/h1"}
	eventually(t, 5*time.Second, "both sessions followed again before the list", func() bool { return slices.Equal(watchCalls(t, n), want) })
	release()
	want = append(want, "late@3/")
	eventually(t, 5*time.Second, "the refused one asked again after the list", func() bool { return slices.Equal(watchCalls(t, n), want) })
}

// A rewritten transcript counts from its own start.
func TestTheLastSeqStartsOverWithAnotherTranscript(t *testing.T) {
	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "box", Name: "box"})
	m.noteWatch("session.watch", json.RawMessage(`{"session_id":"s","since_seq":40,"history":"h1"}`))
	m.onEvent("session.items", json.RawMessage(`{"session_id":"s","history":"h2","items":[{"seq":2}]}`))
	if got := m.watchParams("s"); got["since_seq"] != 2 || got["history"] != "h2" {
		t.Fatalf("watch again with %v, want 2 in h2", got)
	}
	m.noteWatch("session.unwatch", json.RawMessage(`{"session_id":"s"}`))
	if len(m.lastHistory) != 0 {
		t.Fatalf("an unwatched session keeps its transcript's name: %v", m.lastHistory)
	}
}
