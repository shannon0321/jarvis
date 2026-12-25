package prompts

import (
	"strings"
	"testing"
)

func TestTerminalEntryTextOnlyForTheTerminal(t *testing.T) {
	for _, h := range []TaskHandoff{{MCP: true}, {MCP: true, Executable: `"/opt/tools/persona-node"`}, {}} {
		if got := RenderTaskHandoff(h); got != "" || h.Terminal() {
			t.Errorf("%+v got the terminal entry: %q", h, got)
		}
	}
	const executable = `"/opt/task tools/persona-node"`
	h := TaskHandoff{Executable: executable}
	lines := strings.Split(RenderTaskHandoff(h), "\n")
	if !h.Terminal() || len(lines) != 2 || !strings.HasSuffix(lines[0], executable) || !strings.Contains(lines[1], "`tool <name>`") {
		t.Errorf("terminal instructions: %q", lines)
	}
}
