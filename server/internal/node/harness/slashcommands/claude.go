package slashcommands

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func Claude() Adapter {
	return Adapter{
		Builtins: func(_ context.Context, _ bool, _ Command) ([]proto.SlashCommand, error) {
			return builtins(claudeBuiltinLines), nil
		},
		Terminal: func(name string) bool { return slices.Contains(claudeTerminal, name) },
		Local: func(src Sources, target Target, out *assistantskills.Catalog) error {
			var err error
			out.Skills, out.Commands, err = src.Profile(target)
			return err
		},
	}
}

const claudeBuiltinLines = `help Show commands and keyboard shortcuts
compact Summarize the conversation to free context
clear Start a fresh conversation
context Inspect current context usage
review Review changes
init Create project instructions
cost Show token usage and API cost
doctor Check the Claude Code installation
memory Manage project memory
model Choose the active model
status Inspect the session and configuration
usage Inspect account limits
diff Inspect changed files
tasks Inspect background tasks
mcp Manage MCP servers
config Open settings
effort Choose reasoning effort
resume Reopen a conversation
permissions Manage tool permissions
rename Rename the conversation
rewind Revisit an earlier point in the conversation
plan Enter plan mode`

var claudeTerminal = []string{"/help", "/status", "/usage", "/diff", "/tasks", "/mcp", "/config", "/effort", "/resume", "/context", "/clear"}
