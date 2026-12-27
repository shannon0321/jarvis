package agyruntime

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyAGYPresetKeepsNativeReserveAndIndependentOverride(t *testing.T) {
	preset := proto.ContextWindowChoice{Tokens: 900000, UsableTokens: 786432, NativeSetting: "900K"}
	capability := proto.ModelContextCapability{
		Contract: "acp_context_v1", Version: "1.6.4", Evidence: "fixture", MeterBasis: "total",
		Windows: []proto.ContextWindowChoice{preset}, AutoCompact: &proto.ContextTokenRange{Min: 1, Max: 786432},
	}
	request := proto.ContextPolicy{ContextWindowTokens: new(900000), AutoCompactTokens: new(700000)}
	binding, err := contextpolicy.Bind("fixture", "model", "xhigh", "revision", &capability, nil, contextpolicy.Layer{Policy: &request})
	if err != nil {
		t.Fatal(err)
	}
	s := row{}
	setContextBinding(&s, binding)
	n := native{conversation: "thread", contextGeneration: "generation"}
	setNativeContext(&s, &n)
	profile := (&Runtime{}).profileFor(s)
	if profile.ContextPreset != "900K" || profile.CompactOverride != "700000" || profile.Window != 0 {
		t.Fatalf("distinct settings were lost: %+v", profile)
	}
	row := (*proto.Session)(&s.sessionRow)
	sample := contextUsageSample(*row, 786432)
	sample.Basis, sample.UsedTokens = "native_usage", proto.Int64(300001)
	harness.ObserveContext(row, harness.ContextPositionOf(*row), sample)
	if o := contextpolicy.Native(*row); o.SelectedWindowTokens != 900000 || o.UsableWindowTokens != 786432 {
		t.Fatalf("native windows = %+v", o)
	}
	report := contextpolicy.Project(*row)
	if report.State != contextpolicy.AwaitingConfirmation || report.LimitTokens != 786432 || report.ContextWindow != 786432 ||
		report.UsableWindowTokens != 786432 || report.AutoCompactAtTokens != 0 {
		t.Fatalf("window evidence and trigger evidence were mixed: %+v", report)
	}
}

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
