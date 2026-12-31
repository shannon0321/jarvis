package harness

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BeginTurn withdraws the previous foreground end without losing its receipt.
func BeginTurn(row *proto.Session) {
	if previous := row.TurnReceipts(); previous != nil && previous.Foreground != 0 {
		log := *previous
		log.Foreground = 0
		row.SetTurnReceipts(&log)
	}
}

// EndTurn adds the observed end to the same snapshot that retires the
// foreground. Its identity stays stable across transfers and reconnects.
func EndTurn(row *proto.Session, native string, input proto.LiveAnchor, at time.Time, foreground bool) proto.TerminalTurn {
	var log proto.TurnReceipts
	if previous := row.TurnReceipts(); previous != nil {
		log = *previous
	}
	log.Cursor++
	if foreground {
		log.Foreground = log.Cursor
	}
	end := proto.TerminalTurn{
		TurnBoundary: proto.TurnBoundary{SessionID: row.SessionID, Turn: input.Turn, InputSeq: input.Turn, ClientMessageID: input.ClientMessageID},
		NativeID:     native, Cursor: log.Cursor, At: at.UTC(),
	}
	log.Pending = append(slices.Clip(log.Pending), end)
	row.SetTurnReceipts(&log)
	return end
}

// A delayed acknowledgement cannot consume a later input, including on
// a replacement session that reuses the same sequence numbers.
func AckTurns(row *proto.Session, ack proto.TurnAck) bool {
	log := row.TurnReceipts()
	if log == nil {
		return false
	}
	for i, end := range log.Pending {
		if end.Cursor == ack.Cursor && end.NativeID == ack.NativeID && end.SessionID == ack.SessionID {
			row.SetTurnReceipts(&proto.TurnReceipts{Cursor: log.Cursor, Foreground: log.Foreground, Pending: slices.Clone(log.Pending[i+1:])})
			return true
		}
	}
	return false
}
