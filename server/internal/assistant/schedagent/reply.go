package schedagent

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ExtractTurnReply finds the assistant text reply for the scheduled prompt identified by clientMsgID or runID.
// When neither matches an item (for instance an older runtime that strips client_msg_id), it falls back to the
// last unqueued user text item in items.
func ExtractTurnReply(items []proto.Item, clientMsgID, runID string) (reply string, foundPrompt bool, toolOnly bool) {
	start := -1
	if clientMsgID != "" || runID != "" {
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if it.Role != "user" || it.Kind != proto.KindText {
				continue
			}
			if clientMsgID != "" && it.ClientMsgID == clientMsgID {
				start = i
				foundPrompt = true
				break
			}
			if runID != "" {
				if src := prompts.ItemSource(it); src != nil && src.ScheduleRunID == runID {
					start = i
					foundPrompt = true
					break
				}
			}
		}
	}
	if start < 0 {
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if it.Role == "user" && it.Kind == proto.KindText && !it.Queued && !it.Wake && strings.TrimSpace(it.Text) != "" {
				start = i
				break
			}
		}
	}
	if start < 0 {
		return "", false, false
	}
	var parts []string
	worked := false
	for i := start + 1; i < len(items); i++ {
		it := items[i]
		if it.Role == "user" && it.Kind == proto.KindText && !it.Queued && !it.Wake && strings.TrimSpace(it.Text) != "" {
			break // next user turn
		}
		switch {
		case it.Role == "assistant" && (it.Kind == proto.KindText || it.Kind == ""):
			if t := strings.TrimSpace(it.Text); t != "" {
				parts = append(parts, t)
			}
		case it.Role == "assistant" && it.Kind == proto.KindToolUse:
			worked = true
			// Any text emitted before a tool call is intermediate progress chatter (e.g.
			// "Running a status check."), not the turn's final answer.
			parts = nil
		}
	}
	reply = strings.TrimSpace(strings.Join(parts, "\n\n"))
	return reply, foundPrompt, worked && reply == ""
}

func buildReportSummary(text string, evidence []string) string {
	summary := strings.TrimSpace(text)
	if len(evidence) > 0 {
		first := strings.TrimSpace(evidence[0])
		if first != "" && !strings.Contains(summary, first) {
			summary += "\n" + first
		}
	}
	return summary
}
