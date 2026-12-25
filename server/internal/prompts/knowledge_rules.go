package prompts

// StandingRule is one of the owner's standing rules as a hand-out names it: the sentence and its page's short name.
type StandingRule struct{ Rule, Name string }

// CatalogPage is one L1 catalog or compaction re-read entry: its entity ID, short title, and count of missing code names.
type CatalogPage struct {
	ID           string
	Title        string
	MissingNames int
}

// WorkingKnowledge is what a conversation-role block carries on first dispatch (Rules + Catalog) or after compaction
// (Rules + ReadPages).
type WorkingKnowledge struct {
	Rules     []StandingRule
	Left      int
	Catalog   []CatalogPage
	ReadPages []CatalogPage
}

// RenderWorkingKnowledge renders the working knowledge block (agents/working_knowledge).
func RenderWorkingKnowledge(w WorkingKnowledge) string {
	return render("agents/working_knowledge", w)
}

// RenderCatalog renders only the L1 catalog section (used to measure its exact byte budget).
func RenderCatalog(pages []CatalogPage) string {
	if len(pages) == 0 {
		return ""
	}
	return RenderWorkingKnowledge(WorkingKnowledge{Catalog: pages})
}

// RenderStandingRules is the conversation-role block of the owner's rules a piece of work is first told, with how many
// did not fit (agents/working_knowledge, assistant/knowledge).
func RenderStandingRules(rules []StandingRule, left int) string {
	return RenderWorkingKnowledge(WorkingKnowledge{Rules: rules, Left: left})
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

// RulesReceipt is what task_plan says of the rules and L1 catalog pages a task was handed: their counts, scopes and
// names, or that they could not be read.
type RulesReceipt struct {
	Count, Left  int
	Scope        string
	Names        []string
	CatalogCount int
	Catalog      []string
	Unread       bool
}

// RenderRulesReceipt is that part of a task's receipt line (tools/rules_receipt).
func RenderRulesReceipt(r RulesReceipt) string { return render("tools/rules_receipt", r) }
