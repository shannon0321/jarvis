package node

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Every agent herdr reports that Persona has no reader for (otherAgent) is listed with nothing but its terminal: the
// pane, its space and tab, the terminal and the keys are herdr's.

// otherNoReader is what a pane of an agent Persona cannot read says.
func otherNoReader(agent string) string {
	return fmt.Sprintf("Persona 还不能读 %s 的对话：手机上只能看终端、按键盘", agent)
}

// otherAgent: an agent herdr reports that no branch of setAgents reads (gemini, amp, pi, cursor…): listed with its
// terminal only. agy is read through the pane herdr drives, so it is not one of these.
func otherAgent(a host.Agent) bool {
	switch a.Agent {
	case "", "claude", "codex", agyAgent:
		return false
	}
	return host.ParsePane(a.PaneID).Kind != host.Botmux
}

// otherSession is the id of the terminal-only row of the pane a runs: the agent and its pane, which is what the row
// is (the agent's own session id is not one Persona can use).
func otherSession(a host.Agent) string {
	var b strings.Builder
	for _, r := range strings.ToLower(a.Agent + "-" + a.PaneID) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	id := b.String()
	if len(id) > 128 {
		id = id[:128]
	}
	return strings.TrimLeft(id, "-")
}

// terminalOnly: the agent of session id has no reader here;
// ok false for sessions that have one.
func (n *Node) terminalOnly(id string) (reader terminalReader, ok bool) {
	a, found := n.agent(id)
	if !found {
		return terminalReader{}, false
	}
	switch {
	case otherAgent(a):
		return terminalReader{kind: a.Agent, notice: otherNoReader(a.Agent), code: "terminal_only"}, true
	}
	return terminalReader{}, false
}

// terminalReader is what a terminal-only pane answers with: the agent, the notice and the code a refused send carries.
type terminalReader struct{ kind, notice, code string }

// terminalOnlyCalls answers the calls only a reader of the agent's conversation could, for a pane that has none: an
// empty conversation saying so, no sending (typing into a TUI blind is not safe), Esc for interrupt. Terminal calls
// are herdr's as usual (handled false).
func (n *Node) terminalOnlyCalls(ctx context.Context, method, id string, r terminalReader) (any, error, bool) {
	switch method {
	case "session.items":
		return map[string]any{"items": []proto.Item{{ID: r.kind + "#0", Seq: 1, Role: "system", Kind: "notice", Text: r.notice,
			TS: time.Now().UTC()}}, "has_more": false, "history": r.kind + "-pane:" + id, "to_seq": 1}, nil, true
	case "session.item", "session.image", "session.visualization":
		return nil, fmt.Errorf("no item"), true
	case "session.watch", "session.unwatch":
		return okResult(nil), nil, true
	case "session.send":
		return nil, refusal(r.code, r.notice+"。这次没有发送。", nil), true
	case "session.interrupt":
		a, _ := n.agent(id)
		return okResult(n.sendKeys(ctx, a.PaneID, "escape")), nil, true
	case "session.modes", "session.queue.edit", "session.queue.send_now":
		return nil, refusal("unsupported", r.kind+" 没有这个操作", nil), true
	}
	return nil, nil, false
}
