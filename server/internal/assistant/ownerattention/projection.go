// Package ownerattention projects owner-facing attention without changing the worker's supervision state.
package ownerattention

import "github.com/shannon0321/jarvis/server/internal/proto"

// Cards are what waits on a session row: its question cards, the cards only the owner may answer, and whether its
// turn error is one only the owner can recover (workerror.RecoverableBy).
type Cards struct {
	Questions  int
	OwnerOnly  int
	OwnerError bool
}

func InteractiveBlocked(row proto.Session) bool {
	return row.Status == proto.StatusBlocked && row.Facets != nil && row.Facets.InteractiveTerminal != nil
}

func Project(row *proto.Session, managed bool, cards Cards, ownerQuestions int, mainDecisions bool) bool {
	if ownerQuestions > 0 || mainDecisions {
		row.OwnerNeedsYou = true
		row.State = proto.StateNeedsYou
		row.PendingInteractions += ownerQuestions
		return true
	}
	if cards.OwnerOnly == 0 && InteractiveBlocked(*row) {
		row.State, row.AttentionReason = proto.StateWorking, ""
		row.PendingInteractions, row.AwaitsReply = 0, false
		return true
	}
	// A managed session's wait is its supervisor's, a turn error included, unless only the owner can recover it.
	waitingForAnswer := row.AwaitsReply || row.State == proto.StateNeedsYou && (row.TurnError == "" || !cards.OwnerError) || row.Work != nil && row.Work.On == proto.WaitUser &&
		row.Work.Link == nil && len(row.Work.Questions) > 0
	if !managed || cards.OwnerOnly > 0 || cards.Questions == 0 && !waitingForAnswer {
		return false
	}
	row.PendingInteractions = 0
	row.AwaitsReply = false
	if row.State == proto.StateNeedsYou || row.State == proto.StateIdle {
		row.State = proto.StateWorking
	}
	return true
}
