package supervision

import (
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Why only the owner can decide (task_review why_owner).
const (
	WhyIrreversible  = "irreversible"
	WhyVisible       = "visible_to_others"
	WhyPriority      = "priority"
	WhyAcceptance    = "acceptance"
	WhyOnlyOwnerKnow = "only_owner_knows"
)

var WhyOwners = []string{WhyIrreversible, WhyVisible, WhyPriority, WhyAcceptance, WhyOnlyOwnerKnow}

type DecisionOption = todorecord.DecisionOption

// ReviewDecision is what a needs_user review says of its decision, as checked (ReadDecision).
type ReviewDecision struct {
	WhyOwner, Reason, Recommend, CostOfWaiting string
	Options                                    []DecisionOption
}

// NeverDefault: the decision is never taken by default (it cannot be undone, or other people will see it).
func NeverDefault(why string) bool { return why == WhyIrreversible || why == WhyVisible }

// DecisionElse is what a refused needs_user is told to do instead.
const DecisionElse = "When nothing needs the owner, don't escalate: decide it yourself and send the agent on (agent_send), " +
	"send the work back (rework), or end it (accept or close). A task that only waits for something or someone is no " +
	"decision either: wait (for, until, source), and it comes back to you then."

// ReadDecision checks a review's decision: every part there, the recommended option first among two to four. The
// error names everything missing at once, and what to do when nothing needs the owner.
func ReadDecision(why, reason, recommend, cost string, options []DecisionOption) (ReviewDecision, error) {
	d := ReviewDecision{WhyOwner: strings.TrimSpace(why), Reason: textfmt.Clip(textfmt.OneLine(reason), 200), Recommend: textfmt.Clip(textfmt.OneLine(recommend), 120),
		CostOfWaiting: textfmt.Clip(textfmt.OneLine(cost), 200)}
	for _, o := range options {
		o.Label, o.LeadsTo = textfmt.Clip(textfmt.OneLine(o.Label), 120), textfmt.Clip(textfmt.OneLine(o.LeadsTo), 200)
		if o.Label != "" || o.LeadsTo != "" {
			d.Options = append(d.Options, o)
		}
	}
	var missing []string
	if !slices.Contains(WhyOwners, d.WhyOwner) {
		missing = append(missing, "why_owner (why only the user can decide: "+strings.Join(WhyOwners, ", ")+")")
	}
	if d.Reason == "" {
		missing = append(missing, "reason (one sentence: what is to be decided)")
	}
	if d.Recommend == "" {
		missing = append(missing, "recommend (the option you recommend)")
	}
	switch n := len(d.Options); {
	case n < 2 || n > 4:
		missing = append(missing, "options (2 to 4, the recommended first, each {label, leads_to})")
	case slices.ContainsFunc(d.Options, func(o DecisionOption) bool { return o.Label == "" || o.LeadsTo == "" }):
		missing = append(missing, "options (each needs a label and leads_to: what choosing it leads to)")
	case d.Recommend != "":
		i := slices.IndexFunc(d.Options, func(o DecisionOption) bool { return o.Label == d.Recommend })
		if i < 0 {
			missing = append(missing, "options (recommend must be the label of one of them)")
		} else if i > 0 { // the recommended one goes first
			o := d.Options[i]
			d.Options = slices.Insert(slices.Delete(d.Options, i, i+1), 0, o)
		}
	}
	if d.CostOfWaiting == "" {
		missing = append(missing, "cost_of_waiting (one sentence: what waiting costs)")
	}
	if len(missing) > 0 {
		return ReviewDecision{}, fmt.Errorf("needs_user is refused: it is not yet a decision the user can answer. Missing: %s. %s",
			strings.Join(missing, "; "), DecisionElse)
	}
	return d, nil
}
