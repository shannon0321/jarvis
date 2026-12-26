package prompts

import (
	"strings"
	"testing"
)

// The MCP tools' descriptions are the same for every hub, read as they are (not templates): none may name a folder
// of the default layout, which is somewhere else once PERSONA_HOME moves it.
func TestMCPToolsDoNotNameTheDefaultFolders(t *testing.T) {
	for _, n := range ToolNames() {
		if d := Tool(n).Description; strings.Contains(d, "~/.persona") {
			t.Errorf("%s: the description names a default folder: %q", n, d)
		}
	}
}

// A tool's description and schema are all a model reads before it calls it: one in another CLI, or in a directory
// without persona-work, sees no skill. None sends it to a skill's file for how to call it.
func TestMCPToolsStandAlone(t *testing.T) {
	for _, n := range ToolNames() {
		tool := Tool(n)
		if text := tool.Description + string(tool.InputSchema); strings.Contains(text, ".claude/") || strings.Contains(text, "persona-work") {
			t.Errorf("%s sends the model to a skill file", n)
		}
	}
}
