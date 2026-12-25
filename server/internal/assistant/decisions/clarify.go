package decisions

import (
	"cmp"
	"context"
	"net/http"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func checkClarify(in *ClarifyRequest) *Error {
	if in.ID == "" {
		return invalid("id is required")
	}
	if in.ExpectedStateHash == "" {
		return invalid("expected_state_hash is required")
	}
	var e *Error
	in.Question, e = text("question", in.Question, maxNote, false)
	return e
}

func cardOptionsSummary(c Card) string {
	if len(c.Actions) == 0 {
		return ""
	}
	parts := make([]string, 0, len(c.Actions))
	for _, a := range c.Actions {
		label := answerOf(c, a.ID)
		if c.Recommend == a.ID {
			label += " (recommended)"
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, " | ")
}

// Clarify sends a non-resolving clarification request for a pending decision to the main conversation.
// The decision stays pending (nothing is written or closed, and no decision-resumed signal is queued).
func (d *Domain) Clarify(ctx context.Context, in ClarifyRequest) (Decision, error) {
	if e := checkClarify(&in); e != nil {
		return Decision{}, e
	}
	if d.d.Host == nil {
		return Decision{}, newError(http.StatusServiceUnavailable, CodeUnavailable, "the main conversation is unavailable")
	}
	st, err := d.store()
	if err != nil {
		return Decision{}, err
	}
	cur, ok, err := st.ExternalDecision(ctx, in.ID)
	if err != nil {
		return Decision{}, err
	}
	if !ok {
		return Decision{}, errNotFound
	}
	now := d.now()
	v := view(cur, now, false)
	if effective(cur, now) != StatePending {
		e := newError(http.StatusConflict, CodeNotPending, "the decision is "+cur.State+", not waiting for you")
		e.Decision = &v
		return Decision{}, e
	}
	if in.ExpectedStateHash != cur.StateHash {
		e := newError(http.StatusConflict, CodeStateChanged, "the decision changed since it was shown; look at it again")
		e.Decision = &v
		return Decision{}, e
	}
	todo := cmp.Or(cur.TodoID, d.matchTodo(ctx, cur.ExternalRef))
	msg := prompts.RenderDecisionWake(prompts.DecisionClarifyWake, prompts.RenderDecisionClarification(prompts.DecisionClarification{
		ID:       cur.ID,
		Title:    v.Card.Title,
		Options:  cardOptionsSummary(v.Card),
		Question: in.Question,
		Todo:     todo,
	}))
	if err := d.d.Host.SendMain(ctx, msg, "dcc_"+cur.ID+"_"+randomHex(8), true); err != nil {
		return Decision{}, newError(http.StatusServiceUnavailable, CodeUnavailable, "the main conversation is unavailable")
	}
	return v, nil
}
