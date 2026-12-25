package transcript

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// HasUserVisibleAction reports a successful Persona tool action that already answered
// or reached the owner directly, as it would be recognized in a folded work row.
func HasUserVisibleAction(items []proto.Item) bool {
	// The stamp of the latest supervision turn says it first; only without one are the tool
	// calls parsed (turns from before the TurnLedger).
	for i := len(items) - 1; i >= 0; i-- {
		if it := items[i]; it.Role == "user" && it.Kind == proto.KindText && it.ToolUseID == "" {
			if visible, ok := stampedVisible(it); ok {
				return visible
			}
			break // the latest input is not a stamped supervision turn's
		}
	}
	uses := make(map[string]proto.Item)
	for _, it := range items {
		if it.Kind == proto.KindToolUse {
			uses[it.ToolUseID] = it
		}
	}
	return supervisionUserAction(items, uses)
}

var supervisionMCPTools = compat.MCPToolNames([]string{"notify_user", "ask_user", "task_review"})

func supervisionToolName(name string) string {
	name = compat.CanonicalMCPToolName(name)
	if !strings.HasPrefix(name, "mcp__") {
		return name
	}
	if !slices.Contains(supervisionMCPTools, name) {
		return "" // A similarly named tool on another MCP server is not Persona's user action.
	}
	return name[strings.LastIndex(name, "__")+2:]
}

// supervisionUserAction keeps successful explicit user actions visible even when
// their tool calls and results are replaced by a server-side work fold.
func supervisionUserAction(run []proto.Item, uses map[string]proto.Item) bool {
	for _, result := range run {
		if result.Kind != proto.KindToolResult {
			continue
		}
		use, ok := uses[result.ToolUseID]
		if !ok {
			continue
		}
		name := supervisionToolName(use.ToolName)
		if result.IsError {
			// A native caller can receive a denial even though Persona posted its card.
			if proto.IsQuestionTool(name) && (strings.Contains(result.Text, "The question is on the user's phone as a card (interaction ") ||
				strings.Contains(result.Text, "The card stays up for the user in Persona as it was (interaction ")) {
				return true
			}
			continue
		}
		if proto.IsQuestionTool(name) || name == "notify_user" {
			return true
		}
		if name == "task_review" { // an acceptance (also of what cannot be done) or a decision sends the owner a card, a plan's close none
			var input struct {
				TodoID           string `json:"todo_id"`
				Accept, Escalate json.RawMessage
				Close            *struct{ Outcome string }
				Verdict          string // an older transcript's
			}
			if json.Unmarshal(use.ToolInput, &input) == nil && !strings.HasPrefix(input.TodoID, "plan_") && (input.Accept != nil ||
				input.Escalate != nil || input.Close != nil && input.Close.Outcome == "cannot" || input.Verdict == "accepted" || input.Verdict == "needs_user") {
				return true
			}
		}
	}
	return false
}
