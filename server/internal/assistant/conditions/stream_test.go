package conditions

import (
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func linkProbe() Probe {
	return Probe{ConditionProbe: proto.ConditionProbe{Kind: "command", Command: "delivery_link", Pointer: "/artifact",
		Args: []string{"pull_request", "7", "https://code.example.com/team/repo/pull/7"}}, Machine: "node"}
}

func TestAnErroredLeaseOwnerIsReleasedAfterTheGraceAndARetryingOneIsNot(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	h.failed = map[string]time.Time{}
	d := New(deps)
	acquire := func(session string) Lease {
		l, err := d.Acquire(t.Context(), Ref{Machine: "node", Session: session}, assistantwire.ResourceRequest{Key: "screen", Mode: "exclusive"}, time.Hour, 2*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	crashed, next := acquire("crashed"), acquire("next")
	// A transient failure under automatic retry reports no failure: the lease stays however long it takes.
	c.advance(10 * time.Minute)
	step(t, d)
	if got := d.Leases(t.Context(), "screen", ""); len(got) != 2 || got[0].ID != crashed.ID || got[0].State != held {
		t.Fatalf("a retrying owner lost its lease: %+v", got)
	}
	h.failed["crashed"] = c.at
	c.advance(OwnerFailureGrace - time.Second)
	step(t, d)
	if got := d.Leases(t.Context(), "screen", ""); got[0].ID != crashed.ID {
		t.Fatalf("released inside the grace: %+v", got)
	}
	c.advance(time.Second)
	step(t, d)
	step(t, d)
	got := d.Leases(t.Context(), "screen", "")
	if len(got) != 1 || got[0].ID != next.ID || got[0].State != held {
		t.Fatalf("after the grace: %+v", got)
	}
	if len(h.wakes) != 1 || h.wakes[0].Owner.Session != "next" {
		t.Fatalf("the next waiter was not granted once: %+v", h.wakes)
	}
}

func TestAStreamWatchOutlivesItsOwnerAndReportsEachDistinctStateUntilTerminal(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	h.terminated, h.terminal = "", `{"state":"merged"}`
	d := New(deps)
	open := proto.ConditionSample{State: "exit:0", Matched: true, Value: `{"state":"open"}`}
	h.sample = open
	isOpen := func(s proto.ConditionSample) bool { return s.Value != h.terminal }
	label := "https://code.example.com/team/repo/pull/7"
	if ok, err := d.Stream(t.Context(), Ref{Machine: "node", Todo: "done-todo"}, linkProbe(), 7*24*time.Hour, label, isOpen); !ok || err != nil {
		t.Fatalf("registered %v, %v", ok, err)
	}
	if ok, err := d.Stream(t.Context(), Ref{Machine: "node", Todo: "done-todo"}, linkProbe(), 7*24*time.Hour, label, isOpen); ok || err != nil {
		t.Fatalf("a watched link was watched twice: %v, %v", ok, err)
	}
	h.checks = 0
	// An unchanged artefact is probed on its own pace and reported never.
	h.sample = open
	for range 3 {
		c.advance(streamEvery)
		step(t, d)
	}
	if len(h.observed) != 0 || h.checks != 3 {
		t.Fatalf("unchanged: observed=%v checks=%d", h.observed, h.checks)
	}
	if listed := d.Watches(t.Context(), Ref{}, "done-todo"); len(listed) != 0 {
		t.Fatalf("a system watch was listed as the to-do's: %+v", listed)
	}
	h.sample.Value = `{"state":"open","review":"approved"}`
	c.advance(streamEvery)
	step(t, d)
	step(t, d)
	step(t, d)
	if len(h.observed) != 1 || h.observed[0].Value != h.sample.Value {
		t.Fatalf("change reported %d times: %+v", len(h.observed), h.observed)
	}
	d = New(deps) // a restart neither repeats nor loses the watch
	c.advance(streamEvery)
	step(t, d)
	if len(h.observed) != 1 || len(d.streamWatches(t.Context(), label)) != 1 {
		t.Fatalf("after restart: observed=%v", h.observed)
	}
	h.sample.Value = `{"state":"merged"}`
	c.advance(streamEvery)
	step(t, d)
	step(t, d)
	if len(h.observed) != 2 || len(d.streamWatches(t.Context(), label)) != 0 {
		t.Fatalf("merged did not end the watch: observed=%v", h.observed)
	}
}

func TestAStreamWatchEndsAtItsDeadlineAndAProbeFailureIsNoChange(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	d := New(deps)
	open := proto.ConditionSample{State: "exit:0", Matched: true, Value: `{"state":"open"}`}
	h.sample = open
	if ok, err := d.Stream(t.Context(), Ref{Machine: "node", Todo: "done-todo"}, linkProbe(), time.Hour, "link", func(proto.ConditionSample) bool { return true }); !ok || err != nil {
		t.Fatalf("registered %v, %v", ok, err)
	}
	c.advance(streamEvery)
	step(t, d)
	c.advance(time.Hour)
	step(t, d)
	if len(h.observed) != 0 || len(d.streamWatches(t.Context(), "link")) != 0 {
		t.Fatalf("deadline: observed=%v", h.observed)
	}
}

func TestOnlyTheManagerMayAddBoundedProbeArguments(t *testing.T) {
	t.Parallel()
	p := linkProbe()
	if err := Validate(p, time.Hour); err == nil {
		t.Fatal("a session's probe carried arguments")
	}
	if err := ValidateStream(p, time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"--exec=x"}, {""}, {"a\nb"}, make([]string, maxStreamArgs+1)} {
		p.Args = bad
		if ValidateStream(p, time.Hour) == nil {
			t.Fatalf("accepted arguments %q", bad)
		}
	}
}

func TestASubjectThatIsNotLiveOrCannotBeProbedIsNotWatched(t *testing.T) {
	t.Parallel()
	deps, h, _ := fixture()
	d := New(deps)
	h.sample = proto.ConditionSample{State: "exit:0", Value: `{"state":"merged"}`}
	ok, err := d.Stream(t.Context(), Ref{Machine: "node", Todo: "done-todo"}, linkProbe(), time.Hour, "link",
		func(s proto.ConditionSample) bool { return s.Value == `{"state":"open"}` })
	if ok || err != nil || len(d.streamWatches(t.Context(), "link")) != 0 {
		t.Fatalf("a terminal subject was watched: %v, %v", ok, err)
	}
	h.probeErr = errors.New("probe is not configured on this node")
	ok, err = d.Stream(t.Context(), Ref{Machine: "node", Todo: "done-todo"}, linkProbe(), time.Hour, "link", func(proto.ConditionSample) bool { return true })
	if ok || err == nil || len(d.streamWatches(t.Context(), "link")) != 0 {
		t.Fatalf("an unconfigured probe was watched: %v, %v", ok, err)
	}
}
