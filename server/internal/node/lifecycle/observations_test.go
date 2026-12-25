package lifecycle

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBackgroundObservationCarriesTurnAndClassNeverText(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	q, err := New(filepath.Join(t.TempDir(), "journal.json"), func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Hook("agent-1", "UserPromptSubmit", "prompt-attempt", "opaque-runtime-prompt-id", 23, "process-start"); err != nil {
		t.Fatal(err)
	}
	task := proto.BackgroundTask{ID: "task-1", Kind: "shell", StartedAt: at.Add(time.Second),
		Command: "go test ./... --token=example-secret-value", Description: "Run the example suite at example.com"}
	session := proto.Session{SessionID: "agent-1", Launcher: "claude", Status: proto.StatusWorking, Background: []proto.BackgroundTask{task}}
	if err := q.Inventory([]proto.Session{session}); err != nil {
		t.Fatal(err)
	}
	// The turn ends before the inventory sees the task end: the end still names the turn that started it.
	if err := q.Hook("agent-1", "Stop", "stop-attempt", "", 23, "process-start"); err != nil {
		t.Fatal(err)
	}
	ended := task
	end := at.Add(time.Minute)
	ended.EndedAt, ended.Status = &end, "failed"
	session.Background = nil
	session.SetBackgroundEnded([]proto.BackgroundTask{ended})
	if err := q.Inventory([]proto.Session{session}); err != nil {
		t.Fatal(err)
	}
	batch, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var started, finished *proto.LifecycleObservation
	var turn string
	for i, e := range batch.Events {
		switch e.Kind {
		case proto.LifecycleTurnStarted:
			turn = e.Turn
		case proto.LifecycleBackgroundStarted:
			started = &batch.Events[i]
		case proto.LifecycleBackgroundEnded:
			finished = &batch.Events[i]
		}
	}
	if started == nil || finished == nil || turn == "" {
		t.Fatalf("missing events: %+v", batch.Events)
	}
	for _, e := range []*proto.LifecycleObservation{started, finished} {
		if e.Turn != turn || e.Activity != "test" || e.Ref != started.Ref {
			t.Fatalf("background observation lacks turn or class: %+v (turn %s)", e, turn)
		}
	}
	if finished.Outcome != "failed" {
		t.Fatalf("outcome lost: %+v", finished)
	}
	raw, _ := json.Marshal(batch)
	disk := string(raw)
	for _, secret := range []string{"example-secret", "go test", "example suite", "example.com"} {
		if strings.Contains(disk, secret) {
			t.Fatalf("observation contains %q: %s", secret, disk)
		}
	}
}

func TestBackgroundObservationOfOlderTaskHasNoTurnAndUnknownCommandNoClass(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	q, err := New(filepath.Join(t.TempDir(), "journal.json"), func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Hook("agent-1", "UserPromptSubmit", "prompt-attempt", "turn-now", 23, "process-start"); err != nil {
		t.Fatal(err)
	}
	end := at.Add(-time.Minute)
	old := proto.BackgroundTask{ID: "task-old", Kind: "shell", StartedAt: at.Add(-time.Hour), EndedAt: &end, Status: "completed", Command: "./example-script.sh"}
	session := proto.Session{SessionID: "agent-1", Launcher: "claude", Status: proto.StatusWorking}
	session.SetBackgroundEnded([]proto.BackgroundTask{old})
	if err := q.Inventory([]proto.Session{session}); err != nil {
		t.Fatal(err)
	}
	batch, _ := q.Read(proto.LifecycleBatchRequest{})
	n := 0
	for _, e := range batch.Events {
		if e.Kind == proto.LifecycleBackgroundStarted || e.Kind == proto.LifecycleBackgroundEnded {
			n++
			if e.Turn != "" || e.Activity != "" {
				t.Fatalf("an already ended task must not claim the open turn or a class: %+v", e)
			}
		}
	}
	if n != 2 {
		t.Fatalf("expected a pair, got %d", n)
	}
}

func TestBackgroundEndedKeepsUnlistedClosedStatuses(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	for status, want := range map[string]string{"cancelled": "cancelled", "canceled": "cancelled", "interrupted": "interrupted",
		"timed_out": "timed_out", "completed": "completed", "ended": "", "": "", "surprise": ""} {
		q, err := New(filepath.Join(t.TempDir(), "journal.json"), func() time.Time { return at })
		if err != nil {
			t.Fatal(err)
		}
		end := at.Add(-time.Minute)
		task := proto.BackgroundTask{ID: "task-1", Kind: "shell", StartedAt: at.Add(-time.Hour), EndedAt: &end, Status: status}
		session := proto.Session{SessionID: "agent-1", Launcher: "claude", Status: proto.StatusWorking}
		session.SetBackgroundEnded([]proto.BackgroundTask{task})
		if err := q.Inventory([]proto.Session{session}); err != nil {
			t.Fatal(err)
		}
		batch, _ := q.Read(proto.LifecycleBatchRequest{})
		for _, e := range batch.Events {
			if e.Kind == proto.LifecycleBackgroundEnded && e.Outcome != want {
				t.Errorf("status %q: outcome %q, want %q", status, e.Outcome, want)
			}
		}
	}
}

func TestInventoryRecordsTurnStartedAndFinishedWhenFirstSeenWorking(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clock := at
	q, err := New(filepath.Join(t.TempDir(), "journal.json"), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	// A wrapped launcher session first appears in Inventory already StatusWorking (inline first prompt).
	s := proto.Session{
		SessionID: "wrapped-1",
		Launcher:  "claude-wrapped",
		Status:    proto.StatusWorking,
		UpdatedAt: at,
		Rev:       1,
		Facets:    &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-1", StartedAt: at.Add(-2 * time.Second), Open: true}},
	}
	s.SetStartedAt(at.Add(-5 * time.Second))
	if err := q.Inventory([]proto.Session{s}); err != nil {
		t.Fatal(err)
	}
	// A second poll while still working (higher Rev/UpdatedAt) must NOT duplicate turn.started.
	clock = at.Add(5 * time.Second)
	s.UpdatedAt, s.Rev = clock, 4
	if err := q.Inventory([]proto.Session{s}); err != nil {
		t.Fatal(err)
	}
	// Transition to idle emits turn.finished paired to the same turn ID.
	clock = at.Add(15 * time.Second)
	s.Status, s.UpdatedAt, s.Rev, s.Facets = proto.StatusIdle, clock, 7, nil
	if err := q.Inventory([]proto.Session{s}); err != nil {
		t.Fatal(err)
	}
	// Second turn starts working then fails with usage_limit -> emits second turn.started and turn.failed.
	clock = at.Add(30 * time.Second)
	s.Status, s.UpdatedAt, s.Rev = proto.StatusWorking, clock, 8
	s.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-2", StartedAt: clock, Open: true}}
	if err := q.Inventory([]proto.Session{s}); err != nil {
		t.Fatal(err)
	}
	clock = at.Add(35 * time.Second)
	s.Status, s.UpdatedAt, s.Rev, s.Facets, s.TurnErrorKind = proto.StatusIdle, clock, 9, nil, proto.TurnErrorUsageLimit
	if err := q.Inventory([]proto.Session{s}); err != nil {
		t.Fatal(err)
	}

	// Hook-covered session must NOT duplicate turn.started in Inventory, and plain claude/codex stay skipped.
	if err := q.Hook("hooked-1", "UserPromptSubmit", "p1", "native-prompt", 42, "start-42"); err != nil {
		t.Fatal(err)
	}
	if err := q.Inventory([]proto.Session{
		{SessionID: "hooked-1", Launcher: "claude-wrapped", Status: proto.StatusWorking, UpdatedAt: clock},
		{SessionID: "plain-claude", Launcher: "claude", Status: proto.StatusWorking, UpdatedAt: clock},
		{SessionID: "plain-codex", Launcher: "codex", Status: proto.StatusWorking, UpdatedAt: clock},
	}); err != nil {
		t.Fatal(err)
	}

	batch, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var started, finished, failed []proto.LifecycleObservation
	for _, e := range batch.Events {
		switch e.Session {
		case "wrapped-1":
			switch e.Kind {
			case proto.LifecycleTurnStarted:
				started = append(started, e)
			case proto.LifecycleTurnFinished:
				finished = append(finished, e)
			case proto.LifecycleTurnFailed:
				failed = append(failed, e)
			}
		case "hooked-1":
			if e.Kind == proto.LifecycleTurnStarted && e.Source == "inventory" {
				t.Fatalf("inventory duplicated hook turn.started: %+v", e)
			}
		case "plain-claude", "plain-codex":
			if e.Kind == proto.LifecycleTurnStarted {
				t.Fatalf("%s unexpectedly emitted inventory turn.started: %+v", e.Session, e)
			}
		}
	}
	if len(started) != 2 || len(finished) != 1 || len(failed) != 1 {
		t.Fatalf("wrapped-1 counts: started=%d finished=%d failed=%d (all=%+v)", len(started), len(finished), len(failed), batch.Events)
	}
	if started[0].Turn == "" || started[0].Turn != finished[0].Turn || !started[0].At.Equal(at.Add(-2*time.Second)) {
		t.Fatalf("first turn mismatch: started=%+v finished=%+v", started[0], finished[0])
	}
	if started[1].Turn == "" || started[1].Turn == started[0].Turn || failed[0].Turn != started[1].Turn {
		t.Fatalf("second turn mismatch: started=%+v failed=%+v", started[1], failed[0])
	}
}
