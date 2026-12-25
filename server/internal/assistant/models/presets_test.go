package models

import (
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"os"
	"slices"
	"testing"
)

// A launcher that only happens to point at a vendor's public endpoint does not get the built-in preset's models; one
// added from the preset does.
func TestBuiltinPresetsMatchLaunchersOnlyByID(t *testing.T) {
	raw, err := os.ReadFile("../presets_builtin.json")
	if err != nil {
		t.Fatal(err)
	}
	d := New(Dependencies{BuiltinPresets: string(raw)})
	builtin := d.builtinLauncherPresets(i18n.ZhHans, true)
	i := slices.IndexFunc(builtin, func(p assistantwire.LauncherPreset) bool { return p.ID == "builtin/glm" })
	if i < 0 {
		t.Fatal("no builtin/glm")
	}
	glm := builtin[i]
	if _, ok := presetFor(builtin, "", glm.BaseURL); ok {
		t.Fatal("a built-in preset matched by address")
	}
	pr, ok := presetFor(builtin, "builtin/glm", glm.BaseURL)
	if !ok || pr.ID != "builtin/glm" {
		t.Fatalf("by id: %+v %v", pr, ok)
	}
	res := withPresetModels(proto.LauncherModels{}, pr)
	if len(res.Models) == 0 || res.Models[0].Description != pr.DisplayName || pr.DisplayName == pr.Name {
		t.Fatalf("models labelled with the localized name: %+v (%q / %q)", res.Models, pr.DisplayName, pr.Name)
	}
	// A plugin's preset on the same gateway still matches by address.
	plugin := append(slices.Clone(builtin), assistantwire.LauncherPreset{ID: "team/gw", Extension: "team", Kind: "launcher", BaseURL: "https://gw.example.com/"})
	if pr, ok := presetFor(plugin, "", "https://GW.example.com"); !ok || pr.ID != "team/gw" {
		t.Fatalf("plugin preset by address: %+v %v", pr, ok)
	}
}

func TestPresetForPrefersTheAddedFromPresetThenTheGateway(t *testing.T) {
	presets := []assistantwire.LauncherPreset{
		{ID: "gw/api", Kind: "api", BaseURL: "https://gw.example.com"},
		{ID: "gw/team", Kind: "launcher", BaseURL: "https://gw.example.com/"},
		{ID: "gw/relay", Kind: "launcher", BaseURL: "https://relay.example.com"},
	}
	if pr, ok := presetFor(presets, "gw/relay", "https://gw.example.com"); !ok || pr.ID != "gw/relay" {
		t.Fatal("the preset it was added from wins:", pr.ID, ok)
	}
	if pr, ok := presetFor(presets, "", "HTTPS://GW.example.com"); !ok || pr.ID != "gw/team" {
		t.Fatal("by gateway, launcher kind only, case and trailing slash ignored:", pr.ID, ok)
	}
	if _, ok := presetFor(presets, "", "https://other.example.com"); ok {
		t.Fatal("no preset for another gateway")
	}
	if _, ok := presetFor(presets, "", ""); ok {
		t.Fatal("no gateway matches nothing")
	}
}

func TestWithPresetModelsKeepsTheLaunchersOwnFirst(t *testing.T) {
	res := proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{
		{ID: "default", Default: true}, {ID: "opus", Resolved: "m-1"}, {ID: "m-2"},
	}}
	pr := assistantwire.LauncherPreset{Name: "Example Gateway", Models: []extwire.ProviderModel{
		{ID: "m-1"}, {ID: "m-2"}, {ID: "m-3", Name: "Model Three"}, {ID: ""}, {ID: "m-4"}, {ID: "m-3"},
	}}
	got := withPresetModels(res, pr).Models
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if fmt.Sprint(ids) != "[default opus m-2 m-3 m-4]" {
		t.Fatal(ids)
	}
	if got[3].Name != "Model Three" || got[3].Description != "Example Gateway" || got[4].Name != "m-4" {
		t.Fatalf("%+v", got[3:])
	}
}

// A preset's models count for a send's check too: a model picked from the gateway's list is not dropped.
