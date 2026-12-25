package proto

import "strings"

// Commands waiting for input (#14527, AGENTS/protocol/protocol.md "Commands waiting for input"): a command an Agent runs
// that stops at a prompt (a password, a pasted token, a sign-in code) is a permission card the owner answers with the
// line to type, delivered straight into the command through its engine's own input, never through the model.

// CommandInputTool is the card's tool name. Only a node makes such a card, in the list of cards it reads off its
// Agents (codex.interactions); the manager refuses it from every other path.
const CommandInputTool = "command_input"

// CommandInputPrefix starts every command-input card's id.
const CommandInputPrefix = "ci_"

// CommandInputField is the key of the card's one field: the line to type. The field is secret whatever the prompt
// says, so what is typed is never stored (Interaction.Fields); CommandInput.Masked only says how the apps show it. It is
// required: an Allow without a line (an app that draws the card as a plain permission) types nothing.
const CommandInputField = "input"

// CommandInputMaxOutput bounds the output's last lines on a card, in bytes.
const CommandInputMaxOutput = 2048

// CommandInput is a command-input card's tool_input.
type CommandInput struct {
	// Command is what runs, in the words the Agent gave it ("" when unknown).
	Command string `json:"command,omitempty"`
	// Task is the engine's own name for it (an Antigravity background task's "task-12").
	Task string `json:"task,omitempty"`
	// Prompt is the line the command waits on, escapes removed.
	Prompt string `json:"prompt"`
	// Output is the output's last lines before the prompt, escapes and blank lines removed, at most CommandInputMaxOutput
	// bytes.
	Output string `json:"output,omitempty"`
	// Masked: the prompt reads as secret (a password, a token, a code), so the apps hide what is typed until Show.
	Masked bool `json:"masked,omitempty"`
}

// IsCommandInputCard says ix has the shape of a command-input card: the reserved tool name on a permission card whose
// id has the prefix, with exactly the one secret, required field. Any other card naming the tool is refused.
func IsCommandInputCard(ix Interaction) bool {
	return ix.Kind == IxPermission && ix.ToolName == CommandInputTool && strings.HasPrefix(ix.ID, CommandInputPrefix) &&
		len(ix.Fields) == 1 && ix.Fields[0].Key == CommandInputField && ix.Fields[0].Secret && !ix.Fields[0].Optional &&
		len(ix.AlwaysKeys) == 0
}
