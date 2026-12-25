package harness

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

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
