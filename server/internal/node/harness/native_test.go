package harness

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAnEmptyRuntimeKeepsItsCommandCatalog(t *testing.T) {
	t.Parallel()
	adapter := New(Profile{SlashCommands: true}, NativeDisplay{})
	row := proto.Session{Status: proto.StatusIdle, SourceKind: proto.SourceRuntime, AwaitingFirstMessage: true,
		Capabilities: &proto.SessionCapabilities{Send: true, Harness: &proto.HarnessCapabilities{}}}
	adapter.DecorateChannels(&row)
	if !row.Capabilities.Harness.SlashCommands {
		t.Fatal("opening without a message hid the runtime's commands")
	}
}

func TestLiveClaudeSessionReportsItsTerminalControls(t *testing.T) {
	t.Parallel()
	adapter := New(Profile{ID: "claude", Route: StartClaude}, NativeDisplay{})
	row := proto.Session{Agent: "claude", PaneID: "w1:p1", Status: proto.StatusIdle}
	adapter.DecorateTerminal(&row, func() {})
	if row.Capabilities == nil || !row.Capabilities.Send || !row.Capabilities.Terminal {
		t.Fatalf("live Claude capabilities = %+v", row.Capabilities)
	}
	readOnly := &proto.SessionCapabilities{Read: true, Terminal: true}
	row.Capabilities = readOnly
	adapter.DecorateTerminal(&row, func() {})
	if row.Capabilities != readOnly || row.Capabilities.Send {
		t.Fatalf("read-only Claude capabilities changed to %+v", row.Capabilities)
	}
}

func TestTerminalSwitchStaysSeparateFromManagedOperations(t *testing.T) {
	t.Parallel()
	caps := &proto.SessionCapabilities{Send: true, Terminal: true, Harness: &proto.HarnessCapabilities{}}
	row := proto.Session{Capabilities: caps, PaneID: "w1:p1", PendingSwitch: &proto.PendingSwitch{Launcher: "relay"}}
	adapter := New(builtinProfile("codex"), NativeDisplay{})
	adapter.DecorateChannels(&row)
	if h := row.Capabilities.Harness; h.LauncherSwitchPolicy != "" || h.EngineHandoffTarget != "claude" || h.SlashCommands || caps.Harness.EngineHandoffTarget != "" {
		t.Fatalf("terminal pick leaked or lost a capability: %+v", h)
	}
	row.SourceKind = proto.SourceRuntime
	row.Capabilities.Harness.LauncherSwitchPolicy = proto.LauncherSwitchPolicyHandoff
	row.Capabilities.Harness.EngineHandoffTarget = ""
	adapter.DecorateChannels(&row)
	if h := row.Capabilities.Harness; h.LauncherSwitchPolicy != proto.LauncherSwitchPolicyHandoff || h.EngineHandoffTarget != "" {
		t.Fatalf("overrode runtime policy: %+v", h)
	}
	for _, agent := range []string{"agy", "runtime", "unknown"} {
		row := proto.Session{Agent: agent, Capabilities: caps, PaneID: "w1:p1"}
		New(builtinProfile(agent), NativeDisplay{}).DecorateChannels(&row)
		if h := row.Capabilities.Harness; h.LauncherSwitchPolicy != "" || h.EngineHandoffTarget != "" {
			t.Fatalf("%s offered a terminal switch: %+v", agent, h)
		}
	}
}

func TestNativeModelLauncherPreservesUnknownTerminalResume(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"agy", "claude", "codex"} {
		adapter := New(builtinProfile(id), NativeDisplay{})
		for _, tc := range []struct{ status, launcher, want string }{
			{proto.StatusIdle, "", id}, {proto.StatusWorking, "work", "work"},
			{proto.StatusOffline, "", ""}, {proto.StatusInterrupted, "", ""},
		} {
			row := proto.Session{Agent: id, Status: tc.status, Launcher: tc.launcher}
			adapter.ProjectSession(&row)
			if row.Launcher != tc.want {
				t.Errorf("%s %+v: got %q", id, tc, row.Launcher)
			}
		}
	}
}
