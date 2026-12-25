package schedule

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type turnClock struct {
	fixedClock
	ticks chan time.Time
}

func (c turnClock) After(time.Duration) <-chan time.Time { return c.ticks }

type turnSequence struct {
	Conversations
	statuses []proto.Session
	reads    int
}

func (c *turnSequence) Session(context.Context, string, string) (proto.Session, bool) {
	if c.reads == len(c.statuses) {
		panic("polled after the turn ended")
	}
	session := c.statuses[c.reads]
	c.reads++
	return session, true
}

func (*turnSequence) LastItemID(context.Context, string, string) (string, bool) {
	return "initial-item", true
}

func (*turnSequence) TurnPoll() time.Duration { return time.Second }

func TestWaitIdleDebouncesAnIdlePoll(t *testing.T) {
	t.Parallel()
	now := time.Unix(1800000000, 0)
	turn := &turnSequence{statuses: []proto.Session{
		{Status: proto.StatusWorking},
		{Status: proto.StatusIdle},
		{Status: proto.StatusWorking},
		{Status: proto.StatusIdle},
		{Status: proto.StatusIdle},
	}}
	clock := turnClock{fixedClock: fixedClock{at: now}, ticks: make(chan time.Time, len(turn.statuses)+1)}
	for range cap(clock.ticks) {
		clock.ticks <- now
	}
	scheduler := New(Dependencies{Conversations: turn, Clock: clock})
	run := ScheduleRun{MachineID: "machine", SessionID: "session"}
	if ended, ran := scheduler.waitIdle(t.Context(), run, scheduler.turnBegun(t.Context(), run)); !ended || !ran || turn.reads != len(turn.statuses) {
		t.Fatalf("turn ended=%v ran=%v after %d polls, want both true after %d polls", ended, ran, turn.reads, len(turn.statuses))
	}
}
