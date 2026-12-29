package supervision

import (
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CheckInFloor is the soonest next check a supervisor Agent may arm on a healthy worker of a task estimated at
// expectMinutes: one silent deferral step. A sooner look sees nothing the control plane does not see itself, and a
// stall or fault wakes the supervisor at once whatever the check says.
func CheckInFloor(expectMinutes int) time.Duration { return livenessDeferStep(expectMinutes) }

// FloorCheckIn holds next, asked for at now, to CheckInFloor. When it moved, note says so for the tool's result: the
// floor, and that the hub still wakes the supervisor at once when the worker stalls, faults or stops.
func FloorCheckIn(next, now time.Time, expectMinutes int) (at time.Time, note string) {
	floor := CheckInFloor(expectMinutes)
	if !next.Before(now.Add(floor)) {
		return next, ""
	}
	return now.Add(floor).UTC(), fmt.Sprintf(" next_check_in was raised to %d minutes, the floor for this task's estimate; the hub "+
		"still wakes you at once if the worker stalls, faults or stops.", int(floor/time.Minute))
}

// LookDelta reports worker output, latest activity and criterion readings
// since the supervisor's look. The transcript reader supplies entry counts.
func LookDelta(look todorecord.CheckLook, sessions []proto.Session, criteria []managerstore.TodoCriterion, now time.Time) *prompts.SuperviseLook {
	lookAt := look.At
	if lookAt.IsZero() {
		return nil
	}
	out := &prompts.SuperviseLook{Since: Ago(lookAt, now)}
	var active time.Time
	for _, c := range sessions {
		cur := SampleOf(c)
		if was, ok := look.Samples[todorecord.SessionLivenessKey(c)]; ok {
			out.Tokens += max(cur.OutputTokens-was.OutputTokens, 0)
		}
		if cur.ActivityAt.After(active) {
			active = cur.ActivityAt
		}
	}
	if !active.IsZero() {
		out.Active = Ago(active, now)
	}
	for i, c := range criteria {
		if c.At != nil && c.At.After(lookAt) {
			out.Moved = append(out.Moved, i+1)
		}
	}
	return out
}
