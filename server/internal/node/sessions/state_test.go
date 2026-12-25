package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeClock struct{ at time.Time }

func (c *fakeClock) Now() time.Time { return c.at }

func TestLegacyLoadKeepsLocalEditsAndIgnoresObservations(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sessions.json")
	legacy := `{"sessions":{
		"edited":{"launcher":"old","cwd":"/legacy"},
		"retained":{"launcher":"claude","cwd":"/project","pending_handoff":{"text":"handoff","from":"codex","to":"claude"}},
		"observed":{"ultracode_process":{"since":"2026-01-01T00:00:00Z","value":true}}
	}}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	state := New(Dependencies{Clock: &fakeClock{}}).State()
	state.BeginLoad()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := state.Loaded(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("loading ignored cancellation: %v", err)
	}
	state.Put("edited", Record{Launcher: "current"})
	state.Merge(ReadLegacyState(path, t.Logf))
	state.EndLoad()
	if err := state.Loaded(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, loading := state.Snapshot()
	if loading || len(rows) != 2 || rows["edited"].Launcher != "current" {
		t.Fatalf("unexpected loaded records: %v, loading=%v", rows, loading)
	}
	if row := rows["retained"]; row.Cwd != "/project" || row.PendingHandoff == nil || row.PendingHandoff.Text != "handoff" {
		t.Fatalf("legacy handoff was lost: %+v", row)
	}
}

func TestRunningClearsStopAndCoalescesWrites(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{at: time.Unix(2000, 0)}
	state := New(Dependencies{Clock: clock}).State()
	var writes []Record
	state.SetPersistence(func(_ string, row Record) { writes = append(writes, row) })
	state.Put("session", Record{Launcher: "claude"})
	state.Stopped("session", proto.StopIdle, true)
	state.RecordRunning("session")
	state.RecordRunning("session")
	if len(writes) != 3 {
		t.Fatalf("writes = %d, want 3", len(writes))
	}
	stopped, running := writes[1], writes[2]
	if stopped.StopCause != proto.StopIdle || !stopped.ResumeRequired || running.StopCause != proto.StopUnknown ||
		running.ResumeRequired || running.StopCauseAt <= stopped.StopCauseAt || running.RanAt != clock.Now().Unix() {
		t.Fatalf("stop provenance did not make a monotonic transition: %+v, %+v", stopped, running)
	}
	clock.at = clock.at.Add(RunningWriteInterval)
	state.RecordRunning("session")
	if len(writes) != 4 || writes[3].RanAt != clock.Now().Unix() {
		t.Fatalf("running timestamp was not renewed: %v", writes)
	}
}
