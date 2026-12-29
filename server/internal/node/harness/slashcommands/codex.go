package slashcommands

import (
	"context"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func Codex() Adapter {
	return Adapter{Builtins: codexBuiltins, Terminal: CodexTerminalCommand,
		Local: func(src Sources, target Target, out *assistantskills.Catalog) error {
			if !target.Assistant {
				return nil
			}
			var err error
			out.Skills, out.Complete, err = src.AppServer()
			return err
		}}
}

func codexBuiltins(ctx context.Context, headless bool, run Command) ([]proto.SlashCommand, error) {
	if headless {
		return builtins(codexBuiltinLines), nil
	}
	cmd, err := run(ctx, "features", "list")
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	rows := codexCommands(string(out))
	if rows == nil {
		return nil, errors.New("invalid command feature list")
	}
	return rows, nil
}

// Codex exposes effective feature values through its own config-aware CLI.
func codexCommands(features string) []proto.SlashCommand {
	enabled := map[string]bool{}
	for line := range strings.SplitSeq(features, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			enabled[fields[0]] = fields[len(fields)-1] == "true"
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	gates := map[string]string{"plan": "collaboration_modes", "apps": "apps", "plugins": "plugins",
		"goal": "goals", "worktree": "tui_workspace"}
	var rows []proto.SlashCommand
	for _, row := range builtins(codexBuiltinLines) {
		if feature := gates[row.Name]; feature == "" || enabled[feature] {
			rows = append(rows, row)
		}
	}
	return rows
}

const codexBuiltinLines = `model Choose a model and reasoning effort
permissions Choose tool and filesystem permissions
review Review changes
compact Summarize the conversation to free context
status Inspect the current session
diff Inspect working tree changes
skills List available skills
mcp Inspect MCP tools and connections
resume Reopen a conversation
statusline Configure the terminal status line
rename Rename the current thread
new Start a new conversation
clear Clear the terminal and start a new conversation
fork Copy the current conversation into a new thread
init Create an AGENTS.md file
plan Enter plan mode
mention Add a file reference
copy Copy the latest assistant response
feedback Share diagnostic feedback
config Configure Codex
hooks Inspect lifecycle hooks
plugins Browse plugins
apps Manage connected apps
goal Set or inspect the current goal
worktree Create or switch a worktree
presets Open saved Codex presets
subagents Switch between subagents
keymap Configure terminal shortcuts
vim Toggle Vim-style editing
ide Include the current IDE context
archive Archive the current thread
export Export the conversation
theme Choose a terminal theme
ps Inspect background terminals
stop Stop background terminals
exit Exit Codex
quit Exit Codex
experimental Configure experimental features`

// CodexTerminalCommand recognizes the built-ins handled in a terminal even when its thread also has an app-server.
func CodexTerminalCommand(word string) bool {
	name, ok := strings.CutPrefix(word, "/")
	if !ok || name == "compact" {
		return false
	}
	for line := range strings.SplitSeq(codexBuiltinLines, "\n") {
		command, _, _ := strings.Cut(line, " ")
		if name == command {
			return true
		}
	}
	return false
}
