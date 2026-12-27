package models

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyValidateSelectionInheritsPerField(t *testing.T) {
	capability := &proto.ModelContextCapability{Contract: "thread_context_v1", Version: "0.177.3", Evidence: "fixture",
		MeterBasis: "total", DefaultWindowTokens: 400000, Window: &proto.ContextTokenRange{Min: 100000, Max: 900000},
		AutoCompact: &proto.ContextTokenRange{Min: 50000, Max: 810000}, UsablePercent: 95, AutoCompactPercent: 90,
		Defaults: &proto.ContextPolicy{ContextWindowTokens: new(400000), AutoCompactTokens: new(190000)}}
	catalog := proto.LauncherModels{Agent: "codex", CatalogFingerprint: "r1",
		Models: []proto.AgentModel{{ID: "model", Default: true, ContextCapability: capability}}}
	read := func(context.Context, bool) (proto.LauncherModels, error) { return catalog, nil }
	request := proto.ContextPolicy{AutoCompactTokens: new(240000)}
	req := SelectionRequest{Launcher: "fixture", Model: "model", ContextPeer: true,
		ContextLayers: func(proto.AgentModel) []contextpolicy.Layer {
			return []contextpolicy.Layer{
				{Policy: &request, Source: contextpolicy.Override},
				{Policy: &proto.ContextPolicy{ContextWindowTokens: new(600000)}, Source: contextpolicy.TierDefault},
				{Policy: &proto.ContextPolicy{ContextWindowTokens: new(500000)}, Source: contextpolicy.LauncherModelDefault},
				{Policy: &proto.ContextPolicy{ContextWindowTokens: new(450000)}, Source: contextpolicy.LauncherDefault},
			}
		}}
	selection, err := ValidateSelection(t.Context(), req, read)
	b := selection.ContextBinding
	if err != nil || b == nil || *b.Policy.ContextWindowTokens != 600000 || *b.Policy.AutoCompactTokens != 240000 ||
		b.WindowSource != contextpolicy.TierDefault || b.AutoCompactSource != contextpolicy.Override {
		t.Fatalf("selection = %+v, err = %v", b, err)
	}
	wantCode := func(want string) {
		t.Helper()
		_, err := ValidateSelection(t.Context(), req, read)
		if code, _ := contextpolicy.ErrorDetails(err); code != want {
			t.Fatalf("selection error = %v (%s), want %s", err, code, want)
		}
	}
	request.AutoCompactTokens = new(600000)
	wantCode(contextpolicy.OutOfRange)
	request.AutoCompactTokens = new(240000)
	catalog.Models[0].ContextCapability = nil
	wantCode(contextpolicy.Unverified)
	req.ContextPeer = false
	wantCode(contextpolicy.Unsupported)
}

func TestContextPolicyLauncherRefusesEachUndeclaredExplicitPolicy(t *testing.T) {
	l := StoredLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "fixture", Model: "default",
		ContextPolicy: &proto.ContextPolicy{AutoCompactTokens: new(200000)}}}
	in := LauncherInput{ContextPolicy: l.ContextPolicy}
	wantUnverified := func() {
		t.Helper()
		if code, _ := contextpolicy.ErrorDetails(in.CheckContext(l, nil)); code != contextpolicy.Unverified {
			t.Fatalf("undeclared explicit policy: %q", code)
		}
	}
	wantUnverified()
	l.Catalog = &proto.CatalogSpec{ContextModels: map[string]proto.ModelContextCapability{
		"default": {Contract: "thread_context_v1", Version: "0.177.3", Evidence: "fixture", MeterBasis: "total",
			DefaultWindowTokens: 400000, AutoCompact: &proto.ContextTokenRange{Min: 1, Max: 360000}},
	}}
	if err := in.CheckContext(l, nil); err != nil {
		t.Fatal(err)
	}
	l.ModelContextPolicies = map[string]proto.ContextPolicy{"another-model": {AutoCompactTokens: new(150000)}}
	wantUnverified()
}
