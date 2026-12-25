package toolreg

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Loading is how a conversation's tools are disclosed (assistant/sessioncap decides the ranks).
type Loading struct {
	Ranks     map[string]int  // the tools declared up front, from 1 (sessioncap.Policy.Ranks)
	Chosen    map[string]bool // the owner's tool policy: true up front, whatever else would defer it, false behind persona_call
	All       bool            // declare the unranked ones too, after the ranked (assistant.load_all_tools)
	WorkGuide bool            // mark the tools the work guide may defer
}

// MarkLoading says how each tool is disclosed: a ranked one is declared up front, in the order of the ranks, and
// every other waits behind persona_call, unless All. The owner's choice goes over All and the work guide.
func MarkLoading(registry Registry, tools []proto.Tool, p Loading) []proto.Tool {
	out := slices.Clone(tools)
	last := len(p.Ranks)
	for i, t := range out {
		rank := p.Ranks[t.Name]
		up, chosen := p.Chosen[t.Name]
		fill := rank == 0 && p.All && (!chosen || up)
		if fill {
			last++
			rank = last
		}
		out[i].CoreRank, out[i].Fill, out[i].DeferLoading, out[i].Exposure = rank, fill, rank == 0, proto.ExposureEager
		if rank == 0 {
			out[i].Exposure = proto.ExposureLazy
		}
		out[i].WorkGuideTool = p.WorkGuide && registry.byName[t.Name].WorkGuide && !up
	}
	return out
}
