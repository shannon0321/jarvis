package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Explicitly attached app-server sessions use the native protocol for messages and approvals.

// daemonPane is a node with a live Codex pane whose thread (remoteRaw) a connected app-server runs.
func daemonPane(t *testing.T) (*Node, *remoteFixture, *codexRemote, *fakeHub) {
	t.Helper()
	n := remoteTestNode(t)
	fh := withFakeHub(t, n)
	home := codex.CanonicalHome(filepath.Join(n.home, ".codex"), n.home) // the default home: thread ids stay as they are
	f, c := connectRemoteFixture(t, n, home, "daemon", remoteRaw)
	if id := n.registerCodex(home, remoteRaw, ""); id != remoteRaw {
		t.Fatalf("registered as %q", id)
	}
	n.mu.Lock()
	n.agents[remoteRaw] = host.Agent{Agent: "codex", PaneID: "w1:p1", Cwd: home, AgentStatus: proto.StatusIdle}
	n.mu.Unlock()
	return n, f, c, fh
}

func (f *remoteFixture) sent(method string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, m := range f.got {
		if m.Method == method {
			var p map[string]any
			_ = json.Unmarshal(m.Params, &p)
			out = append(out, p)
		}
	}
	return out
}

func inputText(p map[string]any) string {
	in, _ := p["input"].([]any)
	if len(in) == 0 {
		return ""
	}
	m, _ := in[0].(map[string]any)
	s, _ := m["text"].(string)
	return s
}

func TestCodexPaneAttachesAndSendsThroughTheProtocol(t *testing.T) {
	n, f, _, _ := daemonPane(t)
	if route, note := n.codexRoute(remoteRaw); route != codexRouteTerminal || note == "" {
		t.Fatalf("before joining: %q %q", route, note)
	}
	attachCodexFixturePanes(t, n)
	waitFor(t, "joined", func() bool { route, _ := n.codexRoute(remoteRaw); return route == codexRouteAppServer })
	resume := f.sent("thread/resume")
	if len(resume) != 1 || resume[0]["threadId"] != remoteRaw {
		t.Fatalf("resume %v", resume)
	}
	for k := range resume[0] {
		if k != "threadId" && k != "excludeTurns" {
			t.Errorf("join overrides the session: %s", k) // no model, cwd, sandbox, instructions
		}
	}
	attachCodexFixturePanes(t, n) // joined: not again
	if f.count("thread/resume") != 1 {
		t.Errorf("joined twice")
	}
	// A message is a turn on the app-server: nothing goes near the terminal (this node has no host to type into).
	if err := n.send(context.Background(), remoteRaw, "hello from the phone", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	if starts := f.sent("turn/start"); len(starts) != 1 || inputText(starts[0]) != "hello from the phone" {
		t.Fatalf("turn/start %v", starts)
	}
}

// A join the app-server refuses leaves the pane on the terminal, with the reason, and is tried again only later.
// Approvals come as Codex cards with the reason and what "always" allows; a refusal with words declines, and the words go
// into the turn after.
func TestCodexDaemonApprovalCardsAndRefusal(t *testing.T) {
	n, f, _, fh := daemonPane(t)
	no := false
	fh.mu.Lock()
	fh.answer = func(proto.Interaction) proto.Resolution {
		return proto.Resolution{Allow: &no, Message: "use the cache"}
	}
	fh.mu.Unlock()
	attachCodexFixturePanes(t, n)
	waitFor(t, "joined", func() bool { return n.codexJoined(remoteRaw) })
	f.push(map[string]any{"id": 9, "method": "item/commandExecution/requestApproval", "params": map[string]any{
		"threadId": remoteRaw, "itemId": "cmd-9", "command": "/bin/zsh -lc 'curl -sI https://example.com'", "reason": "needs network"}})
	waitFor(t, "the card", func() bool { return len(fh.interactions()) == 1 })
	ix := fh.interactions()[0]
	if ix.Agent != "codex" || ix.ToolName != "Bash" || ix.Summary != "curl -sI https://example.com" || ix.Reason != "needs network" ||
		ix.AlwaysLabel != "本会话不再问这个命令" {
		t.Errorf("card %+v", ix)
	}
	waitFor(t, "declined", func() bool { return f.replyCount() == 1 })
	f.mu.Lock()
	var decision struct {
		Decision string `json:"decision"`
	}
	_ = json.Unmarshal(f.replies[0].Result, &decision)
	f.mu.Unlock()
	if decision.Decision != "decline" {
		t.Errorf("decision %q", decision.Decision)
	}
	waitFor(t, "the reason passed on", func() bool { return len(f.sent("turn/start")) == 1 })
	if text := inputText(f.sent("turn/start")[0]); !strings.Contains(text, "use the cache") {
		t.Errorf("reason sent as %q", text)
	}
}

// An async question of a joined thread is answered with the reply envelope as a message on the app-server.
func TestCodexDaemonAsyncAnswer(t *testing.T) {
	n, f, _, _ := daemonPane(t)
	old := codexPoll
	codexPoll = 10 * time.Millisecond
	t.Cleanup(func() { codexPoll = old })
	day := time.Now()
	dir := filepath.Join(n.home, ".codex", "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-11-02T10-00-00-"+remoteRaw+".jsonl")
	meta := strings.Replace(cxMeta, cxID, remoteRaw, 1)
	if err := os.WriteFile(path, []byte(cxToday(meta+"\n"+cxAsyncCall)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.registerCodex(filepath.Join(n.home, ".codex"), remoteRaw, path)
	attachCodexFixturePanes(t, n)
	waitFor(t, "joined", func() bool { return n.codexJoined(remoteRaw) })
	cards := n.codexCardsNow(context.Background(), "")
	if len(cards) != 1 || !cards[0].Ask.Async {
		t.Fatalf("cards %+v", cards)
	}
	go func() { // the app-server records the reply as the user's message
		for i := 0; i < 200 && len(f.sent("turn/start")) == 0; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		if s := f.sent("turn/start"); len(s) > 0 {
			appendLine(t, path, cxUserLine(inputText(s[0])))
		}
	}()
	err := n.codexAnswer(context.Background(), remoteRaw, cards[0].Interaction.ID, proto.Resolution{Answers: map[string]string{"Which color should the banner be?": "Blue"}})
	if err != nil {
		t.Fatal(err)
	}
	want := transcript.CodexReplyMessage([]transcript.CodexReply{{QuestionItemID: transcript.QuestionItemID("call_a1", 0), Question: "Which color should the banner be?", Answer: "Blue"}})
	if got := inputText(f.sent("turn/start")[0]); got != want {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func attachCodexFixturePanes(t *testing.T, n *Node) {
	t.Helper()
	for id, agent := range n.agents {
		if agent.Agent == "codex" && agent.PaneID != "" {
			if err := n.attachCodex(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}
	}
}
