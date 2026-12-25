package assistant

import (
	"context"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// The owner's words across a relay (#3822). A brief records the owner's message verbatim only when they spoke in the
// conversation that hands the work out. When the main conversation passes their request on (agent_send to another
// conversation), the owner's own message of the sending turn goes with it (turnQuote, assistant/turnctx): the receiver
// gets the text in a block after the relay context (prompts.RelayQuote), and the turn it starts is the owner's, with
// those words (deliverRelay records them), so work it hands out right after records the request verbatim. Passed on
// again, a received quote keeps where the owner wrote it and every conversation that carried it (Via).

// relayRequest is the owner's message a relay carries.
type relayRequest struct {
	BriefRequest
}

func ownerRequest(text string, at time.Time, conversation, id string) *BriefRequest {
	req := &BriefRequest{Text: text, At: at.UTC(), Conversation: conversation, MessageID: id}
	limitBriefText(req)
	return req
}

func limitBriefText(req *BriefRequest) {
	if utf8.RuneCountInString(req.Text) > briefRequestMax {
		req.Text, req.Truncated = string([]rune(req.Text)[:briefRequestMax]), true
	}
}

// turnQuote is the owner's latest message in the turn conversation self is on, to go with a relay it sends: one the
// owner wrote there, or one it received as a quote, passed on; nil when the owner wrote nothing in this turn.
func (s *Service) turnQuote(ctx context.Context, self string) *relayRequest {
	t, ok := turnctx.From(ctx)
	if !ok || t.Conversation != self {
		t, ok = s.turnCtx.Current(self)
	}
	if !ok || len(t.Owner) == 0 {
		return nil
	}
	o := t.Owner[len(t.Owner)-1]
	req := &relayRequest{BriefRequest: *ownerRequest(o.Text, o.At, firstNonEmpty(o.Conversation, self), o.MessageID)}
	req.Via = append(slices.Clone(o.Via), self)
	return req
}

// relayQuoteOf is the quote as the receiver reads it (assistant/relay.md).
func relayQuoteOf(req *relayRequest) *prompts.RelayQuote {
	if req == nil {
		return nil
	}
	q := &prompts.RelayQuote{ID: req.MessageID, Part: req.Part, At: req.At.UTC().Format("2006-01-02 15:04 UTC"), Conversation: req.Conversation, Text: req.Text}
	if len(req.Via) > 1 { // the first passed it on from where the owner wrote it: already named
		q.Via = slices.Clone(req.Via[1:])
	}
	return q
}

// quoteNote is what a send's result says about the quote it carried.
func quoteNote(req *relayRequest) string {
	if req == nil {
		return ""
	}
	return fmt.Sprintf(" The user's message %s went with it verbatim. Work handed out on it records their words.", req.MessageID)
}
