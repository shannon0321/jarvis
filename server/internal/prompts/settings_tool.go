package prompts

import "strings"

// RenderMCPSourceSettings describes the settings surface for custom MCP sources.
func RenderMCPSourceSettings() string { return render("assistant/mcp_source_settings", nil) }

// SettingsDescribe is one persona_settings key as describe tells the model about it.
type SettingsDescribe struct {
	Key, Title, About, Actions, Value, Schema string
	// Risk is normal, sensitive, self or secret (settings.Risk*).
	Risk, Applies, Preflight, Current string
	// Revert: each change answers with a revert_token; Relayed: the hub or an extension owns the setting.
	Revert, Relayed bool
	// DryRun is one of assistantwire.DryRun*.
	DryRun string
}

// RenderSettingsDescribe is persona_settings' describe of one key.
func RenderSettingsDescribe(in SettingsDescribe) string {
	return strings.TrimSpace(render("assistant/settings_describe", in))
}

// SettingsDomain is one line of persona_settings' domain index: its keys' first segment, how many and the first few.
type SettingsDomain struct {
	Name  string
	Count int
	Keys  []string
	More  bool
}

// RenderSettingsIndex is persona_settings' list without a prefix: the domains, not every key.
func RenderSettingsIndex(domains []SettingsDomain) string {
	return strings.TrimSpace(render("assistant/settings_index", struct{ Domains []SettingsDomain }{domains}))
}

// ModelTiersValue describes the selectors and fields accepted by model_profiles.tiers.
func ModelTiersValue() string {
	return strings.TrimSpace(render("assistant/settings_model_tiers", nil))
}

// SettingsLaunchersOption describes one typed option in a harness's harness_options map.
type SettingsLaunchersOption struct {
	Key, Type, Enum, Description string
}

// SettingsLaunchersHarness describes one registered CLI harness or direct_api target for describe("launchers").
type SettingsLaunchersHarness struct {
	ID, DisplayName, Kind      string
	Protocols, DefaultProtocol string
	AuthSchemes, Efforts       string
	StartSpeeds                string
	CustomHeaders, CatalogOnly bool
	OwnService                 bool
	Options                    []SettingsLaunchersOption
}

// SettingsLaunchersData supplies live harness and protocol registry metadata to assistant/settings_launchers.md.
type SettingsLaunchersData struct {
	Harnesses []SettingsLaunchersHarness
	Protocols string
}

// SettingsLaunchers renders the live, registry-driven describe of persona_settings' launchers key.
func SettingsLaunchers(data ...SettingsLaunchersData) string {
	var in SettingsLaunchersData
	if len(data) > 0 {
		in = data[0]
	}
	return strings.TrimSpace(render("assistant/settings_launchers", in))
}

// SettingsGatewayQuota describes the launchers bound to gateway quota pools.
func SettingsGatewayQuota() string {
	return strings.TrimSpace(render("assistant/settings_gateway_quota", nil))
}

// SettingsToolPolicy is the describe of persona_settings' tool_policy key.
func SettingsToolPolicy() string {
	return strings.TrimSpace(render("assistant/settings_tool_policy", nil))
}

// SettingsLegoBundle is the describe of persona_settings' lego_bundle key.
func SettingsLegoBundle() string {
	return strings.TrimSpace(render("assistant/settings_lego_bundle", nil))
}

// SettingsHooks is the describe of persona_settings' hooks key.
func SettingsHooks() string {
	return strings.TrimSpace(render("assistant/settings_hooks", nil))
}

// SettingsConnections is the describe of persona_settings' connections.a2a key.
func SettingsConnections() string {
	return strings.TrimSpace(render("assistant/settings_connections", nil))
}
