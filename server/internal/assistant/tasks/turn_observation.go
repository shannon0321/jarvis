package tasks

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TurnObservation selects the session whose transcript closed and any observed interruption.
type TurnObservation struct {
	Last, Interrupted proto.Session
	Blocked           bool
	LookAgain         time.Time
}

func ObserveTurn(agents []proto.Session, recipient proto.Session,
	waitForLimit func(proto.Session) (time.Time, bool),
	readError func(proto.Session) (string, string),
) TurnObservation {
	var out TurnObservation
	for _, agent := range agents {
		if agent.State == proto.StateWorking || agent.State == proto.StateNeedsYou || agent.PendingInteractions > 0 {
			return TurnObservation{Blocked: true}
		}
		if work := agent.Work; work != nil && work.Phase == proto.WorkBlocked && work.On == proto.WaitTransient && work.WakeAt != nil {
			return TurnObservation{Blocked: true}
		}
		if at, wait := waitForLimit(agent); wait {
			return TurnObservation{Blocked: true, LookAgain: at}
		}
		if agent.UpdatedAt.After(out.Last.UpdatedAt) {
			out.Last = agent
		}
		text, kind := strings.TrimSpace(agent.TurnError), agent.TurnErrorKind
		if text == "" {
			text, kind = readError(agent)
		}
		if text != "" && !proto.SilentTurnKind(kind) &&
			(out.Interrupted.SessionID == "" || agent.UpdatedAt.After(out.Interrupted.UpdatedAt)) {
			out.Interrupted = agent
			out.Interrupted.TurnError, out.Interrupted.TurnErrorKind = text, kind
		}
	}
	if recipient.SessionID != "" {
		out.Last = recipient
	}
	return out
}

// SameTurnRow checks that stopped inventory still describes the transcript that was read.
func SameTurnRow(now, last proto.Session) bool {
	if now.Status == proto.StatusWorking || now.Starting || now.TurnInterrupted != last.TurnInterrupted {
		return false
	}
	if now.Rev != 0 || last.Rev != 0 {
		return now.Rev == last.Rev
	}
	return now.UpdatedAt.Equal(last.UpdatedAt)
}

func QuietTurnKind(noOutput, userStopped, personaStopped bool) string {
	switch {
	case !noOutput:
		return ""
	case personaStopped:
		return proto.TurnErrorStopped
	case userStopped:
		return ""
	default:
		return proto.TurnErrorNoOutput
	}
}
