package toolreg

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Loading is how a conversation's tools are disclosed (assistant/sessioncap decides the ranks).
type Loading struct {
	Ranks     map[string]int // the tools declared up front, from 1 (sessioncap.CoreRanks)
	All       bool           // declare the unranked ones too, after the ranked (assistant.load_all_tools)
	WorkGuide bool           // mark the tools the work guide may defer
}

// MarkLoading says how each tool is disclosed: a ranked one is declared up front, in the order of the ranks, and
// every other waits behind persona_call, unless All.
func MarkLoading(registry Registry, tools []proto.Tool, p Loading) []proto.Tool {
	out := slices.Clone(tools)
	last := len(p.Ranks)
	for i, t := range out {
		rank := p.Ranks[t.Name]
		fill := rank == 0 && p.All
		if fill {
			last++
			rank = last
		}
		out[i].CoreRank, out[i].Fill, out[i].DeferLoading, out[i].Exposure = rank, fill, rank == 0, proto.ExposureEager
		if rank == 0 {
			out[i].Exposure = proto.ExposureLazy
		}
		out[i].WorkGuideTool = p.WorkGuide && registry.byName[t.Name].WorkGuide
	}
	return out
}
