package node

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
)

func TestOrdinaryTurnContextInjectsZeroBytes(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{AwaitingFirstMessage: true})
	for _, answer := range []contextAnswer{
		{},
		{Text: "- Now: 2026-11-01 Sun 15:04 (Asia/Shanghai)"},
		{CompactInstructions: "Use this only during compaction"},
	} {
		block, commit := n.turnContext(id, answer)
		if block != "" {
			t.Fatalf("ordinary turn injected %d bytes: %q", len(block), block)
		}
		commit()
	}
	if st, _ := n.state.Get(id); st.AwaitingFirstMessage {
		t.Fatal("delivery of the first message was not recorded")
	}
}

type stdinBuf struct{ bytes.Buffer }

func (*stdinBuf) Close() error { return nil }

// Native startup changes are reported without identifiers, tool names or cache claims.
func TestToolsChangedIsLogged(t *testing.T) {
	n := assistantNode(t)
	var logs bytes.Buffer
	n.logger = log.New(&logs, "", 0)
	const id = "11111111-2222-3333-4444-555555555555"
	p := &assistantProc{id: id, agent: "claude"}
	start := func(tools string) {
		n.readAssistant(p, strings.NewReader(`{"type":"system","subtype":"init","tools":[`+tools+`]}`+"\n"))
	}
	start(`"Read","mcp__persona__agents_list","mcp__persona__phone_device_info"`)
	start(`"mcp__persona__phone_device_info","Read","mcp__persona__agents_list"`)
	if !strings.Contains(logs.String(), "initial=true") || !strings.Contains(logs.String(), "tools_changed=true") {
		t.Fatalf("the same tools in another order: %s", logs.String())
	}
	start(`"Read","mcp__persona__agents_list"`)
	if strings.Count(logs.String(), "tools_changed=true") != 2 || strings.Contains(logs.String(), "mcp__") || strings.Contains(logs.String(), id[:8]) {
		t.Fatalf("logged %q", logs.String())
	}
}

// The hub’s one-off About me block rides in the next message.
func TestTurnContextCarriesTheRuleNotice(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	notice := `<persona-context kind="about-me">` + "\nnew notes\n</persona-context>"
	block, _ := n.turnContext(id, contextAnswer{RuleNotice: notice})
	if block != notice {
		t.Fatalf("block:\n%s", block)
	}
	if block, _ := n.turnContext(id, contextAnswer{}); strings.Contains(block, "about-me") {
		t.Fatalf("no notice, no block: %q", block)
	}
}
