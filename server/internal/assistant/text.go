package assistant

import "github.com/shannon0321/jarvis/server/internal/textfmt"

// Formatting for tool results and the hub's logs, the same the hub writes with (one copy, internal/textfmt).
var (
	clip          = textfmt.Clip
	oneLine       = textfmt.OneLine
	firstLine     = textfmt.FirstLine
	firstNonEmpty = textfmt.FirstNonEmpty
	planTitle     = textfmt.PlanTitle
	ago           = textfmt.Ago
	short         = textfmt.Short
	agentLabel    = textfmt.AgentLabel
	stateNames    = textfmt.StateNames
	toolSummary   = textfmt.ToolSummary
)
