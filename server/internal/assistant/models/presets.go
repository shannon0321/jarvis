package models

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type PresetProvider struct {
	Name        string
	DisplayName string
	Kind        string
	Preset      string
	BaseURL     string
	Models      []proto.ProviderModel
}

type PresetSource interface {
	PluginPresets(context.Context) ([]assistantwire.LauncherPreset, error)
	ManagedPresetProviders(context.Context) []PresetProvider
	KnownLauncher(ctx context.Context, machine, name string) (proto.Launcher, bool)
}

// The model providers Settings › Model providers adds a provider from (the user fills in only the key): the built-in ones
// (presets_builtin.json) and the plugins' (as the hub has them:
// plugins.presets). A launcher on a preset's gateway offers the gateway's models in "New Agent".

// builtinPlugin is the plugin field of the built-in presets; their ids are builtin/<vendor>.
const builtinPlugin = "builtin"

// builtinPreset is one entry of presets_builtin.json: a preset and where it can be opened without a VPN or a foreign
// card (cn, global or both), which orders the list for the request's language.
type builtinPreset struct {
	assistantwire.LauncherPreset
	Region string `json:"region"`
}

// builtinPresets are read on first use, not whenever personad starts (a hook too, #1308).
func readPresets(raw string) []builtinPreset {
	var list []builtinPreset
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		panic("presets_builtin.json: " + err.Error())
	}
	return list
}

// PresetSlug is the vendor part of a preset id (builtin/deepseek → deepseek, <plugin>/<provider> → <provider>).
func PresetSlug(id string) string {
	if _, after, ok := strings.Cut(id, "/"); ok {
		return after
	}
	return id
}

// builtinLauncherPresets are the built-in presets for l: names and descriptions in l, the ones that can be opened from
// where l is spoken first (Chinese: the vendors in China, else Anthropic and the international endpoints), each group
// in the file's order.
func (d *Domain) builtinLauncherPresets(l i18n.Lang, includeGlobal bool) []assistantwire.LauncherPreset {
	first := func(region string) bool {
		if l == i18n.ZhHans {
			return region != "global"
		}
		return region != "cn"
	}
	var head, tail []assistantwire.LauncherPreset
	for _, b := range d.builtinPresets() {
		if !includeGlobal && b.Region == "global" {
			continue
		}
		pr := b.LauncherPreset
		pr.Extension = builtinPlugin
		pr.Models = slices.Clone(pr.Models)
		key := strings.ReplaceAll(PresetSlug(pr.ID), "-", "_")
		pr.DisplayName = i18n.T(l, "assistant-models_presets.name_"+key)
		pr.Description = i18n.T(l, "assistant-models_presets.desc_"+key)
		if first(b.Region) {
			head = append(head, pr)
		} else {
			tail = append(tail, pr)
		}
	}
	return append(head, tail...)
}

// mergePresets is the built-in presets with the plugins' after them; a plugin's with a built-in one's id takes its
// place.
func mergePresets(builtin, plugins []assistantwire.LauncherPreset) []assistantwire.LauncherPreset {
	out := slices.Clone(builtin)
	for _, pr := range plugins {
		if i := slices.IndexFunc(out, func(b assistantwire.LauncherPreset) bool { return b.ID == pr.ID }); i >= 0 {
			out[i] = pr
			continue
		}
		out = append(out, pr)
	}
	return out
}

// Presets returns built-in and extension presets in the request language.
func (d *Domain) Presets(ctx context.Context, lang i18n.Lang) []assistantwire.LauncherPreset {
	plugins, err := d.presets.PluginPresets(ctx)
	if err != nil {
		d.logf("launchers: the plugins' providers: %v", err)
	}
	return mergePresets(d.builtinLauncherPresets(lang, true), plugins)
}

// RegionalVendors lists the presets reachable in regions that the default provider declines.
func (d *Domain) RegionalVendors(lang i18n.Lang) []string {
	var names []string
	for _, row := range d.builtinLauncherPresets(lang, false) {
		names = append(names, row.DisplayName)
	}
	return names
}

// presetByID is the preset id names, if there is one.
func (d *Domain) Preset(ctx context.Context, lang i18n.Lang, id string) (assistantwire.LauncherPreset, bool) {
	for _, pr := range d.Presets(ctx, lang) {
		if pr.ID == id {
			return pr, true
		}
	}
	return assistantwire.LauncherPreset{}, false
}

// PresetModel is a preset's default model: its own, else the first it lists.
func PresetModel(pr assistantwire.LauncherPreset) string {
	if pr.Model == "" && len(pr.Models) > 0 {
		return pr.Models[0].ID
	}
	return pr.Model
}

// presetFor is the launcher-kind preset a launcher reaches its gateway through: the one it was added from, else the one
// whose address is the launcher's gateway (a provider added by hand, or a ~/.zshrc launcher, on a plugin's gateway;
// built-in presets match only by id).
func presetFor(presets []assistantwire.LauncherPreset, preset, baseURL string) (assistantwire.LauncherPreset, bool) {
	return gatewayPreset(presets, "launcher", preset, baseURL)
}

func gatewayPreset(presets []assistantwire.LauncherPreset, kind, preset, baseURL string) (assistantwire.LauncherPreset, bool) {
	var byURL *assistantwire.LauncherPreset
	want := normalGateway(baseURL)
	for i, pr := range presets {
		if pr.Kind != kind || kind == "api" && !(pr.API == "" || pr.API == "messages") {
			continue
		}
		if preset != "" && pr.ID == preset {
			return pr, true
		}
		// Built-in presets are vendors' public endpoints: a launcher only gets their models when it was added from one,
		// not because it happens to point at api.anthropic.com.
		if byURL == nil && want != "" && pr.Extension != builtinPlugin && normalGateway(pr.BaseURL) == want {
			byURL = &presets[i]
		}
	}
	if byURL != nil {
		return *byURL, true
	}
	return assistantwire.LauncherPreset{}, false
}

// normalGateway compares launcher gateway addresses: no scheme case, host case, trailing slash or trailing /v1
// differences (a launcher saved from ".../v1" is stored without it, proto.MessagesBaseURL).
func normalGateway(u string) string {
	return strings.ToLower(proto.MessagesBaseURL(u))
}

// withPresetModels adds a preset's models to a launcher's /model list (its own entries first, then the gateway's that
// are not among them): a gateway with a hundred models otherwise shows only the launcher's one in "New Agent".
func withPresetModels(res proto.LauncherModels, pr assistantwire.LauncherPreset) proto.LauncherModels {
	seen, policy := map[string]bool{}, modelcatalog.Builtin(res.Agent).Catalog
	for _, m := range res.Models {
		seen[m.ID] = true
		if m.Resolved != "" {
			seen[m.Resolved] = true
		}
	}
	for _, m := range pr.Models {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		res.Models = append(res.Models, policy.GatewayEfforts(proto.AgentModel{ID: m.ID, Name: cmp.Or(m.Name, m.ID), Description: cmp.Or(pr.DisplayName, pr.Name)}))
	}
	return res
}

// withProviderModels adds a managed provider's own models (its `models`) to a launcher's /model list, after the
// entries already there, including gateway IDs omitted from Claude Code's /model.
func withProviderModels(res proto.LauncherModels, l PresetProvider) proto.LauncherModels {
	seen, policy := map[string]bool{}, modelcatalog.ForLauncher(l.Name, res.Agent).Catalog
	for _, m := range res.Models {
		seen[m.ID] = true
		if m.Resolved != "" {
			seen[m.Resolved] = true
		}
	}
	for _, m := range l.Models {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		row := policy.ProviderModel(m)
		row.Description = cmp.Or(l.DisplayName, l.Name)
		res.Models = append(res.Models, row)
	}
	return res
}

// presetModels adds to a Claude Code /model list the models of the managed provider behind launcher name (its own
// `models`), then those of the plugin preset behind it (managed: its preset or gateway; ~/.zshrc: the gateway the
// node read from it).
func (d *Domain) PresetModels(ctx context.Context, lang i18n.Lang, machine, name string, res proto.LauncherModels) proto.LauncherModels {
	if proto.IsExternalLauncher(name) || !modelcatalog.ForLauncher(name, cmp.Or(res.Agent, "claude")).Catalog.ProviderPresets {
		return res
	}
	presets := d.Presets(ctx, lang)
	for _, l := range d.presets.ManagedPresetProviders(ctx) {
		if l.Name == name {
			if l.Kind == "api" {
				return res
			}
			res = withProviderModels(res, l)
			if pr, ok := presetFor(presets, l.Preset, l.BaseURL); ok {
				return withPresetModels(res, pr)
			}
			return res
		}
	}
	if len(presets) == 0 {
		return res
	}
	if l, ok := d.presets.KnownLauncher(ctx, machine, name); ok && l.Agent == "" {
		if pr, ok := presetFor(presets, "", l.BaseURL); ok {
			return withPresetModels(res, pr)
		}
	}
	return res
}
