package slashcommands

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func Agy() Adapter {
	return Adapter{
		Builtins: func(_ context.Context, _ bool, _ Command) ([]proto.SlashCommand, error) {
			return builtins(agyBuiltinLines), nil
		},
		Terminal: AgyTerminalCommand,
		Local: func(src Sources, target Target, out *assistantskills.Catalog) error {
			skills, err := src.Workspace(target.Cwd)
			out.Skills = skills
			return err
		},
	}
}

const agyBuiltinLines = `help Show commands and keyboard shortcuts
context Inspect current context usage
config Open Antigravity settings
model Choose the active model
mcp Manage MCP servers
agents Inspect and switch agents
artifact Open the artifact review panel
btw Ask a side question
clear Reset the conversation
diff Inspect workspace changes
tasks Inspect background tasks
usage Inspect usage
effort Choose reasoning effort
resume Reopen a conversation
permissions Manage tool permissions
goal Set a goal
compact Summarize the conversation to free context
schedule Schedule an instruction
browser Delegate a task to the browser agent
plan Plan before implementing
grill-me Explore a plan through an interview
teamwork Run a team of agents
swarm Coordinate a group of agents
learn Turn a correction into reusable guidance
boost Apply deeper multi-agent reasoning`

// AgyPromptCommand identifies workflows that carry a prompt rather than open a terminal screen.
func AgyPromptCommand(word string) bool {
	switch word {
	case "/btw", "/goal", "/schedule", "/browser", "/plan", "/grill-me", "/teamwork", "/swarm", "/learn", "/boost":
		return true
	}
	return false
}

func AgyTerminalCommand(word string) bool {
	for _, row := range builtins(agyBuiltinLines) {
		if "/"+row.Name == word {
			return !AgyPromptCommand(word)
		}
	}
	return false
}
