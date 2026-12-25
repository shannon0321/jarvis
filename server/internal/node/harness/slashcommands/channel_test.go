package slashcommands

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAdapterCatalogDeclaresExecutionForEachSurface(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		agent, name, execution string
		headless               bool
	}{
		{"claude", "/context", proto.SlashExecutionTerminal, false},
		{"codex", "/review", proto.SlashExecutionTerminal, false},
		{"codex", "/review", "", true},
		{"codex", "/compact", proto.SlashExecutionPrompt, true},
		{"agy", "/teamwork", proto.SlashExecutionPrompt, true},
	} {
		rows := Project(normalize(builtins(scenario.agent)), scenario.headless, TerminalClassifier(scenario.agent))
		index := slices.IndexFunc(rows, func(row proto.SlashCommand) bool { return row.Name == scenario.name })
		if (index < 0) != (scenario.execution == "") || index >= 0 && rows[index].Execution != scenario.execution {
			t.Errorf("%+v gives command index %d and catalog %+v", scenario, index, rows)
		}
	}
}
