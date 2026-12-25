package commandinput

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeStore struct {
	outcomes map[string]string
}

func (s *fakeStore) InteractionOutcome(_ context.Context, id string) (string, *proto.Resolution, error) {
	return s.outcomes[id], nil, nil
}

func sampleCard(id, task string, expires time.Time) proto.Interaction {
	input, _ := json.Marshal(proto.CommandInput{
		Command: "example-cli login",
		Task:    task,
		Prompt:  "Password:",
		Output:  "Authenticating...",
		Masked:  true,
	})
	return proto.Interaction{
		ID:        id,
		MachineID: "box",
		SessionID: "s1",
		Kind:      proto.IxPermission,
		ToolName:  proto.CommandInputTool,
		ToolInput: input,
		Fields:    []proto.Field{{Key: proto.CommandInputField, Label: "Password:", Secret: true}},
		ExpiresAt: expires,
	}
}

func TestLegacyCommandInputRequiresAPrompt(t *testing.T) {
	t.Parallel()
	tracker := New(Dependencies{})
	card := sampleCard("ci_live", "task-1", time.Time{})
	for _, line := range []string{"a90bdcf6ef5c: Verifying Checksum", "Pulling image layers:", "", "[sudo] password for example:", "Enter OTP:", "Continue? [y/N]"} {
		var err error
		card.ToolInput, err = json.Marshal(proto.CommandInput{Command: "sudo docker pull example.com/image", Prompt: line})
		if err != nil {
			t.Fatal(err)
		}
		want := line == "[sudo] password for example:" || line == "Enter OTP:" || line == "Continue? [y/N]"
		if got := !tracker.ShouldSkipListed(t.Context(), card, nil); got != want {
			t.Errorf("legacy line %q creates card = %v, want %v", line, got, want)
		}
	}
}

func TestShouldSkipListedRejectsTerminalAndExpiredCommandInputs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)
	clk := &fakeClock{now: now}
	st := &fakeStore{outcomes: map[string]string{
		"ci_resolved":  "resolved",
		"ci_dismissed": "dismissed",
		"ci_expired":   "expired",
		"ci_failed":    "failed",
		"ci_cancelled": "cancelled",
		"ci_pending":   "pending",
		"cxq_done":     "resolved",
		"clq_done":     "resolved",
		"cxa_repeat":   "resolved",
	}}
	tr := New(Dependencies{
		Store: func() OutcomeStore { return st },
		Clock: clk,
	})

	ctx := context.Background()
	future := now.Add(time.Hour)

	for _, id := range []string{"ci_resolved", "ci_dismissed", "ci_expired", "ci_failed"} {
		if !tr.ShouldSkipListed(ctx, sampleCard(id, "task-7", future), nil) {
			t.Errorf("%s: expected terminal command_input card to be skipped", id)
		}
	}
	for _, id := range []string{"ci_cancelled", "ci_pending", "ci_fresh"} {
		if tr.ShouldSkipListed(ctx, sampleCard(id, "task-7", future), nil) {
			t.Errorf("%s: expected live/cancelled command_input card to remain allowed", id)
		}
	}
	if !tr.ShouldSkipListed(ctx, sampleCard("ci_past", "task-7", now.Add(-time.Second)), nil) {
		t.Error("expected expired command_input card to be skipped")
	}
	if !tr.ShouldSkipListed(ctx, proto.Interaction{ID: "cxq_done", Kind: proto.IxQuestion}, nil) {
		t.Error("expected already-resolved cxq_ question to be skipped")
	}
	if !tr.ShouldSkipListed(ctx, proto.Interaction{ID: "clq_done", Kind: proto.IxQuestion}, nil) {
		t.Error("expected already-resolved clq_ question to be skipped")
	}
	if tr.ShouldSkipListed(ctx, proto.Interaction{ID: "cxa_repeat", Kind: proto.IxPermission}, nil) {
		t.Error("repeatable cxa_ approval must not be skipped")
	}
}

func TestMarkEndedRemembersAndPrunesByClock(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)
	clk := &fakeClock{now: now}
	tr := New(Dependencies{Clock: clk, Retention: time.Hour})

	card := sampleCard("ci_mem", "task-7", now.Add(4*time.Hour))
	if tr.ShouldSkipListed(context.Background(), card, nil) {
		t.Fatal("fresh card should not be skipped before MarkEnded")
	}
	tr.MarkEnded(card.ID)
	if !tr.ShouldSkipListed(context.Background(), card, nil) {
		t.Fatal("card marked ended in memory must be skipped")
	}
	clk.Advance(time.Hour + time.Second)
	if tr.ShouldSkipListed(context.Background(), card, nil) {
		t.Fatal("in-memory mark should expire after retention window")
	}
}

func TestTaskEndedAndEndedPendingDetectOfflineAndFinishedTasks(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)
	clk := &fakeClock{now: now}
	tr := New(Dependencies{Clock: clk})

	live := sampleCard("ci_live", "task-10", now.Add(time.Hour))
	killed := sampleCard("ci_killed", "task-11", now.Add(time.Hour))
	facetDone := sampleCard("ci_facet", "task-12", now.Add(time.Hour))
	expired := sampleCard("ci_expired", "task-10", now.Add(-time.Minute))

	sess := proto.Session{
		SessionID:  "s1",
		Status:     proto.StatusIdle,
		Background: []proto.BackgroundTask{{ID: "conv-1/task-10", Kind: "shell"}},
		Facets: &proto.SessionFacets{
			BackgroundTasks: &proto.BackgroundTaskSnapshot{
				Items: []proto.BackgroundTaskItem{
					{ID: "conv-1/task-12", Status: proto.BackgroundTaskStatusStopped},
				},
			},
		},
	}
	sess.SetBackgroundEnded([]proto.BackgroundTask{{ID: "conv-1/task-11", Status: "stopped"}})

	if TaskEnded(live, sess) {
		t.Error("running background task must not be treated as ended")
	}
	if !TaskEnded(killed, sess) {
		t.Error("task in BackgroundEnded must be treated as ended")
	}
	if !TaskEnded(facetDone, sess) {
		t.Error("stopped task in Facets.BackgroundTasks must be treated as ended")
	}
	offline := proto.Session{SessionID: "s1", Status: proto.StatusOffline}
	if !TaskEnded(live, offline) {
		t.Error("offline session must end command_input cards")
	}

	got := tr.EndedPending([]proto.Interaction{live, killed, facetDone, expired}, []proto.Session{sess})
	want := map[string]string{
		"ci_killed":  "cancelled",
		"ci_facet":   "cancelled",
		"ci_expired": "expired",
	}
	if len(got) != len(want) {
		t.Fatalf("EndedPending = %+v, want %v", got, want)
	}
	for _, item := range got {
		if want[item.ID] != item.Status {
			t.Errorf("EndedPending[%s] = %q, want %q", item.ID, item.Status, want[item.ID])
		}
	}
}

func TestCardErrorAndPromptChanged(t *testing.T) {
	t.Parallel()
	card := Card(i18n.En, sampleCard("ci_fmt", "task-7", time.Now().UTC().Add(time.Hour)))
	if card.ToolTitle != "Command input" || len(card.Fields) != 1 || !card.Fields[0].Secret || card.Fields[0].Optional {
		t.Fatalf("unexpected formatted card: %+v", card)
	}
	promptErr := &rpc.Error{Code: screen.PromptChanged, Message: "moved on"}
	if !IsPromptChanged(Error(promptErr)) {
		t.Fatal("prompt_changed error must pass through unchanged")
	}
	var msg *i18n.Message
	if err := Error(&rpc.Error{Code: "command_input_unreachable", Message: "raw"}); !errors.As(err, &msg) || msg.Key != "command-input.unreachable" {
		t.Fatalf("unreachable error = %v", err)
	}
}
