package supervision

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type Control = todorecord.Control

const (
	Running         = todorecord.Running
	WaitingHuman    = todorecord.WaitingHuman
	WaitingExternal = todorecord.WaitingExternal
	ReadyForReview  = todorecord.ReadyForReview
	Done            = todorecord.Done
)

func Quiescent(phase string) bool { return todorecord.Quiescent(phase) }

// StillWaiting excludes a park that has just come due, even before the next supervision sweep.
func StillWaiting(phase string, park *TaskReview, now time.Time, closed func(string) bool) bool {
	if phase == WaitingExternal && park != nil {
		return park.Until.After(now) && !PredecessorsClosed(park, closed, now)
	}
	return Quiescent(phase)
}
