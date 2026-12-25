package supervision

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestADueCheckOfAProgressingWorkerStaysSilentUntilTheCap(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := base.Add(3 * time.Hour)
	for _, c := range []struct {
		name      string
		expect    int
		silentFor time.Duration
		defers    int
		edit      func(*proto.Session)
		reason    string
		next      time.Duration // from now; 0: it wakes
	}{
		{name: "no estimate", silentFor: 12 * time.Minute, defers: 1, reason: "healthy_working", next: DefaultLivenessStep},
		{name: "far past a short estimate", expect: 5, silentFor: 100 * time.Minute, defers: 10, reason: "healthy_working", next: MinLivenessStep},
		{name: "a long estimate", expect: 120, silentFor: time.Hour, defers: 2, reason: "healthy_working", next: MaxLivenessStep},
		{name: "the last step ends at the cap", expect: 120, silentFor: SilentDeferCap - 5*time.Minute, defers: 5, reason: "healthy_working", next: 5 * time.Minute},
		{name: "at the cap", expect: 120, silentFor: SilentDeferCap, defers: 5, reason: "silent_defer_cap"},
		{name: "a stale heartbeat wakes at once", silentFor: time.Minute, defers: 1,
			edit: func(c *proto.Session) { c.UpdatedAt = now.Add(-LivenessStaleAfter - time.Second) }, reason: "heartbeat_stale"},
		{name: "a stalled sequence wakes at once", silentFor: time.Minute, defers: 1,
			edit: func(c *proto.Session) { c.Rev = 20 }, reason: "seq_stalled"},
		{name: "a worker error wakes at once", silentFor: time.Minute, defers: 1,
			edit: func(c *proto.Session) { c.TurnError = "upstream failed" }, reason: "worker_error"},
	} {
		worker := proto.Session{MachineID: "box", SessionID: "w1", Status: proto.StatusWorking, State: proto.StateWorking, Rev: 30, UpdatedAt: now.Add(-time.Minute)}
		if c.edit != nil {
			c.edit(&worker)
		}
		prev := SnapshotLiveness([]proto.Session{{MachineID: "box", SessionID: "w1", Rev: 20, UpdatedAt: base}}, base)
		prev.DeferCount, prev.FirstDefer = c.defers, now.Add(-c.silentFor)
		d := EvaluateLiveness(LivenessInput{Now: now, CheckArmedAt: base, ExpectMinutes: c.expect, NextCheckAt: now, ExpectedAgents: 1,
			Sessions: []proto.Session{worker}, Previous: prev})
		if d.Defer != (c.next > 0) || d.Reason != c.reason || d.Defer && !d.NextCheckAt.Equal(now.Add(c.next)) {
			t.Errorf("%s: %+v, want %s and the next check in %s", c.name, d, c.reason, c.next)
		}
	}
}

func TestASupervisorAgentsNextCheckHasAFloorFromTheEstimate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name   string
		expect int
		ask    time.Duration
		want   time.Duration
	}{
		{"no estimate", 0, 5 * time.Minute, DefaultLivenessStep},
		{"a short task", 12, 2 * time.Minute, MinLivenessStep},
		{"a long task", 120, 15 * time.Minute, MaxLivenessStep},
		{"a check past the floor stays", 40, 45 * time.Minute, 45 * time.Minute},
	} {
		at, note := FloorCheckIn(now.Add(c.ask), now, c.expect)
		if !at.Equal(now.Add(c.want)) {
			t.Errorf("%s: next check at %s, want %s", c.name, at, now.Add(c.want))
		}
		if floored := c.want != c.ask; floored != (note != "") || floored && !strings.Contains(note, "wakes you at once") {
			t.Errorf("%s: note %q", c.name, note)
		}
	}
}

func TestADueCheckSaysWhatMovedSinceTheLastLook(t *testing.T) {
	t.Parallel()
	look := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := look.Add(25 * time.Minute)
	state := SnapshotLiveness([]proto.Session{{MachineID: "box", SessionID: "w1", Rev: 10, OutputTokens: 100, UpdatedAt: look}}, look)
	worker := proto.Session{MachineID: "box", SessionID: "w1", Status: proto.StatusWorking, State: proto.StateWorking, Rev: 30, OutputTokens: 900, UpdatedAt: now.Add(-2 * time.Minute)}
	// A silent deferral moves the samples on; the look stays where the supervisor left it.
	d := EvaluateLiveness(LivenessInput{Now: look.Add(10 * time.Minute), CheckArmedAt: look,
		NextCheckAt: look.Add(10 * time.Minute), ExpectedAgents: 1, Sessions: []proto.Session{worker}, Previous: state})
	if !d.Defer || !d.NextState.LookAt.Equal(look) || d.NextState.Look["box/w1"].Seq != 10 {
		t.Fatalf("deferral = %+v, want the look kept", d)
	}
	moved := look.Add(5 * time.Minute)
	criteria := []db.TodoCriterion{{Criterion: "Build passes", State: "met", At: &moved}, {Criterion: "Docs updated", State: "pending"}}
	got := LookDelta(d.NextState, []proto.Session{worker}, criteria, now)
	if got == nil || got.Since != "25m" || got.Entries != 20 || got.Tokens != 800 || got.Active != "2m" || !slices.Equal(got.Moved, []int{1}) {
		t.Fatalf("delta = %+v", got)
	}
	if LookDelta(nil, []proto.Session{worker}, criteria, now) != nil {
		t.Fatal("a check with no recorded look invented one")
	}
	older := &LivenessState{Samples: map[string]LivenessSample{"box/w1": {Seq: 25}}, CheckedAt: look}
	if got := LookDelta(older, []proto.Session{worker}, nil, now); got == nil || got.Entries != 5 {
		t.Fatalf("a state an older build kept = %+v, want its samples as the look", got)
	}
}
