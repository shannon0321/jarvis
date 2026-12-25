package toolreg

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Loading struct {
	Ranking, LoadAll, WorkGuide bool
	Ranks                       map[string]int
	EagerNames                  func(string) bool
}

func MarkLoading(registry Registry, tools []proto.Tool, p Loading) []proto.Tool {
	out := slices.Clone(tools)
	for i, t := range out {
		if registry.byName[t.Name].Domain == "knowledge" {
			out[i].DeferLoading = !prompts.KnowledgeEager(t.Name)
			if !out[i].DeferLoading {
				out[i].CoreRank = 1
			}
			continue
		}
		rank := p.Ranks[t.Name]
		deferLoading := p.Ranking && !p.LoadAll
		out[i].WorkGuideTool = deferLoading && p.WorkGuide && registry.byName[t.Name].WorkGuide
		out[i].DeferLoading = deferLoading && rank == 0 || !p.Ranking && !p.LoadAll && p.EagerNames != nil && !p.EagerNames(t.Name)
		out[i].CoreRank, out[i].Fill = rank, p.Ranking && p.LoadAll && rank == 0
	}
	return out
}
