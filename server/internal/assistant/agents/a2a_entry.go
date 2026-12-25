package agents

// How an A2A message tells its recipient to answer: an Agent with Persona's tools natively (the persona MCP server
// its node mounts, which the session's harness capabilities say, or a runtime's own a2a_* tools) is told the a2a_send
// tool; an Agent in a terminal the node verifies (its pane, a Codex thread) that lacks them is told its node's
// program, `personad tool a2a_send`, named as the task handoff names it (task_handoff.go), since `personad` is often
// not on such an Agent's PATH.

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// a2aEntry is how a recipient reaches a2a_send: the tool, or, from a terminal, its node's program (executable, a JSON
// string; "" when the node names none, and `personad` stands in).
type a2aEntry struct {
	terminal   bool
	executable string
}

// a2aSessionEntry is the entry of running session sess on machine. Its node is asked for its program only for a
// terminal session without Persona's tools.
func (s *Domain) a2aSessionEntry(ctx context.Context, machine string, sess proto.Session) a2aEntry {
	if a2aPersonaMCP(sess) || !a2aTerminalSession(sess) {
		return a2aEntry{}
	}
	return a2aEntry{terminal: true, executable: s.nodes.Executable(ctx, machine)}
}

// a2aLaunchEntry is the entry of the Agent launcher starts on machine: the tool when its node says the launcher's
// sessions have Persona's MCP tools, its node's program otherwise (a launcher that starts in a terminal).
func (s *Domain) a2aLaunchEntry(ctx context.Context, machine, launcher string) a2aEntry {
	if s.launches.PersonaMCP(ctx, machine, launcher) {
		return a2aEntry{}
	}
	return a2aEntry{terminal: true, executable: s.nodes.Executable(ctx, machine)}
}

// a2aPersonaMCP: the node mounts Persona's MCP tools into session c.
func a2aPersonaMCP(c proto.Session) bool {
	return c.Capabilities != nil && c.Capabilities.Harness != nil && c.Capabilities.Harness.PersonaMcp
}

// a2aTerminalSession: session c calls Persona's tools from a terminal the node verifies; a Codex app-server thread
// identifies its caller through CODEX_THREAD_ID even without a pane. Every other session is a runtime's or a
// companion's, with the tools natively (a2a_create's Agents among them).
func a2aTerminalSession(c proto.Session) bool {
	return c.SourceKind == "" || c.SourceKind == proto.SourceClaudeTerminal ||
		c.Agent == "codex" && c.SourceThreadID != "" && (c.SourceKind == "codex_app_server" || c.SourceKind == "codex_history")
}

// a2aText is message m as its recipient, which reaches a2a_send by entry, receives it: Persona's notice as it is, or
// the sender's text in the peer envelope, which names the sender and how to answer it; then marked with its source
// and its delivery id.
func a2aText(m *message, source *proto.MessageSource, entry a2aEntry) string {
	id := a2aDeliveryID(m.ID)
	if m.Notice {
		return prompts.RelayMessageText(m.Text, source, id)
	}
	data := prompts.A2AMessage{ID: id, Title: source.Title, Machine: source.MachineID,
		Session: source.ConversationID, Text: m.Text, Terminal: entry.terminal, Executable: entry.executable}
	if m.Start != nil {
		data.Scope, data.Deliverable, data.MaxTurns = m.Start.Scope, m.Start.Deliverable, m.Start.MaxTurns
	}
	body := prompts.RenderA2AMessage(data)
	return prompts.RelayMessageText(body, source, id)
}

// a2aSource is the provenance a delivered message carries in the target's conversation (the apps show who sent it).
func (s *Domain) a2aSource(ctx context.Context, m *message) *proto.MessageSource {
	if m.Notice {
		return &proto.MessageSource{Kind: proto.SourceConversation, Title: "Persona"}
	}
	from := m.source()
	title := m.SourceTitle
	if title == "" { // Messages queued by an older manager did not store the sender's title.
		if row, ok := s.CallerSession(ctx, from); ok {
			from.Session = row.SessionID
			title = a2aSenderTitle(row)
		}
	}
	return &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: from.Session, MachineID: from.Machine, Title: textfmt.FirstNonEmpty(title, "Agent")}
}

func a2aSenderTitle(row proto.Session) string {
	if row.Title == row.SourceThreadID || row.Title == row.SessionID || identity.IsUUID(strings.TrimSpace(row.Title)) {
		row.Title = ""
	}
	if title := textfmt.AgentLabel(row); strings.Trim(title, "./") != "" {
		return title
	}
	return textfmt.FirstNonEmpty(row.AgentLabel, "Agent")
}
