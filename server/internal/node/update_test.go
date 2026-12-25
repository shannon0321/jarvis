package node

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestStdioNodeRefusesRemoteUpdateWithoutResidentManager(t *testing.T) {
	n := &Node{}
	for _, method := range []string{"node.update.begin", "node.update.chunk", "node.update.commit", "node.update.abort", "node.update.confirm"} {
		_, err := n.handle(context.Background(), method, json.RawMessage(`{}`))
		if err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("%s: %v", method, err)
		}
	}
}

// A resident's exec waits only for work the host itself owns: a terminal Agent at work, asking or running background
// tasks outlives it (its hooks resume, its MCP calls are re-asked), so it no longer holds the reload back.
func TestHostWorkLeavesTerminalAgentsOut(t *testing.T) {
	if reload.HostWork(false) {
		t.Fatal("nothing the host owns held the reload back")
	}
	if !reload.HostWork(true) {
		t.Fatal("a busy headless conversation or companion did not hold the reload back")
	}
	if !reload.HostWork(false, []proto.Session{{SessionID: "new", Starting: true}}) {
		t.Fatal("an unfinished start did not hold the reload back")
	}
	if reload.HostWork(false, []proto.Session{{SessionID: "done"}}) {
		t.Fatal("a finished start held the reload back")
	}
}

// A host-visible unfinished start must report the same busy state commit refuses (#7377).
func TestSessionsListReportsHostVisibleStartBusy(t *testing.T) {
	n := assistantNode(t)
	const id = "new"
	n.agents[id] = host.Agent{Agent: "claude", AgentStatus: proto.StatusIdle} // only its start record is at work
	if err := n.starts.add(id, &startRec{done: make(chan struct{}), session: proto.Session{SessionID: id, Starting: true}}); err != nil {
		t.Fatal(err)
	}
	out, err := request(t, n, "sessions.list", map[string]any{})
	if err != nil || out["update_busy"] != true {
		t.Fatalf("a host-visible unfinished start reported update_busy %v, want true (sessions %v, err %v)", out["update_busy"], out, err)
	}
	n.starts.finish(id, nil)
	out, _ = request(t, n, "sessions.list", map[string]any{})
	if out["update_busy"] != false {
		t.Fatalf("a finished start still reports update_busy: %v", out["update_busy"])
	}
}

// sessions.list carries the commit check as update_busy: the manager waits on it, since a headless conversation's row
// does not say it is busy (#6364).
func TestSessionsListReportsUpdateBusy(t *testing.T) {
	n := assistantNode(t)
	p := &assistantProc{id: "chat", busy: true, exited: make(chan struct{})}
	liveAssistants.Track(p)
	defer liveAssistants.Untrack(p)
	out, err := request(t, n, "sessions.list", map[string]any{})
	if err != nil || out["update_busy"] != true {
		t.Fatalf("an answering conversation did not report update_busy: %v %v", out["update_busy"], err)
	}
	p.mu.Lock()
	p.busy = false
	p.mu.Unlock()
	if out, _ := request(t, n, "sessions.list", map[string]any{}); out["update_busy"] != false {
		t.Fatalf("an idle conversation reported update_busy: %v", out["update_busy"])
	}
}

// servePeer serves p on a pipe the test feeds lines into (send); framed, it first asks p for lanes as a manager does
// (rpc.Peer.EnableLanes) and waits until p writes frames. end closes the input and waits for Serve.
