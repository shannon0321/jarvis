package agyruntime

import (
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func setContextBinding(s *row, binding *proto.LaunchBinding) {
	if binding == nil {
		return
	}
	var f proto.SessionFacets
	if s.Facets != nil {
		f = *s.Facets
	}
	f.ContextBinding, s.Facets = binding, &f
}

// applyContextHistoryLocked is the authority after an exported checkpoint.
// ACP's usage update carries no native step or checkpoint position.
func applyContextHistoryLocked(s *row, n *native, snapshot agy.ContextSnapshot) bool {
	if snapshot.Sequence <= n.contextExport || snapshot.Cycles < n.contextCycles {
		return false
	}
	setNativeContext(s, n)
	row := (*proto.Session)(&s.sessionRow)
	sample := proto.NativeObservation{
		NativeModel: snapshot.Model, Basis: "exported_input", NominalWindowTokens: int64(snapshot.Window),
	}
	cycles := snapshot.Cycles - n.contextCycles
	if cycles > 0 {
		sample.CompactBoundary = &proto.ContextBoundary{Source: "agy.checkpoint"}
		sample.Evidence = sample.CompactBoundary.Source
		if snapshot.Pre > 0 {
			sample.CompactBoundary.PreTokens = proto.Int64(int64(snapshot.Pre))
		}
	}
	if snapshot.Used > 0 {
		sample.UsedTokens, sample.Evidence = proto.Int64(int64(snapshot.Used)), "agy.planner_response"
	}
	harness.ObserveContextBoundaries(row, harness.ContextPositionOf(*row), cycles, sample)
	n.contextExport, n.contextCycles = snapshot.Sequence, snapshot.Cycles
	return true
}

func setNativeContext(s *row, n *native) {
	row := (*proto.Session)(&s.sessionRow)
	o := contextpolicy.Native(*row)
	if o == nil || o.Generation != n.contextGeneration {
		harness.StartContextGeneration(row, n.conversation, n.contextGeneration, contextpolicy.Binding(*row))
	}
}
