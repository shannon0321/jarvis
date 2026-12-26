package extmgr

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// Settings › Wiring reads each connector's tools and state as the manager holds them, and nothing before the
// extensions are loaded; the manager's own features are announced beside the extensions'.
func TestWiringSources(t *testing.T) {
	h := newTestManager(t)
	h.connectors = connector.NewRegistry(nil)
	if err := h.addConnector(&exampleConnector{}); err != nil {
		t.Fatal(err)
	}
	sources, ready := h.WiringSources(t.Context())
	i := slices.IndexFunc(sources, func(s WiringSource) bool { return s.ID == "example" })
	if !ready || i < 0 {
		t.Fatalf("%v %+v", ready, sources)
	}
	got := sources[i]
	if got.Kind != WiringConnector || got.State != connector.StateOK || !got.Enabled || got.Pulls || got.Extension != "" ||
		!slices.Equal(got.Tools, []string{"example_read", "example_comment"}) {
		t.Fatalf("%+v", got)
	}
	if err := h.connectors.SetEnabled("example", false); err != nil {
		t.Fatal(err)
	}
	sources, _ = h.WiringSources(t.Context())
	if got = sources[slices.IndexFunc(sources, func(s WiringSource) bool { return s.ID == "example" })]; got.Enabled || got.State != connector.StateDisabled {
		t.Fatalf("switched off: %+v", got)
	}

	early := New(Options{Dir: t.TempDir(), Config: &Config{}, Logf: t.Logf, Features: []string{"demo_feature_v1"}})
	if _, ready := early.WiringSources(t.Context()); ready {
		t.Fatal("sources before the extensions are loaded")
	}
	if !slices.Contains(early.features(), "demo_feature_v1") || !slices.Contains(early.report().Features, "demo_feature_v1") {
		t.Fatalf("features: %v", early.features())
	}
}
