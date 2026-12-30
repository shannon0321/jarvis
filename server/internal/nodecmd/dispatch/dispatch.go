// Package dispatch routes compatibility commands without linking the node runtime.
package dispatch

import (
	"context"
	"fmt"
	"os"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// NodeCommand identifies the device commands accepted by both compatibility entries.
func NodeCommand(command string) bool {
	switch command {
	case "node", "hook", "mcp", "launch", "model-source", "codex-start", "tab-start",
		"node-launch-env", "node-agy-host", "node-agy-mcp", "tool", "tty-exec", "tty-runner",
		"ask", "notify", "decision", "office", "ops", "claude-plugin", "sysmon",
		"node-update-check", "node-update-watch", mcpscript.Command, sandbox.RunCommand, sandbox.AgentExecCommand:
		return true
	}
	return false
}

// Node replaces a standalone manager before it installs signal handlers. The node
// owns elevation, hooks, inherited descriptors and the command's exit status.
func Node(args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	path, note := update.NodeBeside(context.Background(), self, nil)
	if path == "" {
		return fmt.Errorf("no verified node beside %s: %s", self, note)
	}
	return osproc.Exec(path, append([]string{path}, args...), os.Environ())
}
