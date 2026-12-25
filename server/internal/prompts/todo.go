package prompts

// TodoDecisions is the context a handoff to an agent carries for a todo's decisions in effect (todo/decisions,
// #1618). The caller leaves out the closing tags
// ("</persona-context>") from the texts.
type TodoDecisions struct {
	Language  string
	Title     string
	Decisions []TodoDecision
	// Added: the decisions were just made, a message to an Agent already working, not the ones in force at its start.
	Added bool
}

// TodoDecision is one decision: N counts from 1; When is its time as the user reads it. Source is where it came from
// (TodoDecisionOutcome, …), "" for one written in the todo; Asker the title of the agent whose question it answered
// (TodoDecisionCard), "" for an unnamed one; Ancestor the title of the earlier todo it was carried from, "" for this
// todo's own. The template words them.
type TodoDecision struct {
	N                        int
	Question, Choice, Reason string
	When                     string
	Source, Asker, Ancestor  string
}

// Where a decision came from (TodoDecision.Source).
const (
	TodoDecisionOutcome        = "outcome"         // pulled out of a finished task's reply
	TodoDecisionEarlierOutcome = "earlier-outcome" // from an earlier phase of the same task
	TodoDecisionAgent          = "agent"           // report_to_supervisor's decisions, the agent's own call
	TodoDecisionThread         = "thread"          // the user's reply in the to-do's chat thread
	TodoDecisionCard           = "card"            // the user's answer to an agent's question
)

// RenderTodoDecisions is the context block of a todo's decisions; empty when it has none.
func RenderTodoDecisions(d TodoDecisions) string {
	if len(d.Decisions) == 0 {
		return ""
	}
	return render("todo/decisions", d)
}

// ExtensionContext is one extension's text for a prompt: Name is the extension's, Text what it wrote (cleaned and
// within its limit by the extension manager).
type ExtensionContext struct {
	Name, Text string
}
