package agentguard

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// PendingSends is the manager outbox for automated instructions pending an owner response.
type PendingSends interface {
	CancelPendingAgentSends(context.Context, string, string) (int, error)
}

// Cards are the manager's pending interaction cards. A stop turns down the ones its turn waits on: a runtime holding
// a card refuses the stop, and the next instruction would queue behind a card that may never be answered.
type Cards interface {
	// Blocking are the session's unanswered cards.
	Blocking(machine, session string) []proto.Interaction
	// Answer resolves one card.
	Answer(id string, r proto.Resolution) error
	// Settle waits a moment for the node to learn of the answers; false when ctx ended.
	Settle(context.Context) bool
}

// releaseAttempts bounds how often a stop is asked while the node still holds a card that was turned down.
const releaseAttempts = 10

// Denial is the answer that turns card ix down for a stop. It never approves anything. ok is false for a card no turn
// waits on (a question asked without waiting, a work card) and for one a stop leaves alone: a connection approval is
// the owner's, and the stop key itself closes a dialog on the computer's screen.
func Denial(ix proto.Interaction) (r proto.Resolution, ok bool) {
	if ix.IsConnection() || ix.AskedWithoutWaiting() || ix.ToolName == assistantwire.WorkCardTool {
		return r, false
	}
	message := prompts.RenderInterruptDenied()
	if e, found := harnesspolicy.EngineOf(ix.Agent); found && e.Family == harnesspolicy.FamilyAppServer {
		message = "" // its refusal carries no words: passing them on would start a turn right after the stop
	}
	no := false
	switch ix.Kind {
	case proto.IxPermission:
		return proto.Resolution{Allow: &no, Message: message, AnsweredBy: proto.AnsweredByAssistant}, true
	case proto.IxPlan:
		return proto.Resolution{Approve: &no, Feedback: message, AnsweredBy: proto.AnsweredByAssistant}, true
	case proto.IxQuestion:
		if ix.CanCancel {
			return proto.Resolution{Cancel: true}, true
		}
		return proto.Resolution{Dismiss: true}, true
	case proto.IxElicitation:
		return proto.Resolution{Action: "cancel"}, true
	}
	return r, false
}

// deny turns down the session's blocking cards: tried counts the cards it answered or found answered meanwhile,
// denied those its own answer closed.
func deny(cards Cards, machine, session string) (tried, denied int) {
	if cards == nil {
		return 0, 0
	}
	for _, ix := range cards.Blocking(machine, session) {
		if r, ok := Denial(ix); ok {
			tried++
			if cards.Answer(ix.ID, r) == nil {
				denied++
			}
		}
	}
	return tried, denied
}

type StopResult struct {
	Settled   bool `json:"settled"`
	Cancelled int  `json:"cancelled_queued"`
	Denied    int  `json:"-"` // blocking cards turned down, never approved
}

// Interrupt drains editable queues, turns down the cards the turn waits on and then presses the stop key. Native
// runtimes own their input IDs and cancel under the same admission fence as the interrupt.
func Interrupt(ctx context.Context, call func(context.Context, string, string, any, any) error, machine string, c proto.Session, native bool, queue PendingSends, cards Cards) (result StopResult, err error) {
	cancelled, tried, denied := 0, 0, 0
	defer func() { result.Cancelled += cancelled; result.Denied = denied }()
	release := func() {
		t, d := deny(cards, machine, c.SessionID)
		tried, denied = tried+t, denied+d
	}
	if queue != nil {
		cancelled, err = queue.CancelPendingAgentSends(ctx, machine, c.SessionID)
		if err != nil {
			return result, proto.RefuseWork(proto.WorkErrorQueueUncleared, fmt.Errorf("could not clear queued messages: %w", err))
		}
	}
	if !TurnActive(c) && len(c.Queued) == 0 {
		release() // a card left up after its turn would still hold the next message
		return result, nil
	}
	params := map[string]any{"session_id": c.SessionID}
	if len(c.Queued) > 0 && (c.Capabilities == nil || c.Capabilities.QueueEdit == nil || *c.Capabilities.QueueEdit) {
		var out struct {
			Queue []string `json:"queue"`
		}
		if err := call(ctx, machine, "session.queue.edit", map[string]any{"session_id": c.SessionID, "keep": []int{}}, &out); err != nil {
			return result, proto.RefuseWork(proto.WorkErrorQueueUncleared, fmt.Errorf("could not clear queued messages before stopping: %w", err))
		}
		if len(out.Queue) == 0 {
			return result, proto.RefuseWork(proto.WorkErrorQueueUncleared, errors.New("could not confirm cancellation of queued messages; check the Agent before retrying"))
		}
		cancelled += len(out.Queue)
		if !TurnActive(c) {
			release()
			return result, nil
		}
	} else if !native && len(c.Queued) > 0 {
		return result, proto.RefuseWork(proto.WorkErrorQueueUncleared, errors.New("this node cannot cancel queued messages; update it before stopping this Agent"))
	}
	if native {
		params["cancel_queued"] = true
	}
	var re *rpc.Error
	for attempt := 1; ; attempt++ {
		release() // again on each attempt: the turn may have raised another card since
		err = call(ctx, machine, "session.interrupt", params, &result)
		// The node drops its hold on a card only once the answer reaches it.
		if tried == 0 || attempt == releaseAttempts || !errors.As(err, &re) || re.Code != proto.CodeInteractionPending || !cards.Settle(ctx) {
			break
		}
	}
	if errors.As(err, &re) && re.Code == "queue_not_cleared" {
		return result, proto.RefuseWork(proto.WorkErrorQueueUncleared, errors.New("the runtime could not cancel queued messages; check the Agent before retrying"))
	}
	return result, err
}

// Note adds the outcome of denying cards and cancelling queued messages to the stop reply.
func (r StopResult) Note(answer proto.ToolResult, err error) (proto.ToolResult, error) {
	var notes []string
	if r.Denied > 0 {
		notes = append(notes, fmt.Sprintf("Pending requests denied: %d.", r.Denied))
	}
	if r.Cancelled > 0 {
		notes = append(notes, fmt.Sprintf("Queued messages cancelled: %d.", r.Cancelled))
	}
	if len(notes) == 0 {
		return answer, err
	}
	note := strings.Join(notes, " ")
	if err != nil {
		return answer, fmt.Errorf("%s %w", note, err)
	}
	answer.Content[0].Text += " " + note
	return answer, nil
}
