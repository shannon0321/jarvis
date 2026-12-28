package projection

import "github.com/shannon0321/jarvis/server/internal/assistantwire"

// CardState is what a to-do's card in a chat shared with a colleague says (assistantwire.RoomCard…), read off the
// place the owner's panel gives the to-do, in fewer words: done, or gone when it was dropped or replaced; blocked when
// its Agent failed; working while someone works on it or its work waits for its review; waiting for anything else.
func CardState(v assistantwire.TodoSummary) string {
	switch v.Phase {
	case assistantwire.TodoPhaseDone:
		if v.Line != nil && (v.Line.Key == assistantwire.TodoLineKeyCanceled || v.Line.Key == assistantwire.TodoLineKeySuperseded) {
			return assistantwire.RoomCardGone
		}
		return assistantwire.RoomCardDone
	case assistantwire.TodoPhaseWorking, assistantwire.TodoPhaseReady:
		return assistantwire.RoomCardWorking
	case assistantwire.TodoPhaseNeedsYou:
		if v.Reason == assistantwire.TodoReasonFailedStart || v.Reason == assistantwire.TodoReasonInterrupted {
			return assistantwire.RoomCardBlocked
		}
	}
	return assistantwire.RoomCardWaiting
}
