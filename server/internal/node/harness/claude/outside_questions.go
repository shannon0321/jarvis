package claude

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PendingQuestion is the transcript's latest tool call when it is an AskUserQuestion with no result yet, else nil.
func PendingQuestion(items []proto.Item) *proto.Item {
	answered := map[string]bool{}
	var last *proto.Item
	for i := range items {
		it := &items[i]
		switch {
		case it.Kind == proto.KindToolResult && it.ToolUseID != "":
			answered[it.ToolUseID] = true
		case it.Role == "assistant" && it.Kind == proto.KindToolUse:
			last = it
		}
	}
	if last == nil || last.ToolName != "AskUserQuestion" || last.ToolUseID == "" || answered[last.ToolUseID] {
		return nil
	}
	return last
}

// FormatOutsideAnswer renders the answer sent through an outside Claude session's inbox.
func FormatOutsideAnswer(ix proto.Interaction, r proto.Resolution, language string) string {
	a := prompts.AgentAnswer{Language: language, ByAssistant: r.AnsweredBy == proto.AnsweredByAssistant}
	if a.ByAssistant {
		a.Reason = oneLineText(r.Reason)
	}
	for _, qa := range proto.QuestionAnswers(ix, r) {
		if answer := strings.TrimSpace(qa.Answer); answer != "" {
			a.Items = append(a.Items, prompts.AgentAnswerItem{Question: oneLineText(qa.Question), Answer: answer})
		}
	}
	if len(a.Items) == 0 {
		return ""
	}
	return prompts.RenderAgentAnswer(a)
}

// oneLineText folds a question's line breaks: each answer is one line of the list the session reads.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }
