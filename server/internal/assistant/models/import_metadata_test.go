package models

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/pasteparse"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func testPtr[T any](v T) *T { return &v }

func TestCindyModelMetadata(t *testing.T) {
	var m pasteparse.CindyModel
	if err := json.Unmarshal([]byte(`{"id":"example","maxOutputTokens":32000,"supportsImageInput":true,"supportsToolCalls":false,
		"reasoning":true,"reasoningEfforts":["minimal","low","high"],"reasoningDefaultEffort":"high"}`), &m); err != nil {
		t.Fatal(err)
	}
	pm := cindyProviderModel(m)
	if pm.MaxOutputTokens != 32000 || pm.ImageInput == nil || !*pm.ImageInput || pm.ToolCalls == nil || *pm.ToolCalls || pm.NoEffort ||
		!slices.Equal(pm.Efforts, []string{"low", "high"}) || pm.AllEfforts != nil || pm.DefaultEffort != "high" {
		t.Fatalf("%+v", pm)
	}
	if pm := cindyProviderModel(pasteparse.CindyModel{ID: "plain", Reasoning: testPtr(false)}); !pm.NoEffort || pm.Efforts != nil {
		t.Fatalf("reasoning false: %+v", pm)
	}
	if pm := cindyProviderModel(pasteparse.CindyModel{ID: "unsaid", ReasoningEfforts: []string{"high"}}); pm.NoEffort || pm.MaxOutputTokens != 0 ||
		pm.ImageInput != nil || pm.ToolCalls != nil {
		t.Fatalf("nothing said: %+v", pm)
	}
}

// What says nothing is not read as a statement (#8796): null, an empty parameter or input list, a list with an entry
// of a shape it can't read, a partial parameter list; a none guessed from a whole parameter list gives way to the
// catalog's levels. Only an empty level list and the report's protocols: [] say "none".

func TestSavedEffortsFollowTheProvidersVocabulary(t *testing.T) {
	m := func(efforts, all []string, none bool, def string) proto.ProviderModel {
		return proto.ProviderModel{ID: "m", Efforts: efforts, AllEfforts: all, NoEffort: none, DefaultEffort: def}
	}
	claude, codex, direct := providerEffortVocab("launcher", "claude"), providerEffortVocab("", "codex"), providerEffortVocab("api", "")
	for _, tc := range []struct {
		name  string
		in    proto.ProviderModel
		vocab []string
		want  proto.ProviderModel
	}{
		{"claude drops minimal", m([]string{"low", "high"}, []string{"minimal", "low", "high"}, false, "high"), claude,
			m([]string{"low", "high"}, nil, false, "high")},
		{"codex keeps minimal and ultra", m([]string{"low", "high", "max"}, []string{"minimal", "high", "ultra"}, false, ""), codex,
			m([]string{"low", "high", "max"}, []string{"minimal", "high", "ultra"}, false, "")},
		{"codex drops none", m([]string{"low"}, []string{"none", "low"}, false, ""), codex, m([]string{"low"}, nil, false, "")},
		{"direct keeps none", m([]string{"low", "high"}, []string{"none", "low", "high"}, false, ""), direct,
			m([]string{"low", "high"}, []string{"none", "low", "high"}, false, "")},
		{"direct maps minimal and ultra", m([]string{"low", "max"}, []string{"minimal", "ultra"}, false, ""), direct,
			m([]string{"low", "max"}, nil, false, "")},
		{"levels changed by hand", m([]string{"high"}, []string{"minimal", "high", "ultra"}, false, ""), codex,
			m([]string{"high"}, nil, false, "")},
		{"words outside every list", m([]string{"low"}, []string{"light", "low", "extreme"}, false, ""), codex,
			m([]string{"low"}, nil, false, "")},
		{"chosen levels undo none", m([]string{"low"}, nil, true, ""), claude, m([]string{"low"}, nil, false, "")},
		{"a chosen default undoes none", m(nil, []string{"minimal"}, true, "low"), codex, m(nil, nil, false, "low")},
		{"none keeps no levels", m(nil, []string{"minimal"}, true, ""), codex, m(nil, nil, true, "")},
	} {
		got := settleSavedEfforts(tc.in, tc.vocab)
		if !slices.Equal(got.Efforts, tc.want.Efforts) || !slices.Equal(got.AllEfforts, tc.want.AllEfforts) ||
			got.NoEffort != tc.want.NoEffort || got.DefaultEffort != tc.want.DefaultEffort {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestSavedEffortDefaultOverridesNoEffort(t *testing.T) {
	if got := settleSavedEfforts(proto.ProviderModel{ID: "m", NoEffort: true, DefaultEffort: "high"}, proto.EffortLevels); got.NoEffort ||
		got.DefaultEffort != "high" {
		t.Fatalf("chosen default: %+v", got)
	}
}
