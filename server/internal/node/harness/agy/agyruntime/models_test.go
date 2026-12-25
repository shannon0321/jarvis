package agyruntime

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
)

func TestSessionModelsKeepTheCLIOrderAndGroupThinkingLevels(t *testing.T) {
	t.Parallel()
	c := catalogOf(&acp.ModelState{CurrentModelID: "alpha-high", AvailableModels: []acp.ModelInfo{
		{ModelID: "beta", Name: "Beta"},
		{ModelID: "alpha-low", Name: "Alpha (Low)"},
		{ModelID: "alpha-high", Name: "Alpha (High)"},
		{ModelID: "beta", Name: "Beta"},
		{Name: "No ID"},
	}})
	c.Policy = modelcatalog.Builtin("agy").Catalog
	got := c.pickerRows()
	if len(got) != 2 || got[0].ID != "beta" || got[1].Name != "Alpha" || !got[1].Default || !slices.Equal(got[1].Efforts, []string{"low", "high"}) {
		t.Fatalf("picker = %+v", got)
	}
	id, model, err := c.resolveModel(assistantwire.ModelSpec{ModelID: got[1].ID, Effort: "low"})
	if err != nil || id != "alpha-low" || model.DisplayName != "Alpha (Low)" {
		t.Fatalf("switch = %v, %v, %v", id, model, err)
	}
	if _, _, err := c.resolveModel(assistantwire.ModelSpec{ModelID: "missing"}); err == nil {
		t.Fatal("resolved a model the CLI does not offer")
	}
	if empty := catalogOf(nil); len(empty.Models) != 0 || empty.Default != "" {
		t.Fatalf("no models = %+v", empty)
	}
}

func TestNeonXHighSelectionResolvesAcrossFullCappedAndCollapsedCatalogs(t *testing.T) {
	t.Parallel()
	policy := modelcatalog.Builtin("agy").Catalog

	t.Run("full 1.5.22 catalog", func(t *testing.T) {
		t.Parallel()
		c := Catalog{
			Default: "gemini-4-neon-high",
			Policy:  policy,
			Models: map[string]Model{
				"gemini-4-neon-low":    {DisplayName: "Gemini 4 Neon (Low)"},
				"gemini-4-neon-medium": {DisplayName: "Gemini 4 Neon (Medium)"},
				"gemini-4-neon-high":   {DisplayName: "Gemini 4 Neon (High)"},
				"gemini-4-neon-xhigh":  {DisplayName: "Gemini 4 Neon (XHigh)"},
			},
		}
		sel, native, err := c.selection("gemini-4-neon-xhigh", "xhigh", true)
		if err != nil || sel.ModelID != "gemini-4-neon-xhigh" || sel.Effort != "xhigh" || native.DisplayName != "Gemini 4 Neon (XHigh)" {
			t.Fatalf("full catalog = %+v, %+v, %v", sel, native, err)
		}
		c.Order = []string{"gemini-4-neon-high"}
		sel, native, err = c.selection("gemini-4-neon-xhigh", "xhigh", true)
		if err != nil || sel.ModelID != "gemini-4-neon-xhigh" || sel.Effort != "xhigh" || native.DisplayName != "Gemini 4 Neon (XHigh)" {
			t.Fatalf("selector-filtered xhigh = %+v, %+v, %v", sel, native, err)
		}
	})

	t.Run("neon capped at high", func(t *testing.T) {
		t.Parallel()
		c := Catalog{
			Default: "gemini-4-neon-high",
			Policy:  policy,
			Models: map[string]Model{
				"gemini-4-neon-low":    {DisplayName: "Gemini 4 Neon (Low)"},
				"gemini-4-neon-medium": {DisplayName: "Gemini 4 Neon (Medium)"},
				"gemini-4-neon-high":   {DisplayName: "Gemini 4 Neon (High)"},
			},
		}
		for _, effort := range []string{"xhigh", ""} {
			sel, native, err := c.selection("gemini-4-neon-xhigh", effort, effort != "")
			if err != nil || sel.ModelID != "gemini-4-neon-high" || sel.Effort != "high" || native.DisplayName != "Gemini 4 Neon (High)" {
				t.Fatalf("capped (%q) = %+v, %+v, %v", effort, sel, native, err)
			}
		}
		sel, native, err := c.selection("gemini-4-neon-xhigh", "low", true)
		if err != nil || sel.ModelID != "gemini-4-neon-low" || sel.Effort != "low" || native.DisplayName != "Gemini 4 Neon (Low)" {
			t.Fatalf("capped explicit lower effort = %+v, %+v, %v", sel, native, err)
		}
	})

	t.Run("collapsed Gemini 4 Neon", func(t *testing.T) {
		t.Parallel()
		for _, id := range []string{"gemini-4-neon", "native-neon"} {
			c := Catalog{
				Default: id,
				Policy:  policy,
				Models: map[string]Model{
					id: {DisplayName: "Gemini 4 Neon"},
				},
			}
			for _, spec := range []assistantwire.ModelSpec{
				{ModelID: "gemini-4-neon-xhigh", Effort: "xhigh"},
				{ModelID: "gemini-4-neon-xhigh"},
				{ModelID: "gemini-4-neon", Effort: "xhigh"},
			} {
				sel, native, err := c.selection(spec.ModelID, spec.Effort, spec.Effort != "")
				if err != nil || sel.ModelID != id || sel.Effort != "" || native.DisplayName != "Gemini 4 Neon" {
					t.Fatalf("collapsed %s (%+v) = %+v, %+v, %v", id, spec, sel, native, err)
				}
			}
		}
	})
}
