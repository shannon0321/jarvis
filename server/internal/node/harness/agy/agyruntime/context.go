package agyruntime

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func contextUsageSample(s proto.Session, size int64) proto.NativeObservation {
	sample := proto.NativeObservation{UsableWindowTokens: size, Evidence: "acp.usage_update"}
	if binding := contextpolicy.Binding(s); binding != nil && binding.WindowChoice != nil {
		choice := binding.WindowChoice
		if size == int64(cmp.Or(choice.UsableTokens, choice.Tokens)) || size == int64(choice.Tokens) {
			sample.SelectedWindowTokens = int64(choice.Tokens)
		} else if binding.Capability != nil {
			for _, other := range binding.Capability.Windows {
				if size == int64(cmp.Or(other.UsableTokens, other.Tokens)) {
					sample.SelectedWindowTokens = int64(other.Tokens)
					break
				}
			}
		}
	}
	return sample
}

func setContextBinding(s *row, binding *proto.LaunchBinding) {
	if binding == nil {
		return
	}
	var f proto.SessionFacets
	if s.Facets != nil {
		f = *s.Facets
	}
	f.ContextBinding, f.NativeContext = binding, nil
	s.Facets = &f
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
		NativeModel: snapshot.Model, NominalWindowTokens: int64(snapshot.Window),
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
	if sample.UsedTokens != nil || cycles > 0 {
		sample.Basis = contextpolicy.BasisExportedInput
	}
	harness.ObserveContextBoundaries(row, harness.ContextPositionOf(*row), cycles, sample)
	n.contextExport, n.contextCycles = snapshot.Sequence, snapshot.Cycles
	return true
}

func setNativeContext(s *row, n *native) {
	row := (*proto.Session)(&s.sessionRow)
	o := contextpolicy.Native(*row)
	if o == nil || o.Generation != n.contextGeneration {
		binding := contextpolicy.Binding(*row)
		harness.StartContextGeneration(row, n.conversation, n.contextGeneration, binding)
		// The host applies a preset, independently of the exact checkpoint override.
		preset := cmp.Or(n.profile.ContextPreset, agy.ContextWindowPreset(n.profile.Window))
		window := agy.ParseContextWindowPreset(preset)
		model := cmp.Or(s.Model, n.appliedModel())
		if window == 0 && proto.SameLauncherModel(model, n.initialContext.Model) {
			window = n.initialContext.Window
		}
		if window == 0 && binding != nil && proto.SameLauncherModel(model, binding.Model) && binding.Capability != nil && binding.Capability.Evidence != "" {
			window = binding.Capability.DefaultWindowTokens
		}
		harness.DeclareContextWindow(row, window)
	}
}
