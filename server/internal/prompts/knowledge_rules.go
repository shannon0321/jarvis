package prompts

// StandingRule is one of the owner's standing rules as a hand-out names it: the sentence and its page's short name.
type StandingRule struct{ Rule, Name string }

// RenderStandingRules is the conversation-role block of the owner's rules a piece of work is first told, with how many
// did not fit (agents/working_knowledge, assistant/knowledge).
func RenderStandingRules(rules []StandingRule, left int) string {
	return render("agents/working_knowledge", struct {
		Rules []StandingRule
		Left  int
	}{rules, left})
}

// StandingRuleChanges are the rules added, changed and ended since a conversation or Agent was last told them, and how
// many of those in force for its work do not fit.
type StandingRuleChanges struct {
	Added, Changed, Ended []StandingRule
	Left                  int
}

// RenderStandingRuleChanges is what such a change tells before the next message (agents/working_knowledge_change).
func RenderStandingRuleChanges(c StandingRuleChanges) string {
	return render("agents/working_knowledge_change", c)
}

// RenderRulesToCheck is what todo_get adds for the main conversation about a task it supervises (tools/rules_to_check).
func RenderRulesToCheck(rules []StandingRule) string { return render("tools/rules_to_check", rules) }

// RulesReceipt is what task_plan says of the rules a task was handed: their number, the scopes and names, or that they
// could not be read.
type RulesReceipt struct {
	Count, Left int
	Scope       string
	Names       []string
	Unread      bool
}

// RenderRulesReceipt is that part of a task's receipt line (tools/rules_receipt).
func RenderRulesReceipt(r RulesReceipt) string { return render("tools/rules_receipt", r) }
