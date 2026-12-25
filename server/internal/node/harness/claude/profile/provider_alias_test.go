package profile

import (
	"maps"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// providerAliasModel, the rule claudeProvider.Environment maps a tier alias asked for by: the provider's field for that tier when it
// names a model, else its default model; an alias in a field counts as empty.
func TestProviderAliasModel(t *testing.T) {
	l := proto.ManagedLauncher{Model: "m1", OpusModel: "o1", SonnetModel: "sonnet", HaikuModel: "", SmallModel: "s1", FableModel: "f1"}
	want := map[string]string{"opus": "o1", "best": "o1", "opusplan": "o1", "sonnet": "m1", "haiku": "s1", "fable": "f1",
		"default": "m1", "inherit": "m1", "m9": "m9", "": "", "opus[1m]": "o1[1m]", "sonnet[1m]": "m1[1m]", "m9[1m]": "m9[1m]"}
	got := map[string]string{}
	for m := range want {
		got[m] = providerAliasModel(l, m)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := providerAliasModel(proto.ManagedLauncher{Model: "opus"}, "sonnet"); got != "" {
		t.Fatalf("nothing concrete: %q", got)
	}
	if got := providerAliasModel(proto.ManagedLauncher{OpusModel: "o1[1m]"}, "opus[1m]"); got != "o1[1m]" {
		t.Fatalf("a field marked already: %q", got)
	}
	// The conversation's model as the process runs it: opus[1m] on a gateway keeps its 1M window though the
	// provider declares none for the model.
	l2 := proto.ManagedLauncher{Name: "gw", BaseURL: "https://gw.example.com", Model: "m1", OpusModel: "route/claude-opus-4-6"}
	if env := (ProviderPolicy{Capacity: func(proto.ManagedLauncher, string) int { return 0 }}).Environment(l2, "opus[1m]", "", false); env["ANTHROPIC_MODEL"] != "route/claude-opus-4-6[1m]" {
		t.Fatalf("ANTHROPIC_MODEL=%q", env["ANTHROPIC_MODEL"])
	}
}
