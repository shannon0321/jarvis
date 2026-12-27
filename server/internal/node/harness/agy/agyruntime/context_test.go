package agyruntime

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyAGYExportFencesTwoCheckpoints(t *testing.T) {
	s := row{}
	n := native{conversation: "native", contextGeneration: "generation", contextExport: 12, contextCycles: 1}
	applyContextHistoryLocked(&s, &n, agy.ContextSnapshot{Sequence: 14, Cycles: 3, Pre: 390000, Used: 9000, Model: "model-a"})
	applyContextHistoryLocked(&s, &n, agy.ContextSnapshot{Sequence: 13, Cycles: 2, Used: 450000})
	sample := contextpolicy.Native(proto.Session(s.sessionRow))
	if sample == nil || sample.NativeThread != "native" || sample.NativeModel != "model-a" || sample.Cycle != 2 || sample.UsedTokens == nil || *sample.UsedTokens != 9000 ||
		sample.CompactBoundary == nil || sample.CompactBoundary.Source != "agy.checkpoint" {
		t.Fatalf("native checkpoint changed by an older export: %+v", sample)
	}
	if got := contextpolicy.Project(proto.Session(s.sessionRow)); got.LimitTokens != 0 || got.State != contextpolicy.AwaitingConfirmation {
		t.Fatalf("export became an unverified full-context denominator: %+v", got)
	}
}
