package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
)

// A manager that reconnects follows the open chats before it asks for the session list, which takes a busy computer
// many seconds. The node takes the watch of a session by its transcript, or by its own record while there is none.
func TestAWatchNeedsNoSessionListFirst(t *testing.T) {
	n, home := testNode(t)
	hub := withHub(t, n)
	const id = "11111111-2222-3333-4444-555555555560"
	dir := filepath.Join(home, ".claude", "projects", "-work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	writeCodexToolLines(t, path, 0, 10)
	watch := func(params string) error {
		_, err := n.handle(t.Context(), "session.watch", json.RawMessage(params)) // the stream outlives the call, as on a connection
		return err
	}
	if err := watch(`{"session_id":"` + id + `","since_seq":8}`); err != nil {
		t.Fatalf("a session with a transcript: %v", err)
	}
	defer n.unwatch(id)
	waitFor(t, "what the hub missed", func() bool { return len(hub.got()) == 4 }) // a call and its result on two lines
	writeCodexToolLines(t, path, 10, 1)
	waitFor(t, "a line written after the watch", func() bool { return len(hub.got()) == 6 })

	const starting = "11111111-2222-3333-4444-555555555561"
	n.state.Put(starting, sessions.Record{Cwd: home})
	if err := watch(`{"session_id":"` + starting + `"}`); err != nil {
		t.Fatalf("a session the node keeps a record of: %v", err)
	}
	n.unwatch(starting)

	// The refusal the manager asks again after: the node knows nothing of it (yet).
	if watch(`{"session_id":"11111111-2222-3333-4444-555555555562"}`) == nil {
		t.Fatal("a session unknown to the node was taken")
	}
}
