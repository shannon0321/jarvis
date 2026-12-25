package projection

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// halted is a to-do Main supervises whose one Agent ended its turn a minute ago without a word of what comes next.
func halted(change ...func(*Facts)) Facts {
	ended := testNow.Add(-time.Minute)
	f := Facts{ID: "todo_x", Title: "x", Origin: "conv_main", CreatedAt: testNow.Add(-time.Hour), UpdatedAt: testNow.Add(-time.Hour),
		Agents:      []Agent{{MachineID: "m", SessionID: "s", Title: "worker"}},
		Supervision: &Supervision{Supervisor: "conv_main", UpdatedAt: testNow.Add(-time.Hour)},
		Sessions:    []proto.Session{{MachineID: "m", SessionID: "s", Status: proto.StatusIdle, State: proto.StateUnread, UpdatedAt: ended, StateSince: ended, CompletedAt: &ended}}}
	for _, c := range change {
		c(&f)
	}
	return f
}

func looksIn(d time.Duration) func(*Facts) {
	return func(f *Facts) { at := testNow.Add(d); f.Supervision.NextCheckAt = &at }
}

func ended(ago time.Duration) func(*Facts) {
	return func(f *Facts) {
		at := testNow.Add(-ago)
		f.Sessions[0].CompletedAt, f.Sessions[0].UpdatedAt = &at, at
	}
}

// parkedOnCI parked the to-do ago to wait for CI until an hour from now.
func parkedOnCI(ago time.Duration) func(*Facts) {
	return func(f *Facts) {
		until := testNow.Add(time.Hour)
		f.Supervision.State, f.Supervision.Parked = reviewParked, &Parked{Label: "CI", Until: until, WaitingOn: parkExternalEvent}
		f.Supervision.Reviews = append(f.Supervision.Reviews, Review{Verdict: reviewParked, At: testNow.Add(-ago)})
	}
}

// wokeFor has the Agent at work since ago, on its own (woke) or not.
func wokeFor(ago time.Duration, woke bool) func(*Facts) {
	return func(f *Facts) {
		s := &f.Sessions[0]
		s.Status, s.State, s.StateSince, s.UpdatedAt, s.CompletedAt, s.WokeByTask = proto.StatusWorking, proto.StateWorking, testNow.Add(-ago), testNow.Add(-ago), nil, woke
	}
}

func TestWhatAnOpenTodoWaitsFor(t *testing.T) {
	until := testNow.Add(time.Hour)
	lead := func(f *Facts) {
		f.Agents = append(f.Agents, Agent{MachineID: "m", SessionID: "lead", Source: sourceLeader})
		f.Sessions = append(f.Sessions, proto.Session{MachineID: "m", SessionID: "lead", Status: proto.StatusWorking, State: proto.StateWorking})
	}
	for _, c := range []struct {
		name            string
		f               Facts
		section, reason string
		wait            *assistantwire.TodoWait
	}{
		{"nobody looks again", halted(), assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonFinishedUnseen, nil},
		{"Main looks again", halted(looksIn(time.Hour)), assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonCheckAhead,
			&assistantwire.TodoWait{Kind: "check", Who: "main", Until: until}},
		{"Main's look is due and late by four minutes", halted(looksIn(-4 * time.Minute)), assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonCheckAhead,
			&assistantwire.TodoWait{Kind: "check", Who: "main", Until: testNow.Add(-4 * time.Minute)}},
		{"nobody came at the time set", halted(looksIn(-5 * time.Minute)), assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonFinishedUnseen, nil},
		{"the supervisor Agent that would look is gone", halted(looksIn(time.Hour), func(f *Facts) { f.Supervision.Supervisor, f.SupervisorGone = "m/gone", true }),
			assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonFinishedUnseen, nil},
		{"the owner put it off", halted(looksIn(time.Hour), func(f *Facts) {
			f.Sessions[0].State = proto.StateIdle
			at := testNow.Add(48 * time.Hour)
			f.SomedayUntil = &at
		}),
			assistantwire.TodoListSectionSomeday, assistantwire.TodoReasonDeferred, nil},
		{"parked on nothing but the time", halted(func(f *Facts) {
			f.Supervision.State, f.Supervision.Parked = reviewParked, &Parked{Reason: "look at the numbers", Until: until, WaitingOn: parkDate}
		}), assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonParked, &assistantwire.TodoWait{Kind: "check", Who: "main", Until: until}},
		{"a watch holds it", halted(looksIn(time.Hour), func(f *Facts) { f.Watched, f.WatchedWhat = true, "build.log" }),
			assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonSomeoneElse, &assistantwire.TodoWait{Kind: "outside", What: "build.log"}},
		{"a pull request, before anybody looks", halted(looksIn(time.Hour), func(f *Facts) {
			f.PRURL, f.PRStatus = "https://example.com/r/pull/7/", &PRStatus{URL: "https://example.com/r/pull/7", State: prOpen, CheckedAt: testNow}
		}), assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonPrOpen, &assistantwire.TodoWait{Kind: "outside", What: "PR #7"}},
		{"its supervisor Agent alone works on it", Facts{ID: "todo_r", Origin: "conv_main", Agents: []Agent{{MachineID: "m", SessionID: "lead", Source: sourceLeader}},
			Sessions: []proto.Session{{MachineID: "m", SessionID: "lead", Status: proto.StatusWorking, State: proto.StateWorking}}},
			assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, nil},
		{"its supervisor Agent looks at what the other did", halted(looksIn(time.Hour), lead), assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonCheckAhead,
			&assistantwire.TodoWait{Kind: "check", Who: "main", Until: until}},
		{"parked, and its Agent looks around on its own", halted(parkedOnCI(10*time.Minute), wokeFor(30*time.Second, true)),
			assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonParked, &assistantwire.TodoWait{Kind: "outside", What: "CI", Until: until, Since: testNow.Add(-10 * time.Minute)}},
		{"parked while its Agent was already at it", halted(parkedOnCI(time.Minute), wokeFor(5*time.Minute, true)),
			assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, nil},
		{"parked, and a message set its Agent to work", halted(parkedOnCI(10*time.Minute), wokeFor(30*time.Second, false)),
			assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, nil},
	} {
		v := View(c.f, testNow)
		if v.Section != c.section || v.Reason != c.reason || (v.Wait == nil) != (c.wait == nil) || v.Wait != nil && *v.Wait != *c.wait {
			t.Errorf("%s: %s, %s, waits %+v; want %s, %s, %+v", c.name, v.Section, v.Reason, v.Wait, c.section, c.reason, c.wait)
		}
	}
}

// An Agent that wakes itself ends a turn many times within one piece of work. A stop that says nothing of what comes next
// is believed after SettleFor; one that does say it, and one whose work is in, at once.
func TestAStopIsBelievedAfterAWhile(t *testing.T) {
	timer := func(f *Facts) {
		f.Sessions[0].Wait = &proto.SessionWait{Kind: assistantwire.TodoWaitKindTimer, Until: testNow.Add(time.Minute)}
	}
	for _, c := range []struct {
		name   string
		f      Facts
		reason string
	}{
		{"a moment ago", halted(looksIn(time.Hour), ended(3*time.Second)), assistantwire.TodoReasonAgentRunning},
		{"nearly long enough", halted(looksIn(time.Hour), ended(SettleFor-time.Second)), assistantwire.TodoReasonAgentRunning},
		{"long enough", halted(looksIn(time.Hour), ended(SettleFor)), assistantwire.TodoReasonCheckAhead},
		{"by a clock that is ahead", halted(looksIn(time.Hour), ended(-time.Minute)), assistantwire.TodoReasonCheckAhead},
		{"it set a timer", halted(looksIn(time.Hour), ended(3*time.Second), timer), assistantwire.TodoReasonTimer},
		{"its work is in", halted(ended(3*time.Second), func(f *Facts) { f.Supervision.State = reviewPending }), assistantwire.TodoReasonFinishedUnseen},
	} {
		if v := View(c.f, testNow); v.Reason != c.reason {
			t.Errorf("%s: %s, want %s", c.name, v.Reason, c.reason)
		}
	}
	f := halted(looksIn(time.Hour), ended(5*time.Second))
	if v, want := View(f, testNow), testNow.Add(SettleFor-5*time.Second); !v.NextChangeAt.Equal(want) {
		t.Errorf("the view changes at %v, want %v", v.NextChangeAt, want)
	}
	if at := (run{s: &proto.Session{StateSince: testNow}}).endedAt(); !at.IsZero() {
		t.Errorf("a manager that starts again calls every Agent stopped just now: %v", at)
	}
}
