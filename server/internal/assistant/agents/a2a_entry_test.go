package agents

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// a2aTestProgram is a node's program with a space in its path: it reaches the Agent as JSON data, never shell code.
const a2aTestProgram = "/opt/persona tools/personad"

func a2aTestExecutable() string {
	encoded, _ := json.Marshal(a2aTestProgram)
	return string(encoded)
}

// What a peer reads, byte for byte: a message to an Agent with the a2a_send tool and to one that answers from a
// terminal through its node's program, and Persona's notices of a message and of a start that failed.
func TestGoldenA2AMessage(t *testing.T) {
	t.Parallel()
	s, _, _, _, _, _ := a2aFixture(t)
	m := &message{A2ARow: managerstore.A2ARow{ID: "msg-0001", SourceMachine: "mac", SourceSession: "caller-0001"},
		messageBody: messageBody{Text: "Run the integration checks and send me the failing cases."}}
	source := s.a2aSource(t.Context(), m)
	golden(t, "a2a_message.peer", a2aText(m, source, a2aEntry{}))
	golden(t, "a2a_message.peer_terminal", a2aText(m, source, a2aEntry{terminal: true, executable: a2aTestExecutable()}))
	golden(t, "a2a_message.peer_terminal_unnamed", a2aText(m, source, a2aEntry{terminal: true}))
	n := prompts.A2AUndelivered{Title: "Builder", Machine: "box", Session: "runtime.worker-0001",
		Why: "the user stopped that session", Text: m.Text}
	golden(t, "a2a_undelivered.send", prompts.RenderA2AUndelivered(n))
	n.Start, n.Why = true, "The Agent did not start: no launcher is called vim."
	golden(t, "a2a_undelivered.start", prompts.RenderA2AUndelivered(n))
}

func TestA2ALegacyQueuedMessageUsesThePublicSenderAndRejectsAnIDAsTitle(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	const native = "10000000-0000-0000-0000-000000000001"
	h.setSession(from.Ref.Machine, from.Ref.Session, func(row *proto.Session) {
		row.SourceThreadID, row.Title, row.Cwd = native, native, "/code/review"
	})
	m := &message{A2ARow: managerstore.A2ARow{SourceMachine: from.Ref.Machine, SourceSession: native}}
	got := s.a2aSource(t.Context(), m)
	if got.ConversationID != from.Ref.Session || got.Title != "review" {
		t.Fatalf("legacy source: %+v", got)
	}
}

// A recipient is told its node's program only when it answers from a terminal without Persona's tools: a companion or
// a runtime has the a2a_send tool, and so does a terminal Agent whose node mounts the persona MCP server; its node is
// asked for the program only then.
func TestA2ARecipientIsToldHowItCanAnswer(t *testing.T) {
	t.Parallel()
	s, h, _, _, _, _ := a2aFixture(t)
	var asked atomic.Int32
	h.executable = func() string {
		asked.Add(1)
		return a2aTestExecutable()
	}
	mcp := &proto.SessionCapabilities{Harness: &proto.HarnessCapabilities{PersonaMcp: true}}
	for _, c := range []struct {
		name    string
		sess    proto.Session
		program bool
	}{
		{"a Codex companion", proto.Session{Agent: "codex", SourceKind: proto.SourceRuntime, Capabilities: mcp}, false},
		{"a runtime with its own tools", proto.Session{Agent: "pi", SourceKind: proto.SourceRuntime}, false},
		{"Claude in a pane with the persona server", proto.Session{Agent: "claude", Capabilities: mcp}, false},
		{"Claude the user started in a terminal", proto.Session{Agent: "claude", SourceKind: proto.SourceClaudeTerminal}, true},
		{"Codex in a pane", proto.Session{Agent: "codex"}, true},
		{"a Codex app-server thread", proto.Session{Agent: "codex", SourceKind: "codex_app_server", SourceThreadID: "thread-1"}, true},
	} {
		before := asked.Load()
		entry := s.a2aSessionEntry(t.Context(), "box", c.sess)
		if entry.terminal != c.program || (entry.executable != "") != c.program || (asked.Load() != before) != c.program {
			t.Errorf("%s: entry %+v, node asked %v", c.name, entry, asked.Load() != before)
		}
		m := &message{A2ARow: managerstore.A2ARow{ID: "msg-1", SourceMachine: "mac", SourceSession: "caller-0001"}, messageBody: messageBody{Text: "Hi."}}
		text := a2aText(m, s.a2aSource(t.Context(), m), entry)
		if strings.Contains(text, a2aTestProgram) != c.program || strings.Contains(text, `persona_call {"name":"a2a_send","arguments":{"session_id":"caller-0001","text":"…"}}`) == c.program {
			t.Errorf("%s:\n%s", c.name, text)
		}
	}
}

// The first message of an Agent a2a_create starts says how to answer by what its computer lists of the launcher: the
// tool for one whose sessions have Persona's MCP tools, its node's program for one that starts in a terminal.
func TestA2ACreateTellsTheAgentHowItCanAnswerByItsLauncher(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	h.executable = a2aTestExecutable
	h.terminalLaunch = map[string]bool{"cursor": true}
	a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Tidy the README.", "launcher": "codex"})
	a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Tidy the CHANGELOG.", "launcher": "cursor"})
	starts := h.started()
	tool, _ := starts[0]["prompt"].(string)
	terminal, _ := starts[1]["prompt"].(string)
	if !strings.Contains(tool, `persona_call {"name":"a2a_send","arguments":{"session_id":"caller-0001","text":"…"}}`) || strings.Contains(tool, a2aTestProgram) {
		t.Fatalf("a companion launcher's first message:\n%s", tool)
	}
	if !strings.Contains(terminal, a2aTestProgram) || !strings.Contains(terminal, "`tool` `a2a_send`") {
		t.Fatalf("a terminal launcher's first message:\n%s", terminal)
	}
}
