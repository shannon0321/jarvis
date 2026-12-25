package turnmodel

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// FinishedText is the words the finished push carries for s's turn, chosen as hub/machine.go notifyFinished chooses
// them: the work line it ended on (done or stuck), else its last words; "" when it said nothing (the push then says a
// localised "done", which is never a cut-off). NormalFinish judges a cut-off on them.
func FinishedText(s proto.Session) string {
	if w := s.Work; w != nil && w.Line != "" && (w.Phase == proto.WorkDone || w.Phase == proto.WorkBlocked) {
		return w.Line
	}
	return s.LastText
}

// NormalFinish: s's turn ended normally, as the finished push would tell it: no model error, no cut-off answer, not
// stuck on something.
func NormalFinish(s proto.Session) bool {
	return strings.TrimSpace(s.TurnError) == "" && !((s.Facets == nil || s.Facets.Turn == nil) && LegacyTurnCutOff(FinishedText(s))) && !(s.Work != nil && s.Work.Phase == proto.WorkBlocked)
}

// SupervisedFinish: s, a conversation whose current turn a supervision message started (SessionView.Supervising), may go
// unpushed now: a normal finish (NormalFinish); an error, a cut-off or a stuck turn is pushed as ever.
func SupervisedFinish(s proto.Session, supervising bool) bool {
	return supervising && ReportsTurnFailures(s) && NormalFinish(s)
}
