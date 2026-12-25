package harnesscaps

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDescribeSessionHarness(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, source, route, send, model string
		modelAvailable, terminal          bool
		inline, displayOnly, resume       bool
	}{
		{"claude", "", "", "persona_fifo", "live", true, true, false, false, true},
		{"codex", "", "app_server", "native_queue", "next_turn", true, true, true, false, true},
		{"codex", "codex_history", "", "reject", "unsupported", false, false, true, false, true},
		{"agy", "", "", "persona_fifo", "next_turn", true, true, true, true, true},
		{"omp", "", "", "persona_fifo", "unsupported", false, true, false, false, false},
		{"opencode", "runtime", "", "native_queue", "live", true, false, true, false, false},
		{"pi", "runtime", "", "native_queue", "unsupported", false, false, true, false, false},
		{"cursor", "runtime", "", "native_queue", "live", true, false, true, false, false},
		{"dsh", "runtime", "", "native_queue", "unsupported", false, false, true, false, false},
		{"agy", "runtime", "", "native_queue", "next_turn", true, false, true, true, false},
	} {
		t.Run(tc.agent+"/"+tc.source, func(t *testing.T) {
			t.Parallel()
			s := proto.Session{Agent: tc.agent, SourceKind: tc.source, CodexRoute: tc.route,
				Capabilities: &proto.SessionCapabilities{Send: tc.source != "codex_history", Model: proto.Bool(tc.modelAvailable), Terminal: tc.terminal}}
			if tc.terminal {
				s.PaneID = "pane_example"
			}
			got := Describe(s)
			if got.SendWhileBusy != tc.send || got.ModelSwitchPolicy != tc.model || got.InlineFirstPrompt != tc.inline ||
				got.EffortDisplayOnly != tc.displayOnly || got.ResumableWhenStarted != tc.resume || got.SupportsTerminalView != tc.terminal {
				t.Fatalf("descriptor = %+v", got)
			}
		})
	}
}

func TestDecoratingHarnessDoesNotMutateSharedCapabilities(t *testing.T) {
	t.Parallel()
	shared := &proto.SessionCapabilities{Send: true, Fork: true, RewindCode: proto.Bool(true)}
	s := proto.Session{Agent: "example", SourceKind: "runtime", Capabilities: shared, Efforts: []string{"high"}}
	Decorate(&s)
	if shared.Harness != nil || s.Capabilities == shared {
		t.Fatal("decoration modified shared capabilities")
	}
	got := s.Capabilities.Harness
	if !got.SupportsFork || !got.SupportsRewindCode || len(got.SupportedEfforts) != 1 {
		t.Fatalf("missing runtime capabilities: %+v", got)
	}
	s.Efforts[0] = "low"
	if got.SupportedEfforts[0] != "high" {
		t.Fatal("descriptor aliases the row's efforts")
	}

	s.Capabilities = nil
	Decorate(&s)
	if s.Capabilities != nil {
		t.Fatal("decoration created capabilities for an unadvertised row")
	}
}

// persona_mcp says whether the Agent has Persona's MCP tools in its own session: a Claude Code terminal Persona started
// (its --mcp-config), not one started otherwise, running off its launcher or in the desktop app; no other terminal.
func TestDescribeSaysWhichTerminalSessionsHavePersonaTools(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		row  proto.Session
		want bool
	}{
		{"Persona-started Claude Code", proto.Session{Agent: "claude", StartedByPersona: true, PaneID: "w1:p1"}, true},
		{"its stopped row", proto.Session{Agent: "claude", StartedByPersona: true, Status: proto.StatusOffline}, true},
		{"user-started Claude Code", proto.Session{Agent: "claude", PaneID: "w1:p1"}, false},
		{"resumed by hand off its launcher", proto.Session{Agent: "claude", StartedByPersona: true, OffLauncher: true}, false},
		{"Claude's desktop app", proto.Session{Agent: "claude", StartedByPersona: true, AgentSurface: "desktop"}, false},
		{"Persona-started Codex terminal", proto.Session{Agent: "codex", StartedByPersona: true, PaneID: "w1:p1"}, false},
		{"runtime without a descriptor", proto.Session{Agent: "dsh", SourceKind: proto.SourceRuntime, StartedByPersona: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.row.Capabilities = &proto.SessionCapabilities{Read: true, Send: true}
			if got := Describe(tc.row); got.PersonaMcp != tc.want {
				t.Fatalf("persona_mcp = %v, want %v", got.PersonaMcp, tc.want)
			}
		})
	}
}

// Codex and Antigravity take a message into a running turn natively; other agents' messages wait for the turn to end.
func TestOnlyCodexAndAntigravityTakeAMessageMidTurn(t *testing.T) {
	for agent, want := range map[string]bool{"codex": true, "agy": true, "claude": false, "": false} {
		if got := AssistantMidTurn(agent); got != want {
			t.Errorf("AssistantMidTurn(%q) = %v, want %v", agent, got, want)
		}
	}
}
