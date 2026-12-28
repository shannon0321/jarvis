package conversationlog

import (
	"errors"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// EntryCount is the cardinality of a complete source history snapshot.
type EntryCount struct {
	History string `json:"history"`
	Entries int    `json:"entries"`
}

var ErrConversationHistoryChanged = errors.New("conversation history changed during read")

// ConversationHistory is durable source coverage, separate from payload completeness.
// TailSeq is nil until a runtime page proves the current end (including an empty history).
type ConversationHistory struct {
	MachineID, SessionID, History string
	Revision                      int64
	Coverage                      []Range
	TailSeq                       *int
	Summary                       string
	SummaryKnown                  bool
}

// End is the last line known of the history: the proven one or, while that is unknown, the last one stored.
func (h *ConversationHistory) End() int {
	switch {
	case h == nil:
		return 0
	case h.TailSeq != nil:
		return *h.TailSeq
	case len(h.Coverage) > 0:
		return h.Coverage[len(h.Coverage)-1].Through
	}
	return 0
}

// ConversationPage is an unfolded source page. ExpectedHistory is a compare-and-swap
// fence read before fetching: a late fetch cannot resurrect an abandoned generation.
type ConversationPage struct {
	MachineID, SessionID, History, ExpectedHistory string
	Revision                                       int64
	FromSeq, ThroughSeq                            int
	Tail                                           bool
	Items                                          []proto.Item
}
