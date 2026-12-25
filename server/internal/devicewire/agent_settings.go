package devicewire

// The methods in which a node lists and changes the settings of a CLI's own file that it lets the hub touch.
const (
	MethodAgySettings       = "agy.settings"
	MethodAgySettingsSet    = "agy.settings.set"
	MethodClaudeSettings    = "claude.settings"
	MethodClaudeSettingsSet = "claude.settings.set"
	MethodCodexSettings     = "codex.settings"
	MethodCodexSettingsSet  = "codex.settings.set"
)

// AgentSettings are the CLIs that have them, with their two methods: persona_settings agent_settings.<CLI>. The hub asks
// and the node answers by this list. The names are written out, so that a search for one finds who calls it.
var AgentSettings = []struct{ CLI, List, Set string }{
	{"claude", MethodClaudeSettings, MethodClaudeSettingsSet},
	{"codex", MethodCodexSettings, MethodCodexSettingsSet},
	{"agy", MethodAgySettings, MethodAgySettingsSet},
}
