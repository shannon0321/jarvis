package prompts

import "strings"

// UIPrefsKey is one leaf of the owner's browser preferences as persona_settings offers it (ui.<Path>).
type UIPrefsKey struct {
	Path      string
	Enum      []string
	Int, Bool bool
	Min, Max  int
}

// UIPrefsAbout says what the ui.<Path> setting is.
func UIPrefsAbout(k UIPrefsKey) string {
	return strings.TrimSpace(render("assistant/settings_ui_prefs", struct {
		UIPrefsKey
		Part string
	}{k, "about"}))
}

// UIPrefsValue is the shape of the ui.<Path> setting's value.
func UIPrefsValue(k UIPrefsKey) string {
	return strings.TrimSpace(render("assistant/settings_ui_prefs", struct {
		UIPrefsKey
		Part string
	}{k, "value"}))
}

// UIPrefsApplies is when a change of a ui.* setting takes effect.
func UIPrefsApplies() string {
	return strings.TrimSpace(render("assistant/settings_ui_prefs", struct {
		UIPrefsKey
		Part string
	}{UIPrefsKey{}, "applies"}))
}

// UILanguageSetting is the hub's ui.language setting: what it is, with the languages it takes.
func UILanguageSetting(langs []string) string {
	return strings.TrimSpace(render("assistant/settings_ui_language", struct{ Langs []string }{langs}))
}
