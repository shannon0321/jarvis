package catalogsrc

import (
	"context"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyCatalogVersionAndOverrides(t *testing.T) {
	profile := modelcatalog.Builtin("claude")
	spec := profile.Spec
	spec.Source = modelcatalog.Source{Kind: "static", Models: []proto.AgentModel{
		{ID: "sonnet", Default: true, Variants: map[string]string{"extended": "sonnet[1m]"}},
		{ID: "uncatalogued"},
		{ID: "declared", Resolved: "fixture-model"},
	}}
	spec.ContextModels = map[string]proto.ModelContextCapability{
		"fixture-model": {Version: "2.1.358", Contract: "messages_context_v1", Evidence: "fixture-gateway", DefaultWindowTokens: 200000},
	}
	for _, tc := range []struct {
		name, version, endpoint, wantedEvidence, wantedReason string
	}{
		{"native", "2.1.358", "", "get_context_usage", ""},
		{"old binary", "2.1.329", "", "", "launcher_version_unverified"},
		{"separate gateway", "2.1.358", "https://example.invalid", "", "model_context_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probes := 0
			r := New(Dependencies{ContextRules: profile.ContextRules,
				ContextEndpoint: func(context.Context, string) (string, error) { return tc.endpoint, nil },
				Exec: func(_ context.Context, argv, _ []string) ([]byte, error) {
					probes++
					if !slices.Equal(argv, []string{"--version"}) {
						t.Fatalf("unexpected probe %q", argv)
					}
					return []byte(tc.version + " (fixture)"), nil
				},
			})
			catalog, err := r.Read(t.Context(), spec, false)
			if err != nil || probes != 1 || len(catalog.Models) != 3 {
				t.Fatalf("catalog = %+v, probes = %d, err = %v", catalog, probes, err)
			}
			base, other, declared := catalog.Models[0].ContextCapability, catalog.Models[1].ContextCapability, catalog.Models[2].ContextCapability
			if base == nil || base.Evidence != tc.wantedEvidence || base.Reason != tc.wantedReason ||
				other == nil || other.Evidence != "" || declared == nil || declared.DefaultWindowTokens != 200000 {
				t.Fatalf("default %+v, unknown %+v, exact %+v", base, other, declared)
			}
			if tc.name == "native" && (base.CompactWindowOffset != 33000 || base.AutoCompact.Min+base.CompactWindowOffset != 100000 ||
				len(base.Windows) != 2 || base.Windows[1].NativeModel != "sonnet[1m]") {
				t.Fatalf("native model lacks the observed window and compact settings: %+v", base)
			}
		})
	}
}

func TestContextPolicyCatalogSeriesAndOutputReserve(t *testing.T) {
	profile := modelcatalog.Builtin("agy")
	spec := profile.Spec
	spec.Source = modelcatalog.Source{Kind: "static", Models: []proto.AgentModel{
		{ID: "fixture-native", Family: "gemini-4-neon"},
		{ID: "gemini-4-argon-high"},
	}}
	r := New(Dependencies{ContextRules: profile.ContextRules, Exec: func(context.Context, []string, []string) ([]byte, error) {
		return []byte("1.6.4"), nil
	}})
	catalog, err := r.Read(t.Context(), spec, false)
	if err != nil {
		t.Fatal(err)
	}
	neon, argon := catalog.Models[0].ContextCapability, catalog.Models[1].ContextCapability
	if neon == nil || argon == nil || neon.Reason != "native_trigger_unconfirmed" ||
		neon.Windows[2].UsableTokens != 786432 || argon.Windows[2].UsableTokens != 0 {
		t.Fatalf("Neon %+v, Argon %+v", neon, argon)
	}
}
