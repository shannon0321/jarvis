package prompts

// StandingRule is one of the owner's standing rules as a hand-out names it: the full text, its page's short name and
// its scope (shared/rule_scope).
type StandingRule struct{ Rule, Name, Scope string }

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

// StandingRuleChanges are the rules added, changed and ended since a conversation or Agent was last told them.
type StandingRuleChanges struct {
	Added, Changed []StandingRule
	Ended          []string
}

// RenderStandingRuleChanges is what such a change tells before the next message (agents/working_knowledge_change).
func RenderStandingRuleChanges(c StandingRuleChanges) string {
	return render("agents/working_knowledge_change", c)
}
