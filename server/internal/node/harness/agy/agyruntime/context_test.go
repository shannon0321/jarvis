package agyruntime

import (
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAGYContextKeepsItsWindowWhenTheFirstExportNamesTheModel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var snapshot agy.ContextSnapshot
		f := newFixture(t, func(cfg *RuntimeConfig) {
			cfg.ContextHistory = func(string) agy.ContextSnapshot { return snapshot }
			cfg.Window = func(string, string, string) int { return 410000 }
		})
		id, agent := f.started(t, nil)
		checkOpening := func() {
			t.Helper()
			reading := contextpolicy.Project(proto.Session(f.session(id).sessionRow))
			if reading.ContextWindow != 512000 || reading.UsedTokens != nil || reading.LimitTokens != 0 || reading.AutoCompactAtTokens != 0 {
				t.Fatalf("opening preset before ACP usage = %+v", reading)
			}
		}
		checkOpening()
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		checkOpening()
		snapshot = agy.ContextSnapshot{Sequence: 1}
		agent.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 128000, "size": 512000})
		synctest.Wait()
		if o := contextpolicy.Native(proto.Session(f.session(id).sessionRow)); o == nil || o.UsableWindowTokens != 512000 ||
			o.UsedTokens == nil || *o.UsedTokens != 128000 || o.Basis != contextpolicy.BasisNativeUsage {
			t.Fatalf("ACP usage = %+v", o)
		}

		snapshot = agy.ContextSnapshot{Sequence: 2, Model: "fixture-model", Used: 132000}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		row := proto.Session(f.session(id).sessionRow)
		if o := contextpolicy.Native(row); o == nil || o.NativeModel != "fixture-model" || o.UsableWindowTokens != 512000 {
			t.Fatalf("first model name discarded the ACP window: %+v", o)
		}
		checkCapacity := func(row proto.Session, used int64) {
			t.Helper()
			if reading := contextpolicy.Project(row); reading.State != contextpolicy.Effective || reading.LimitKind != contextpolicy.WindowCapacity ||
				reading.LimitTokens != 512000 || reading.UsedTokens == nil || *reading.UsedTokens != used ||
				reading.Basis != contextpolicy.BasisExportedInput || reading.AutoCompactAtTokens != 0 {
				t.Fatalf("exported capacity reading = %+v, want %d occupied tokens", reading, used)
			}
		}
		checkCapacity(row, 132000)

		prompt = f.prompted(t, agent, id, "checkpoint", "", 1)
		snapshot = agy.ContextSnapshot{Sequence: 3, Cycles: 1, Model: "fixture-model", Pre: 132000}
		agent.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 132000, "size": 512000})
		synctest.Wait()
		row = proto.Session(f.session(id).sessionRow)
		if reading := contextpolicy.Project(row); reading.UsedTokens != nil || reading.State != contextpolicy.AwaitingConfirmation || reading.CompactBoundary == nil {
			t.Fatalf("the checkpoint reused the pre-checkpoint occupation: %+v", reading)
		}
		snapshot = agy.ContextSnapshot{Sequence: 4, Cycles: 1, Model: "fixture-model", Used: 24000}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		checkCapacity(proto.Session(f.session(id).sessionRow), 24000)

		prompt = f.prompted(t, agent, id, "switch model", "", 2)
		snapshot = agy.ContextSnapshot{Sequence: 5, Cycles: 1, Model: "fixture-next", Used: 20000}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		row = proto.Session(f.session(id).sessionRow)
		if o := contextpolicy.Native(row); o == nil || o.NativeModel != "fixture-next" || o.UsableWindowTokens != 0 ||
			o.UsedTokens == nil || *o.UsedTokens != 20000 {
			t.Fatalf("model switch context = %+v", o)
		}
		if reading := contextpolicy.Project(row); reading.LimitTokens != 0 || reading.State != contextpolicy.AwaitingConfirmation {
			t.Fatalf("model switch projected the preceding window: %+v", reading)
		}
		f.close()
	})
}

func TestAGYOpeningContextNeedsAMatchingWindow(t *testing.T) {
	t.Parallel()
	n := native{conversation: "thread", contextGeneration: "generation"}
	open := func(model string) int64 {
		s := row{sessionRow: sessionRow{Model: model}}
		setNativeContext(&s, &n)
		return contextpolicy.Project(proto.Session(s.sessionRow)).ContextWindow
	}
	if got := open("fixture"); got != 0 {
		t.Fatalf("unreported window = %d", got)
	}
	n.initialContext = agy.ContextSnapshot{Model: "fixture", Window: 512000}
	if open("fixture") != 512000 || open("other") != 0 {
		t.Fatal("resumed window did not follow the exported model")
	}
}

func TestAGYContextPolicyPartialOverrideDoesNotApplyTheLegacyWindow(t *testing.T) {
	t.Parallel()
	preset := proto.ContextWindowChoice{Tokens: 512000, UsableTokens: 480000, NativeSetting: "512K"}
	capability := proto.ModelContextCapability{Contract: "acp_context_v1", Version: "1.6.4", Evidence: "fixture", DefaultWindowTokens: 512000,
		MeterBasis: contextpolicy.BasisTotal, Windows: []proto.ContextWindowChoice{preset}, AutoCompact: &proto.ContextTokenRange{Min: 1, Max: 480000}}
	for _, tc := range []struct {
		name            string
		policy          proto.ContextPolicy
		preset, compact string
	}{
		{name: "window", policy: proto.ContextPolicy{ContextWindowTokens: new(512000)}, preset: "512K"},
		{name: "compact", policy: proto.ContextPolicy{AutoCompactTokens: new(400000)}, compact: "400000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding, err := contextpolicy.Bind("fixture", "model", "", "revision", &capability, nil, contextpolicy.Layer{Policy: &tc.policy})
			if err != nil {
				t.Fatal(err)
			}
			s := row{sessionRow: sessionRow{Model: binding.Model}, nativeRow: nativeRow{Main: true, Window: 256000}}
			setContextBinding(&s, binding)
			profile := (&Runtime{}).profileFor(s)
			if profile.Window != 0 || profile.ContextPreset != tc.preset || profile.CompactOverride != tc.compact {
				t.Fatalf("partial policy leaked the legacy checkpoint window: %+v", profile)
			}
			setNativeContext(&s, &native{conversation: "thread", contextGeneration: "generation", profile: profile})
			if got := contextpolicy.Project(proto.Session(s.sessionRow)); got.ContextWindow != 512000 || got.LimitTokens != 0 {
				t.Fatalf("catalog window before ACP usage = %+v", got)
			}
		})
	}
}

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
	sample.Basis, sample.UsedTokens = contextpolicy.BasisNativeUsage, proto.Int64(300001)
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
