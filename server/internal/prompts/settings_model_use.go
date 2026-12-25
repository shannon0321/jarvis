package prompts

import "strings"

// ModelUseSetting is one models.<purpose> key of persona_settings: a built-in use of Settings › Model configuration.
type ModelUseSetting struct {
	Name   string // the use's name
	Parent string // the key the use follows (models.<parent>); empty for a category
	// ReadOnly: the use has no binding of its own. Launcher: it runs a launcher, so it takes a permission mode.
	// ConfigDir: it chooses the profile its new conversations start in.
	ReadOnly, Launcher, ConfigDir bool
}

// RenderModelUseSetting is what persona_settings says a models.<purpose> key is.
func RenderModelUseSetting(in ModelUseSetting) string {
	return strings.TrimSpace(render("assistant/settings_model_use", in))
}
