package sessionoverview

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLegacyOverviewRecoversDetachedCommandsWithoutRevivingFinishedOnes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	items := []proto.Item{
		{Kind: proto.KindToolUse, ToolUseID: "call", TS: now, ToolInput: json.RawMessage(`{"command":"make check","description":"Run checks"}`)},
		{Kind: proto.KindToolResult, ToolUseID: "call", TS: now, Text: "Command did not complete within its timeout and was moved to the background (ID: live)."},
		{Kind: proto.KindToolResult, TS: now, Text: "Command running in background with ID: ended."},
		{Kind: proto.KindNotice, TS: now, Task: &proto.TaskNote{Kind: "shell", TaskID: "ended", Status: "completed"}},
		{Kind: proto.KindToolResult, TS: now, Text: "Log: Command running in background with ID: unrelated."},
	}
	row := proto.Session{Status: proto.StatusIdle, SourceKind: proto.SourceClaudeDesktop}
	got := legacyBackground(row, items, now).Items
	if len(got) != 2 || got[0].Status != proto.BackgroundTaskStatusCompleted ||
		got[1].ID != "live" || got[1].Status != proto.BackgroundTaskStatusRunning ||
		got[1].Title != "Run checks" || got[1].DetailCommand != "make check" || got[1].CanStop {
		t.Fatalf("overview = %+v", got)
	}
	row.Background = []proto.BackgroundTask{{ID: "ended", Kind: "shell"}}
	if got := legacyBackground(row, items, now).Items; len(got) != 2 || got[0].ID != "ended" || got[0].Status != proto.BackgroundTaskStatusCompleted {
		t.Fatalf("terminal receipt lost to a stale active reading: %+v", got)
	}
}
