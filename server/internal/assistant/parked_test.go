package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// waitingPark is a complete wait: the task waits for someone, with no source, for three days.
func waitingPark() map[string]any {
	return map[string]any{"wait": map[string]any{"for": "The design team has to pick the icon set first", "until": "3d"}}
}

// seedLegacyPark records an old park directly in the persisted supervision ledger. Legacy owner_priority rows remain
// readable, but new task_review admissions must use needs_user for an owner decision.
func seedLegacyPark(t *testing.T, s *Service, id, reason, waitingOn, until string) {
	t.Helper()
	at := time.Now().UTC()
	deadline, err := parseParkUntil(until, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSupervision(context.Background(), id, func(v *Supervision) bool {
		v.State = reviewParked
		v.Reviews = append(v.Reviews, TaskReview{At: at, Verdict: reviewParked, Reason: reason, Until: deadline, WaitingOn: waitingOn, Parks: 1})
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

// A wait is refused without each thing it has to say: the refusal names what is missing, and the task is left as it was.
func TestWaitIsRefusedWithoutEachRequiredField(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	for _, tc := range []struct {
		name string
		drop func(map[string]any)
		want string
	}{
		{"no for", func(w map[string]any) { delete(w, "for") }, "wait.for (what or whom it waits for)"},
		{"a blank for", func(w map[string]any) { w["for"] = "  " }, "wait.for (what or whom it waits for)"},
		{"no until", func(w map[string]any) { delete(w, "until") }, "wait.until (3d, 36h or an RFC 3339 time)"},
		{"an until that is no time", func(w map[string]any) { w["until"] = "soon" }, `until "soon": give a duration`},
		{"an until past 30 days", func(w map[string]any) { w["until"] = "31d" }, "must be between 1 minute and 30 days"},
		{"an until that passed", func(w map[string]any) { w["until"] = "2020-01-01T00:00:00Z" }, "must be between 1 minute and 30 days"},
	} {
		args := waitingPark()
		tc.drop(args["wait"].(map[string]any))
		_, err := reviewErr(s, todo.ID, args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to name %q", tc.name, err, tc.want)
		}
		if v := todoNow(s, todo.ID).Supervision; v.State != "" || len(v.Reviews) != 0 {
			t.Fatalf("%s: the ledger changed: %+v", tc.name, v)
		}
	}
	// Everything missing is named at once.
	_, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{}})
	if err == nil || !strings.Contains(err.Error(), "wait.for (") || !strings.Contains(err.Error(), "wait.until (") {
		t.Fatalf("err = %v", err)
	}
	// Only the task's supervisor waits on it, as for the other verbs.
	args := waitingPark()
	args["todo_id"] = todo.ID
	raw, _ := json.Marshal(args)
	if _, err := s.runTool(context.Background(), "server", "conv2", "task_review", raw); err == nil ||
		!strings.Contains(err.Error(), "was not handed out from this conversation") {
		t.Fatalf("another conversation parked it: %v", err)
	}
}

// until: a duration that may count days, an RFC 3339 time, or nothing (a day).
func TestParkUntil(t *testing.T) {
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	for raw, want := range map[string]time.Duration{"": 24 * time.Hour, "3d": 72 * time.Hour, "2d12h": 60 * time.Hour, "36h": 36 * time.Hour,
		"90m": 90 * time.Minute, "30d": 30 * 24 * time.Hour, "2026-11-14T09:00:00+08:00": 88 * time.Hour} {
		at, err := parseParkUntil(raw, now)
		if err != nil || !at.Equal(now.Add(want)) {
			t.Errorf("%q: %v, %v; want %v", raw, at, err, now.Add(want))
		}
	}
	for _, raw := range []string{"soon", "d", "-1d", "3d-1h", "30d1m", "10s", "2026-11-14"} {
		if at, err := parseParkUntil(raw, now); err == nil {
			t.Errorf("%q was taken as %v", raw, at)
		}
	}
}

// A parked task stays open and is nobody's to answer: its state and what it waits for are on the to-do, nothing asks
// the owner, and none of the signals that say work stopped are raised while it is parked.

// Parking also silences a stop the turn ledger had not told yet. The replay must acknowledge that obsolete signal,
// not emit it on every later sweep; without parking, the same untold ledger entry is the control and still replays.

// At its time a parked task comes back to its supervisor once: not before, not a second time, not again after a
// restart once a message carried it, and not lost by a restart before one did.

// Parked again and again with no agent turn in between is the old habit under a new name: three re-parks are taken,
// the fourth is refused with the count; an agent turn starts the count again.

// A parked task whose agent starts a turn again is parked no longer and is supervised as before: the signals it was
// spared come back, and its time no longer brings it up.

// Only a task parked for the owner's priority call concerns the owner: the daily digest lists it with its reason, and
// it is still not in their Needs you.
func TestDigestListsATaskParkedForTheOwnersPriorityCall(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	ctx := context.Background()
	now := time.Now().Add(time.Minute)
	digest := func() []prompts.BriefTask {
		open, _ := s.briefDigest(ctx, now, now.Add(-time.Hour), time.UTC)
		return open
	}
	if open := digest(); len(open) != 0 {
		t.Fatalf("digest before = %+v", open)
	}
	if _, err := reviewErr(s, todo.ID, waitingPark()); err != nil {
		t.Fatal(err)
	}
	if open := digest(); len(open) != 0 {
		t.Fatalf("a task parked for someone else is in the owner's digest: %+v", open)
	}
	seedLegacyPark(t, s, todo.ID, "Whether this goes ahead of the billing work", parkOwnerPriority, "7d")
	open := digest()
	if len(open) != 1 || open[0].Parked != "Whether this goes ahead of the billing work" || open[0].Decide || open[0].Need != "" {
		t.Fatalf("digest = %+v", open)
	}
	facts := prompts.RenderBriefFacts(prompts.BriefFacts{Card: true, Hours: 12, Briefs: open})
	if !strings.Contains(facts, "; parked, waiting for the user to set the priority: Whether this goes ahead of the billing work") || strings.Contains(facts, "waiting for the user's decision") {
		t.Fatalf("the facts do not say it:\n%s", facts)
	}
	if ask := listedAsk(t, s, todo.ID); ask != nil {
		t.Fatalf("it asks the owner: %v", ask)
	}
	cur := todoNow(s, todo.ID)
	if v := projectedView(listedTodo{Todo: cur}, time.Now()); v.Section == assistantwire.TodoListSectionNeedsYou {
		t.Fatalf("filed as waiting on the owner: %+v", v)
	}
}

// The supervision message for a parked task whose time came, and the briefing's line for one parked for the owner's
// priority call, as they are read.
