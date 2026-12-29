package modelcatalog

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestVariantCatalogCombinesNativeIDsAndLabelVariants(t *testing.T) {
	t.Parallel()
	policy := Policy{EffortVariantSuffixes: []string{"minimal", "low", "medium", "high", "xhigh"}}
	models := policy.Normalize([]proto.AgentModel{
		{ID: "example-7-high", Name: "Example 7 (High)", Secondary: true},
		{ID: "example-7-minimal", Name: "Example 7 (Minimal)", Default: true},
		{ID: "native-a", Name: "Another (Low)"},
		{ID: "native-b", Name: "Another (XHigh)"},
		{ID: "native-c", Name: "Another (Preview)"},
	})
	if len(models) != 3 {
		t.Fatalf("catalog = %+v", models)
	}
	if model := models[0]; model.Name != "Example 7" || model.Family != "example-7" || model.Secondary ||
		model.DefaultEffort != "minimal" || !slices.Contains(model.Aliases, "example-7-high") ||
		!reflect.DeepEqual(model.Variants, map[string]string{"minimal": "example-7-minimal", "high": "example-7-high"}) {
		t.Fatalf("family = %+v", model)
	}
	if model := models[1]; !slices.Equal(model.Efforts, []string{"low", "xhigh"}) || model.Name != "Another" {
		t.Fatalf("label variants = %+v", model)
	}
	if id, parameter, ok := resolveSelection(models, "example-7-minimal", "high"); !ok || id != "example-7-high" || parameter != "" {
		t.Fatalf("resolve = %q / %q / %v", id, parameter, ok)
	}
	if _, _, ok := resolveSelection(models, "example-7", "medium"); ok {
		t.Fatal("unlisted effort resolved")
	}
	if id, _, ok := resolveSelection(models, "example-7-high", ""); !ok || id != "example-7-high" {
		t.Fatalf("saved concrete ID resolved as %q", id)
	}
}

func TestResolveNativeModelReversesThePickerCatalog(t *testing.T) {
	t.Parallel()
	for _, sep := range []string{"-", "@"} {
		policy := Policy{VariantSeparator: sep, EffortVariantSuffixes: []string{"low", "high", "xhigh"}}
		raw := []proto.AgentModel{
			{ID: "neon" + sep + "high", Default: true},
			{ID: "neon" + sep + "xhigh"},
			{ID: "carbon" + sep + "high"},
			{ID: "other", Efforts: []string{"low"}},
		}
		picker := policy.Normalize(raw)
		for _, rows := range [][]proto.AgentModel{raw, picker} {
			for _, row := range picker[:2] {
				for _, effort := range row.Efforts {
					id, nativeEffort, ok := ResolveNativeModel(rows, policy, row.Family, effort)
					if !ok || id != row.Variants[effort] || nativeEffort != "" {
						t.Errorf("%s %s = %q / %q / %t", row.Family, effort, id, nativeEffort, ok)
					}
				}
			}
			for _, tc := range []struct{ model, effort, id, nativeEffort string }{
				{"neon", "auto", "neon" + sep + "high", ""},
				{"neon" + sep + "xhigh", "", "neon" + sep + "xhigh", ""},
				{"other", "low", "other", "low"},
				{"carbon", "xhigh", "", ""},
				{"unknown", "", "", ""},
			} {
				id, effort, ok := ResolveNativeModel(rows, policy, tc.model, tc.effort)
				if ok != (tc.id != "") || id != tc.id || effort != tc.nativeEffort {
					t.Errorf("%+v: %q / %q / %t", tc, id, effort, ok)
				}
			}
		}
	}
}

func TestParameterDefaultsCompleteGatewayMetadataAndPreserveNativeChoices(t *testing.T) {
	t.Parallel()
	policy := Policy{DefaultEfforts: []string{"low", "medium", "high"}, DefaultEffort: "high"}
	models := []proto.AgentModel{
		{ID: "new-model"},
		{ID: "single-level", Efforts: []string{"low"}, DefaultEffort: "low"},
		{ID: "no-levels", Efforts: []string{}},
		{ID: "off", DefaultEffort: "none"},
		{ID: "native-single", Efforts: []string{"high"}, DefaultEffort: "high"},
		{ID: "native-multiple", Efforts: []string{"minimal", "xhigh", "future"}, DefaultEffort: "minimal"},
	}
	for i := range models {
		models[i] = policy.GatewayEfforts(models[i])
	}
	for _, model := range models[:4] {
		if !slices.Equal(model.Efforts, policy.DefaultEfforts) || model.DefaultEffort != "high" {
			t.Fatalf("gateway model = %+v", model)
		}
	}
	if !slices.Equal(models[4].Efforts, []string{"high"}) || !slices.Equal(models[5].Efforts, []string{"minimal", "xhigh", "future"}) {
		t.Fatalf("catalog = %+v", models)
	}
}

func TestManagerProjectionKeepsNativeModelsWithNoEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ launcher, engine, label, highest string }{
		{"claude", "claude", "Claude Code", "max"},
		{"codex-relay", "codex", "codex-relay", "xhigh"}, // a wrapper has no name but its own
	} {
		catalog := Project(tc.launcher, proto.LauncherModels{Agent: tc.engine, CatalogOrder: true,
			Models: []proto.AgentModel{{ID: "fixture", Efforts: []string{"none"}, DefaultEffort: "none"}}})
		if catalog.DisplayName != tc.label || catalog.SupportsStartEffort || len(catalog.Models[0].Efforts) != 0 {
			t.Fatalf("%s: %+v", tc.launcher, catalog)
		}
	}
	if got := DisplayName("agy", "agy", "agy"); got != "Antigravity" {
		t.Fatalf("legacy launcher display = %q", got)
	}
	if got := DisplayName("agy", "agy", "Custom label"); got != "Custom label" {
		t.Fatalf("reported launcher display = %q", got)
	}
}

func TestCodexPickerPreservesNativeEffortsAcrossProjections(t *testing.T) {
	t.Parallel()
	for _, ordered := range []bool{false, true} {
		catalog := Project("codex-relay", proto.LauncherModels{Agent: "codex", CatalogOrder: ordered, Models: []proto.AgentModel{
			{ID: "gpt-6.2-sol", Efforts: []string{"ultra", "xhigh", "high", "max", "low", "medium", "medium"}, DefaultEffort: "low"},
			{ID: "gpt-6.2-astra", Efforts: []string{"ultra", "future", "xhigh", "low", "max", "high", "medium"}, DefaultEffort: "future"},
			{ID: "low-only", Efforts: []string{"low"}, DefaultEffort: "low"},
			{ID: "nonstandard-only", Efforts: []string{"max", "ultra"}, DefaultEffort: "max"},
			{ID: "no-reasoning", Efforts: []string{}},
		}})
		want := [][]string{{"low", "medium", "high", "xhigh", "max", "ultra"}, {"low", "medium", "high", "xhigh", "max", "ultra", "future"}, {"low"}, {"max", "ultra"}, {}}
		defaults := []string{"low", "future", "low", "max", ""}
		for i, model := range catalog.Models {
			if !slices.Equal(model.Efforts, want[i]) || model.DefaultEffort != defaults[i] {
				t.Errorf("ordered=%t %s: efforts %v, default %q, want %v and %q", ordered, model.ID,
					model.Efforts, model.DefaultEffort, want[i], defaults[i])
			}
		}
		if _, effort, ok := resolveSelection(catalog.Models, "gpt-6.2-astra", "future"); !ok || effort != "future" {
			t.Fatalf("native selection was lost: %q, %v", effort, ok)
		}
		catalog.Models[4].Efforts = nil // Empty efforts are omitted when the node sends its ordered catalog.
		if model := Project("codex-relay", catalog).Models[4]; len(model.Efforts) != 0 {
			t.Errorf("empty choices were replaced by %v", model.Efforts)
		}
	}
	if model := Project("claude", proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{
		{ID: "fixture", Efforts: []string{"high", "max"}, DefaultEffort: "max"},
	}}).Models[0]; !slices.Equal(model.Efforts, []string{"high", "max"}) || model.DefaultEffort != "max" {
		t.Errorf("Claude lost its native max: %+v", model)
	}
}

func TestManagedLauncherAllowsEffort(t *testing.T) {
	t.Parallel()
	l := proto.ManagedLauncher{
		Name:        "wrapped",
		Model:       "sonnet",
		CatalogOnly: true,
		Models: []proto.ProviderModel{
			{ID: "sonnet", Efforts: []string{"low", "high"}},
			{ID: "plain", NoEffort: true},
			{ID: "open"},
		},
	}
	for _, tc := range []struct {
		model, effort string
		want          bool
	}{
		{"plain", "", true},
		{"plain", "auto", true},
		{"plain", "high", false},
		{"sonnet", "high", true},
		{"sonnet", "max", false},
		{"", "high", true},
		{"", "max", false},
		{"open", "max", true},
		{"unlisted", "high", true},
	} {
		if got := AllowsEffort(l, tc.model, tc.effort); got != tc.want {
			t.Errorf("AllowsEffort(%q, %q) = %v, want %v", tc.model, tc.effort, got, tc.want)
		}
	}
}

func TestNamedAliasesShareOneRowAndPreserveNativeEffortTargets(t *testing.T) {
	t.Parallel()
	p := Builtin("agy").Catalog
	models := p.Normalize([]proto.AgentModel{
		{ID: "legacy-light", Name: "Example Lite"},
		{ID: "example-lite", Name: "Example Lite"},
		{ID: "legacy-light-low", Name: "Example Lite"},
		{ID: "example-lite-high", Name: "Example Lite", Default: true},
	})
	if len(models) != 1 || !models[0].Default || !slices.Equal(models[0].Efforts, []string{"low", "high"}) {
		t.Fatalf("collapsed models = %+v", models)
	}
	if id, _, ok := resolveSelection(models, "legacy-light", "low"); !ok || id != "legacy-light-low" {
		t.Fatalf("legacy effort selection = %q, %v", id, ok)
	}
}

func TestLaunchersInheritEngineEffortsAlongsideNativeVariants(t *testing.T) {
	t.Parallel()
	standard := []string{"low", "medium", "high", "xhigh"}
	for _, tc := range []struct {
		name, engine, label string
		levels              []string
	}{
		{"claude", "claude", "Claude Code", []string{"low", "medium", "high", "max"}},
		{"codex", "codex", "Codex", standard},
		{"codex-relay", "codex", "", standard},
		{"managed-gateway", "codex", "", standard},
	} {
		profile := ForLauncher(tc.name, tc.engine)
		model := profile.Catalog.GatewayEfforts(proto.AgentModel{ID: "gateway-model-max", Efforts: []string{"none"}})
		if profile.DisplayName != tc.label || !profile.Catalog.SupportsEffort() ||
			model.ID != "gateway-model-max" || !slices.Equal(model.Efforts, tc.levels) {
			t.Errorf("%s: profile=%+v, model=%+v", tc.name, profile, model)
		}
	}
	for _, tc := range []struct{ name, engine, sep string }{{"agy", "agy", "-"}} {
		policy := ForLauncher(tc.name, tc.engine).Catalog
		rows := policy.Normalize([]proto.AgentModel{
			{ID: "native" + tc.sep + "low"}, {ID: "native" + tc.sep + "high"},
		})
		if len(rows) != 1 || !slices.Equal(rows[0].Efforts, []string{"low", "high"}) {
			t.Fatalf("%s native variants = %+v", tc.name, rows)
		}
		if id, parameter, ok := resolveSelection(rows, rows[0].ID, "high"); !ok || id != "native"+tc.sep+"high" || parameter != "" {
			t.Fatalf("%s native selection = %q / %q / %v", tc.name, id, parameter, ok)
		}
	}
}

func TestOrderedCatalogLabelsUseTheConcreteModelVersion(t *testing.T) {
	t.Parallel()
	catalog := Project("claude", proto.LauncherModels{Agent: "claude", CatalogOrder: true, Models: []proto.AgentModel{
		{ID: "default", Name: "Default (recommended)", Resolved: "claude-opus-5-5[1m]", Default: true},
		{ID: "opus", Name: "Claude Opus", CompactName: "Opus", Resolved: "claude-opus-5-5"},
		{ID: "claude-fable-5-2", Name: "Fable"},
		{ID: "sonnet", Name: "Custom endpoint", Resolved: "claude-sonnet-4-6"},
		{ID: "haiku", Name: "Haiku"},
	}})
	got := catalog.Models
	if got[0].Name != "Default (recommended)" || got[0].Resolved != "claude-opus-5-5[1m]" ||
		got[1].ID != "opus" || got[1].Name != "Claude Opus 5.5" || got[1].CompactName != "Opus 5.5" ||
		got[2].Name != "Fable 5.2" || got[3].Name != "Custom endpoint" || got[4].Name != "Haiku" {
		t.Fatalf("projected names = %+v", got)
	}
	if again := Project("claude", catalog); again.Models[1].Name != got[1].Name {
		t.Fatalf("the same catalog was relabeled on read: %+v", again.Models[1])
	}
}

// The provider's display name stays available even when the narrow UI uses its compact metadata.
func TestCompactNamesFollowCatalogPolicy(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct{ profile, name, compact string }{
		{"agy", "Gemini 4 Carbon", "Carbon"},
		{"agy", "Gemini 4 Neon", "Neon"},
		{"claude", "Claude Opus 5.5", "Opus 5.5"},
		{"codex", "GPT-6.2 Sol", "6.2 Sol"},
		{"example", "Custom model", ""},
	} {
		row := Builtin(scenario.profile).Catalog.Normalize([]proto.AgentModel{{ID: "example", Name: scenario.name}})[0]
		if row.Name != scenario.name || row.CompactName != scenario.compact {
			t.Errorf("%s catalog returned name=%q compact=%q", scenario.profile, row.Name, row.CompactName)
		}
	}
}

func TestResolveNativeModelClampsVariantIDAndAcceptsCollapsedSingleModel(t *testing.T) {
	t.Parallel()
	policy := Builtin("agy").Catalog
	capped := []proto.AgentModel{
		{ID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
		{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)", Default: true},
	}
	for _, effort := range []string{"xhigh", ""} {
		if id, param, ok := ResolveNativeModel(capped, policy, "gemini-4-neon-xhigh", effort); !ok || id != "gemini-4-neon-high" || param != "" {
			t.Fatalf("capped %q = %q / %q / %t", effort, id, param, ok)
		}
	}
	collapsed := []proto.AgentModel{{ID: "gemini-4-neon", Name: "Gemini 4 Neon", Default: true}}
	for _, tc := range []struct{ model, effort string }{
		{"gemini-4-neon-xhigh", "xhigh"},
		{"gemini-4-neon-xhigh", ""},
		{"gemini-4-neon", "xhigh"},
	} {
		if id, param, ok := ResolveNativeModel(collapsed, policy, tc.model, tc.effort); !ok || id != "gemini-4-neon" || param != "" {
			t.Fatalf("collapsed %+v = %q / %q / %t", tc, id, param, ok)
		}
	}
}

// resolveSelection is a catalog selection as the concrete ID and parameter a CLI reads: an unknown model passes
// through without an effort.
func resolveSelection(rows []proto.AgentModel, model, effort string) (id, parameter string, ok bool) {
	id, parameter, found, ok := resolve(rows, model, effort)
	if !found {
		return model, effort, model != "" && effort == ""
	}
	return id, parameter, ok
}

// One rule for a thinking level, wherever it is named: what the CLI declares, and what its catalog lists. A level that
// only a catalog knows needs no list of ours to be widened, and a word nobody knows is refused where the CLI is known.
func TestAccepts(t *testing.T) {
	codexLists := []string{"low", "medium", "high", "persistent"}
	for _, tc := range []struct {
		engine string
		listed []string
		levels string
		want   bool
	}{
		{"claude", nil, "low medium high xhigh max", true},
		{"claude", nil, "auto minimal ultra none persistent huge", false},
		{"claude", []string{"persistent"}, "persistent", true},
		{"codex", nil, "minimal low medium high xhigh max ultra", true},
		{"codex", nil, "persistent none huge", false},
		{"codex", codexLists, "persistent ultra", true},
		{"agy", nil, "low max", true},
		{"agy", nil, "minimal ultra", false},
		{"agy", []string{"minimal"}, "minimal", true},
		{"a-runtime's-own", nil, "low max", true},
		{"a-runtime's-own", nil, "ultra", false},
		{"", nil, "none minimal low max ultra", true}, // nobody can say which CLI: a level that one of them has
		{"", nil, "auto persistent huge high;rm", false},
	} {
		for _, level := range strings.Fields(tc.levels) {
			if got := Accepts(tc.engine, tc.listed, level); got != tc.want {
				t.Errorf("Accepts(%q, %v, %q) = %v, want %v", tc.engine, tc.listed, level, got, tc.want)
			}
		}
		if !Accepts(tc.engine, tc.listed, "") {
			t.Errorf("no level is refused for %q", tc.engine)
		}
	}
}

// Main's automatic rollover must trigger strictly below every native CLI's compaction threshold so Main rolls over
// cleanly before any CLI compacts the conversation behind Persona's back.
func TestMainRolloverIsBelowEveryCLIsCompactionThreshold(t *testing.T) {
	t.Parallel()
	for engine, decl := range profiles {
		for _, rule := range decl.ContextRules {
			cap := rule.Capability
			if cap.AutoCompact != nil && cap.AutoCompact.Max > 0 {
				if harnesspolicy.MainRolloverTrigger >= cap.AutoCompact.Max {
					t.Errorf("%s (%s): MainRolloverTrigger (%d) >= auto_compact.max (%d)", engine, rule.Pattern, harnesspolicy.MainRolloverTrigger, cap.AutoCompact.Max)
				}
			}
			for _, w := range cap.Windows {
				usable := cmp.Or(w.UsableTokens, w.Tokens)
				compactAt := usable
				if cap.CompactWindowOffset > 0 && usable > cap.CompactWindowOffset {
					compactAt = usable - cap.CompactWindowOffset
				}
				if got := harnesspolicy.MainRolloverTokens(w.Tokens); got >= compactAt {
					t.Errorf("%s (%s) nominal window %d: MainRolloverTokens(%d) = %d >= compaction threshold %d", engine, rule.Pattern, w.Tokens, w.Tokens, got, compactAt)
				}
				if got := harnesspolicy.MainRolloverTokens(usable); got >= compactAt {
					t.Errorf("%s (%s) usable window %d: MainRolloverTokens(%d) = %d >= compaction threshold %d", engine, rule.Pattern, usable, usable, got, compactAt)
				}
			}
			if cap.DefaultWindowTokens > 0 && cap.CompactWindowOffset > 0 {
				for _, w := range []int{cap.DefaultWindowTokens, 1_000_000} {
					compactAt := w - cap.CompactWindowOffset
					if got := harnesspolicy.MainRolloverTokens(w); got >= compactAt {
						t.Errorf("%s (%s) window %d: MainRolloverTokens = %d >= compaction threshold %d", engine, rule.Pattern, w, got, compactAt)
					}
				}
			}
		}
	}
	// Codex defaults to 90% auto-compact (codex_cache.go); Main rollover must stay below it on every standard window.
	for _, window := range []int{200_000, 256_000, 400_000, 1_000_000} {
		compactAt := window * 90 / 100
		if got := harnesspolicy.MainRolloverTokens(window); got >= compactAt {
			t.Errorf("codex window %d: MainRolloverTokens = %d >= 90%% compaction (%d)", window, got, compactAt)
		}
	}
}
