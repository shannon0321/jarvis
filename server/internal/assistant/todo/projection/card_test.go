package projection

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestACardSaysWhereThePanelPlacesItsToDo(t *testing.T) {
	t.Parallel()
	line := func(key string) *assistantwire.TodoLine { return &assistantwire.TodoLine{Key: key} }
	for name, c := range map[string]struct {
		view assistantwire.TodoSummary
		want string
	}{
		"accepted":              {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseDone, Line: line(assistantwire.TodoLineKeyCompleted)}, assistantwire.RoomCardDone},
		"accepted, just now":    {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseDone, Reason: assistantwire.TodoReasonClosedUnseen, Line: line(assistantwire.TodoLineKeyCompleted)}, assistantwire.RoomCardDone},
		"cancelled":             {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseDone, Line: line(assistantwire.TodoLineKeyCanceled)}, assistantwire.RoomCardGone},
		"replaced":              {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseDone, Line: line(assistantwire.TodoLineKeySuperseded)}, assistantwire.RoomCardGone},
		"an Agent works":        {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseWorking, Reason: assistantwire.TodoReasonAgentRunning}, assistantwire.RoomCardWorking},
		"in for review":         {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseReady}, assistantwire.RoomCardWorking},
		"the start failed":      {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseNeedsYou, Reason: assistantwire.TodoReasonFailedStart}, assistantwire.RoomCardBlocked},
		"the Agent was cut off": {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseNeedsYou, Reason: assistantwire.TodoReasonInterrupted}, assistantwire.RoomCardBlocked},
		"the owner decides":     {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseNeedsYou, Reason: assistantwire.TodoReasonOwnerDecides}, assistantwire.RoomCardWaiting},
		"parked":                {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseWaiting, Reason: assistantwire.TodoReasonParked}, assistantwire.RoomCardWaiting},
		"not started":           {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseTodo}, assistantwire.RoomCardWaiting},
		"put off":               {assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseSomeday}, assistantwire.RoomCardWaiting},
	} {
		if got := CardState(c.view); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
