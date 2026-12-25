package runtime

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBackgroundWorkAndActiveTurnsHoldTheController(t *testing.T) {
	t.Parallel()
	row := proto.Session{Status: proto.StatusIdle, Background: []proto.BackgroundTask{{ID: "example"}}}
	if !SessionBusy(row) {
		t.Fatal("a running background command did not hold the controller")
	}
	row.Background = nil
	if SessionBusy(row) {
		t.Fatal("an idle session held the controller")
	}
	row.Status = proto.StatusWorking
	if !SessionBusy(row) {
		t.Fatal("an active foreground turn must drain before the reload")
	}
}

func TestNormalizeClearsStaleWorkOnOfflineBuiltinSession(t *testing.T) {
	t.Parallel()
	p := Profile{
		Runtime:           "claude",
		Agent:             "claude",
		Builtin:           true,
		SubagentSeparator: "@",
		ValidID:           func(s string) bool { return s != "" },
		ValidPane:         func(string) bool { return false },
		AgyStopped:        func(string) bool { return false },
		Now:               time.Now,
	}
	rows, _ := p.Normalize([]proto.Session{{
		SessionID:         "11111111-2222-3333-4444-555555555555",
		Status:            proto.StatusOffline,
		Background:        []proto.BackgroundTask{{ID: "bg-1", Kind: proto.TaskKindShell}},
		BackgroundWorking: true,
		Subagents:         []proto.Subagent{{ID: "sub-1", Running: true, Status: proto.StatusWorking}},
		Compaction:        &proto.Compaction{State: proto.CompactionRunning},
	}})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	got := rows[0]
	if got.AtWork() || len(got.Background) != 0 || got.BackgroundWorking || got.Compaction != nil {
		t.Fatalf("offline built-in row kept stale live work: %+v", got)
	}
	if len(got.Subagents) != 1 || got.Subagents[0].Running || got.Subagents[0].Status != proto.SubagentStatusCancelled {
		t.Fatalf("offline built-in subagent still running: %+v", got.Subagents)
	}
}
