package node

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// The notices an Antigravity conversation gets ahead of its next input when its pictures near the provider's inline
// media budget (agyruntime/media_budget.go).
func TestGoldenMediaBudgetNotices(t *testing.T) {
	goldenNode(t, "media_budget.warning", prompts.RenderMediaBudgetNotice(prompts.MediaBudgetNotice{Used: "13.2 MiB", Budget: "24.0 MiB", Percent: 55}))
	goldenNode(t, "media_budget.hard", prompts.RenderMediaBudgetNotice(prompts.MediaBudgetNotice{Used: "20.4 MiB", Budget: "24.0 MiB", Percent: 85, Hard: true}))
}
