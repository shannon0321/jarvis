package node

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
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

func TestAssistantClaudeResultMatchesOnlyTheActiveModel(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-4333-8444-555555555555"
	p := &assistantProc{id: id, agent: "claude"}
	row := proto.Session{}
	harness.StartContext(&row, id, nil)
	p.liveContext = row.Facets
	stream := func(lines ...string) {
		t.Helper()
		n.readAssistant(p, strings.NewReader(strings.Join(lines, "\n")+"\n"))
	}
	check := func(model string, used, window int64) {
		t.Helper()
		p.mu.Lock()
		o := *p.liveContext.NativeContext
		p.mu.Unlock()
		if o.NativeModel != model || o.UsedTokens == nil || *o.UsedTokens != used ||
			o.SelectedWindowTokens != window || o.UsableWindowTokens != window {
			t.Fatalf("context = %+v, want %q with %d / %d", o, model, used, window)
		}
	}
	stream(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"example[1m]","usage":{"input_tokens":1500}}}}`,
		`{"type":"result","subtype":"success","modelUsage":{"example":{"contextWindow":1000000},"side-model":{"contextWindow":200000}}}`)
	check("example[1m]", 1500, 1000000)
	stream(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m2","model":"example","usage":{"input_tokens":2200}}}}`,
		`{"type":"result","subtype":"success","modelUsage":{"side-model":{"contextWindow":200000}}}`)
	check("example[1m]", 2200, 1000000)
	stream(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m3","model":"new-model","usage":{"input_tokens":700}}}}`,
		`{"type":"result","subtype":"success","modelUsage":{"example":{"contextWindow":1000000}}}`)
	check("new-model", 700, 0)
}

// A main chat's long turn has its limits from its start, as an Agent's does: Claude Code is asked for them wherever
// the context moves, and a reply's own count stands against what the summary estimates meanwhile.
func TestAssistantClaudeConfirmsItsLimitsWhileTheTurnRuns(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-4333-8444-555555555555"
	stdin, in := io.Pipe()
	t.Cleanup(func() { _ = stdin.Close() })
	p := &assistantProc{id: id, agent: "claude", stdin: in, busy: true}
	row := proto.Session{}
	harness.StartContext(&row, id, nil)
	p.liveContext = row.Facets
	asks := make(chan string, 16)
	go func() {
		for lines := bufio.NewScanner(stdin); lines.Scan(); {
			asks <- lines.Text()
		}
	}()
	stream := func(line string) { n.readAssistant(p, strings.NewReader(line+"\n")) }
	summary := func(total, window, compactAt int64) string {
		t.Helper()
		var raw string
		select {
		case raw = <-asks:
		case <-time.After(5 * time.Second):
			t.Fatal("Claude Code was not asked for its context")
		}
		var ask struct {
			ID      string `json:"request_id"`
			Request struct{ Subtype, Detail string }
		}
		if json.Unmarshal([]byte(raw), &ask) != nil || ask.Request.Subtype != "get_context_usage" || ask.Request.Detail != "summary" {
			t.Fatalf("request for the context summary = %s", raw)
		}
		return fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":%d,"maxTokens":%d,"rawMaxTokens":%d,"autoCompactThreshold":%d,"isAutoCompactEnabled":true}}}`,
			ask.ID, total, window, window, compactAt)
	}
	reads := func(used, limit int64) {
		t.Helper()
		p.mu.Lock()
		reading := contextpolicy.Project(proto.Session{Facets: p.liveContext})
		p.mu.Unlock()
		if reading.State != contextpolicy.Effective || reading.UsedTokens == nil || *reading.UsedTokens != used || reading.LimitTokens != limit {
			t.Fatalf("context = %+v, want %d of %d", reading, used, limit)
		}
	}
	reply := func(tokens int64) {
		stream(fmt.Sprintf(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m","model":"claude-opus-5-6","usage":{"input_tokens":%d}}}}`, tokens))
	}

	stream(`{"type":"system","subtype":"init","claude_code_version":"2.1.358"}`)
	stream(summary(88_022, 1_000_000, 967_000))
	reads(88_022, 967_000)
	reply(88_013)
	stream(summary(90_400, 400_000, 367_000))
	reads(88_013, 367_000)

	// A count that came while the answer was on its way is newer than the answer's total.
	reply(215_400)
	late := summary(221_000, 400_000, 367_000)
	reply(216_000)
	stream(late)
	reads(216_000, 367_000)
	stream(summary(216_500, 400_000, 367_000))

	stream(`{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":366000,"post_tokens":4245}}`)
	stream(summary(22_519, 400_000, 367_000))
	reads(22_519, 367_000)

	// The turn's end: the model's own window is not the one in use, and the total is exact again.
	reply(23_000)
	stream(summary(23_400, 400_000, 367_000))
	stream(`{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	reads(23_000, 367_000)
	stream(summary(23_100, 400_000, 367_000))
	reads(23_100, 367_000)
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
