package node

import (
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A staged update (pending_reload) no longer waits for a terminal Agent, a claude-billing pane say, at work: its process
// runs under the terminal engine, its hooks and MCP calls resume on the next host, and the manager keeps it listed
// while the announced reload reconnects. Work the host owns (here a launcher switch under way) still defers it.
func TestStagedReloadLeavesATerminalAgentAtWorkRunning(t *testing.T) {
	n := assistantNode(t)
	if n.runtimes == nil {
		n.runtimes = newRuntimeRegistry()
	}
	const id = "worker-1"
	n.agents[id] = host.Agent{Agent: "claude", AgentStatus: proto.StatusWorking}
	r := NewResidentReload(&RuntimeHost{reg: n.runtimes, node: n})
	t.Cleanup(r.Resume)
	if out, err := request(t, n, "sessions.list", map[string]any{}); err != nil || out["update_busy"] != false {
		t.Fatalf("a working terminal Agent reported update_busy %v (err %v)", out["update_busy"], err)
	}
	if !n.switches().begin("switching", proto.Session{SessionID: "switching", Starting: true}) {
		t.Fatal("could not register a switch under way")
	}
	if out, _ := request(t, n, "sessions.list", map[string]any{}); out["update_busy"] != true {
		t.Fatalf("a switch under way reported update_busy %v", out["update_busy"])
	}
	if err := r.Prepare(t.Context(), false, true); !errors.Is(err, reload.ErrDeferred) {
		t.Fatalf("reloaded under a switch the host owns: %v", err)
	}
	n.switches().end("switching")
	if err := r.Prepare(t.Context(), false, true); err != nil {
		t.Fatalf("a working terminal Agent held the reload back: %v", err)
	}
}
