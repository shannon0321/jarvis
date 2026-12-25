package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	whyIrreversible  = supervision.WhyIrreversible
	whyVisible       = supervision.WhyVisible
	whyPriority      = supervision.WhyPriority
	whyAcceptance    = supervision.WhyAcceptance
	whyOnlyOwnerKnow = supervision.WhyOnlyOwnerKnow
)

// The fixed answers every decision takes besides its options: the owner cannot answer it as asked.
const (
	respondDecideYourself = "decide_yourself"
	respondNotAsked       = "not_what_i_asked"
	respondExplainFirst   = "explain_first"
)

var ownerResponses = []string{respondDecideYourself, respondNotAsked, respondExplainFirst}

// External requests can opt into a reversible default.
const decisionDefaultAfter = 24 * time.Hour

type DecisionOption = supervision.DecisionOption
type reviewDecision = supervision.ReviewDecision

var readDecision, neverDefault = supervision.ReadDecision, supervision.NeverDefault

type askFrom = supervision.DecisionOrigin

func presentDecision(a *acceptAsk) supervision.Presentation {
	return supervision.Presentation{HasDecision: decideAsk(a), OutsideID: a.OutsideID, OutsideKind: a.OutsideKind,
		OutsideSource: a.OutsideSource, OutsideBackground: a.OutsideBackground, From: a.From, Stands: a.Stands, Options: a.Options,
		CostOfWaiting: a.CostOfWaiting, WhyOwner: a.WhyOwner, DefaultAllowed: a.DefaultAllowed, Deadline: a.Deadline}
}

func backgroundText(l i18n.Lang, loc *time.Location, a *acceptAsk) string {
	return supervision.BackgroundText(l, loc, presentDecision(a))
}

func decisionLines(l i18n.Lang, loc *time.Location, a *acceptAsk) []string {
	return supervision.DecisionLines(l, loc, presentDecision(a))
}

// ---- answering ----

// errDecisionOption: the option named is none of the decision's.
var errDecisionOption = errors.New("option is not one of the decision's options")

// outsideAskRound returns the current unanswered round of an external request.
func (s *Service) outsideAskRound(id, asked string) (*acceptAsk, error) {
	if _, err := s.acceptAskLocked(id); err != nil {
		return nil, err
	}
	a, ok := s.askCopy(id)
	if !ok || a.OutsideID == "" || !a.AcceptedAt.IsZero() {
		return nil, nil
	}
	if asked != "" {
		at, err := time.Parse(timeKeyLayout, asked)
		if err != nil || !a.AskedAt.Equal(at) {
			return nil, nil
		}
	}
	t, ok := s.todoNow(id)
	if !ok || !outsideDecisionOpen(&a, t) {
		return nil, nil
	}
	return &a, nil
}

func (s *Service) chooseOption(ctx context.Context, id, asked, label string) (acceptResult, error) {
	s.taskActions.acquire(id)
	defer s.taskActions.release(id)
	a, err := s.outsideAskRound(id, asked)
	if err != nil || a == nil {
		return acceptResult{}, err
	}
	if err := s.ownerInputs.CheckContext(ctx); err != nil {
		return acceptResult{}, err
	}
	label = strings.TrimSpace(label)
	if !slices.ContainsFunc(a.Options, func(o DecisionOption) bool { return o.Label == label }) {
		return acceptResult{}, errDecisionOption
	}
	return s.answerOutside(ctx, id, asked, outsideAnswer{Option: label}, false)
}

func (s *Service) ownerCannotAnswer(ctx context.Context, id, asked, response string) (bool, error) {
	if !slices.Contains(ownerResponses, response) {
		return false, nil
	}
	s.taskActions.acquire(id)
	defer s.taskActions.release(id)
	result, err := s.answerOutside(ctx, id, asked, outsideAnswer{Response: response}, false)
	return result.taken, err
}
