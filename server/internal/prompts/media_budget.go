package prompts

// MediaBudgetNotice is the one-time notice a node puts ahead of a conversation's next input when the pictures every
// request of the conversation resends cross a share of the provider's inline media budget. Used and Budget are sizes
// as people read them ("14.4 MiB"); Hard is the share past which a successor must take over.
type MediaBudgetNotice struct {
	Used, Budget string
	Percent      int
	Hard         bool
}

// RenderMediaBudgetNotice renders agents/media_budget.
func RenderMediaBudgetNotice(n MediaBudgetNotice) string { return render("agents/media_budget", n) }
