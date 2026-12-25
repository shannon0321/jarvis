package supervision

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type Presentation struct {
	HasDecision, DefaultAllowed                              bool
	OutsideID, OutsideKind, OutsideSource, OutsideBackground string
	Stands, CostOfWaiting, WhyOwner                          string
	From                                                     *DecisionOrigin
	Options                                                  []DecisionOption
	Deadline                                                 time.Time
}

// DecisionOrigin is where a decision's task came from, as the hub knows it: the conversation that opened it (Main: the main
// conversation; Title its name, "" when it has none), when, and the owner's message that led to it (the one its brief
// froze, else the first one they typed to the task). ByAssistant: the
// to-do records no message of the owner's, so it is told as started by the assistant, not guessed.
type DecisionOrigin struct {
	Conversation string    `json:"conversation,omitempty"`
	Title        string    `json:"title,omitempty"`
	Main         bool      `json:"main,omitempty"`
	At           time.Time `json:"at"`
	Message      string    `json:"message,omitempty"`
	ByAssistant  bool      `json:"by_assistant,omitempty"`
	// StartedBy: who started it when the task's brief says so and it was not the owner (assistant, leader, routine, hub).
	StartedBy string `json:"started_by,omitempty"`
}

// BackgroundText is a decision's one line of background: where its task came from, when, and where it stands. "" for
// an ask that has none (not a decision, or one from before #3804).
func BackgroundText(l i18n.Lang, loc *time.Location, a Presentation) string {
	if a.OutsideID != "" {
		kind := a.OutsideKind
		switch kind {
		case "script", "extension":
		default:
			kind = "app"
		}
		line := i18n.T(l, "assistant-reports.decision_outside_source_"+kind, i18n.Args{"source": a.OutsideSource})
		if a.OutsideBackground != "" {
			line += " · " + a.OutsideBackground
		}
		return line
	}
	f := a.From
	if f == nil {
		return ""
	}
	where := i18n.T(l, "assistant-reports.decision_where_other")
	switch {
	case f.Main:
		where = i18n.T(l, "assistant-reports.decision_where_main")
	case f.Title != "":
		where = i18n.T(l, "assistant-reports.decision_where_named", i18n.Args{"title": f.Title})
	}
	args := i18n.Args{"where": where, "date": f.At.In(loc).Format("2006-01-02"), "message": f.Message}
	origin := "assistant-reports.decision_from_assistant"
	switch f.StartedBy {
	case "routine":
		origin = "assistant-reports.decision_from_routine"
	case "hub":
		origin = "assistant-reports.decision_from_hub"
	}
	line := i18n.T(l, origin, args)
	if !f.ByAssistant && f.Message != "" {
		line = i18n.T(l, "assistant-reports.decision_from_owner", args)
	}
	if a.Stands != "" {
		line += " · " + i18n.T(l, "assistant-reports.decision_stands", i18n.Args{"stands": a.Stands})
	}
	return line
}

// DecisionLines are what a decision adds to its push and its card below the verdict and the recommendation: the
// background, each option with what it leads to, what waiting costs, and that it is never taken by default.
func DecisionLines(l i18n.Lang, loc *time.Location, a Presentation) []string {
	if !a.HasDecision {
		return nil
	}
	var out []string
	if b := BackgroundText(l, loc, a); b != "" {
		out = append(out, b)
	}
	for i, o := range a.Options {
		out = append(out, i18n.T(l, "assistant-reports.decision_option", i18n.Args{"n": i + 1, "label": o.Label, "leads_to": o.LeadsTo}))
	}
	if a.CostOfWaiting != "" {
		out = append(out, i18n.T(l, "assistant-reports.decision_cost", i18n.Args{"cost": a.CostOfWaiting}))
	}
	if (NeverDefault(a.WhyOwner) || a.OutsideID != "" && !a.DefaultAllowed) && a.Deadline.IsZero() {
		out = append(out, i18n.T(l, "assistant-reports.decision_never_default"))
	}
	return out
}
