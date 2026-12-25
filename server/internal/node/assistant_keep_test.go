package node

import (
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// keptProc starts cat as a conversation's process: what is written to it comes back as its output.
func keptProc(t *testing.T, n *Node, id, agent string) *assistantProc {
	t.Helper()
	cmd := exec.Command("cat")
	cmd.SysProcAttr = osproc.GroupAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &assistantProc{id: id, agent: agent, cmd: cmd, stdin: stdin, exited: make(chan struct{}), born: time.Now()}
	liveAssistants.Track(p) // as spawnClaude does
	go n.readAssistant(p, stdout)
	go func() { _ = cmd.Wait(); liveAssistants.Untrack(p); close(p.exited) }()
	t.Cleanup(func() { p.stop() })
	n.procs[id] = p
	return p
}

// A resident node's connection ends (the hub restarted): its conversations go on, and the Node serving the
// next connection takes them over — what they say from then on is its own.
func TestResidentNodeKeepsConversations(t *testing.T) {
	const id, codexID = "11111111-2222-3333-4444-000000000011", "11111111-2222-3333-4444-000000000012"
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	p := keptProc(t, a, id, "claude")
	cx := keptProc(t, a, codexID, "codex")
	cx.cx = &codexConn{n: a, p: cx, key: "codex-key"}
	a.akeys = map[string]*assistantProc{"codex-key": cx}
	b.akeys = map[string]*assistantProc{}

	a.handOverAssistants()
	if len(a.procs) != 0 {
		t.Fatal("the ended connection's Node still has conversations")
	}
	if !cx.alive() {
		t.Fatal("the Codex conversation was stopped with the connection")
	}

	if !p.alive() {
		t.Fatal("the claude conversation was stopped with the connection")
	}

	b.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/home/u/.persona/assistant"})
	adopted := k.adopt(b)
	if len(adopted) != 2 || b.procs[id] != p || b.procs[codexID] != cx {
		t.Fatalf("not taken over: %v", adopted)
	}
	if b.akeys["codex-key"] != cx || len(a.akeys) != 0 || cx.ownerOr(a) != b {
		t.Fatal("Codex MCP identity did not move to the new connection")
	}
	if _, err := p.stdin.Write([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"description":"watch the deploy"}]}` + "\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if st, _ := b.state.Get(id); len(st.Tasks) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the conversation's output did not reach the Node that took it over")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !AssistantsBusy() {
		t.Fatal("a conversation waiting on a background task is busy: a restart of the node waits for it")
	}

	b.handOverAssistants()
	k.stopAll() // the resident node itself ends
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("stopAll left the process running")
	}
	if AssistantsBusy() {
		t.Fatal("an exited conversation is still counted")
	}
}

// A conversation still starting as its connection ends is stopped: the Node of the next connection took the others over
// without it, and would start a second process on the same conversation.
func TestAConversationThatStartsAfterTheHandOverIsStopped(t *testing.T) {
	f := cliTest(t)
	f.n.keeper = newAssistantKeeper()
	f.n.handOverAssistants()
	_, err := f.n.assistantSend(t.Context(), "", t.TempDir(), "claude", "hello", nil, "", "")
	if !errors.Is(err, errConnectionEnded) {
		t.Fatalf("got %v, want %v", err, errConnectionEnded)
	}
	f.n.mu.Lock()
	left := len(f.n.procs)
	f.n.mu.Unlock()
	if left != 0 {
		t.Fatalf("the ended Node keeps %d conversations", left)
	}
	waitFor(t, "the process it had started to end", func() bool { return !AssistantsBusy() })
	if adopted := f.n.keeper.adopt(assistantNode(t)); len(adopted) != 0 {
		t.Fatalf("handed over: %v", adopted)
	}
}
