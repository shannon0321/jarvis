package projection

import "github.com/shannon0321/jarvis/server/internal/assistantwire"

// ActionFacts contains the current actor and the facts used to offer to-do commands.
type ActionFacts struct {
	CanWrite        bool
	Plain           bool
	Unassigned      bool
	Orphaned        bool
	ExpiredQuestion bool
	RequiresConfirm bool
	Resume          *assistantwire.TodoAction
	Unavailable     string
	Revision        string
}

// AddActions describes available commands without changing the row's lifecycle or ranking.
func AddActions(view *assistantwire.TodoSummary, facts ActionFacts) {
	if view.Phase == assistantwire.TodoPhaseDone || view.Phase == assistantwire.TodoPhaseSomeday {
		return
	}
	attention := assistantwire.TodoAttention{State: "actionable", Revision: facts.Revision}
	var actions []assistantwire.TodoAction
	for _, ask := range view.Asks {
		if ask.Home != assistantwire.OwnerAskHomeTodo || ask.Kind != assistantwire.OwnerAskKindDecision {
			continue
		}
		attention.Reason = "needs_decision"
		action := assistantwire.TodoAction{ID: "answer", Kind: "answer_question", AskID: ask.ID, Round: ask.Round, Home: ask.Home}
		if facts.ExpiredQuestion {
			attention.Reason = "expired_question"
			action.FormRef = "ask.questions"
			action.RequiresConfirm = facts.RequiresConfirm
		} else if len(ask.Options) < 1 {
			break
		} else {
			action.FormRef = "ask.options"
			action.RequiresConfirm = true
		}
		actions = append(actions, action)
		break
	}
	if attention.Reason == "" {
		switch {
		case view.Reason == assistantwire.TodoReasonOwnerDecides:
			attention.Reason = "needs_decision"
		case facts.Orphaned:
			attention.Reason = "orphaned"
		case facts.Unassigned && view.Reason == assistantwire.TodoReasonRest && view.Steps == nil:
			attention.Reason = "unassigned"
		}
		switch attention.Reason {
		case "orphaned", "unassigned":
			actions = append(actions, assistantwire.TodoAction{ID: "delegate", Kind: "delegate_to_assistant"})
			if facts.Plain {
				actions = append(actions,
					assistantwire.TodoAction{ID: "assign", Kind: "assign_agent"},
					assistantwire.TodoAction{ID: "complete", Kind: "complete_plain_todo", RequiresConfirm: true})
			}
			if facts.Resume != nil {
				actions = append(actions, *facts.Resume)
			}
		}
	}
	if attention.Reason == "" {
		return
	}
	attention.ReasonCode = facts.Unavailable
	switch {
	case !facts.CanWrite:
		attention.State, attention.ReasonCode, actions = "unavailable", "read_only", nil
	case len(actions) == 0:
		attention.State, attention.ReasonCode = "unavailable", "no_current_action"
	default:
		attention.PrimaryActionID = actions[0].ID
	}
	view.Attention, view.Actions = &attention, actions
}
