package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// What the tool record teaches (assistant/tooluse). toolUseLoop persists adaptive core tools for the main chat's
// runtime; new and post-compaction conversations read them through withToolLoading (coreRanks) without pushing
// mid-session tools/list_changed updates to running conversations. A ranked set fits its runtime's budget
// (tooluse.CoreBudget).

// coreRanks are the core tools of a list withToolLoading ranks, with their CoreRank: pinned per live session so a
// background ranking refresh never reorders a running conversation's tool prefix before compaction.
func (s *Service) coreRanks(ctx context.Context, session string, tools []proto.Tool) map[string]int {
	order, budget, weigh := coreTools, 0, tooluse.DeclaredSize
	var ranked []string
	if s.toolUse != nil {
		runtime := s.callerRuntime(ctx)
		if ranked = s.toolUse.CoreOrderFor(session, runtime); ranked != nil {
			budget, weigh = tooluse.CoreBudget(runtime)
		}
	}
	listed := make(map[string]int, len(tools))
	for _, t := range tools {
		if toolpriority.MainOnly(t.Name) && !s.isMain(ctx, session) {
			continue // the owner's decisions and Persona's settings are Main's own work
		}
		if listed[t.Name] = 0; budget > 0 {
			listed[t.Name] = weigh(t.Name, t.Description, t.InputSchema)
		}
	}
	if ranked != nil {
		order = tooluse.AdaptiveOrder(ranked, listed)
	}
	return tooluse.CoreRanks(order, listed, budget)
}

// adaptToolUse computes and persists adaptive core tool rankings for new or compacted sessions without notifying
// active MCP watches.
func (s *Service) adaptToolUse(ctx context.Context, _ bool) {
	if _, err := s.toolUse.RefreshCore(ctx, s.callerRuntime(ctx), coreTools); err != nil {
		s.logf("tool use: core tools: %v", err)
	}
}
