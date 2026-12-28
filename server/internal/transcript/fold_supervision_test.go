package transcript

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSideConversationMarkerSurvivesTranscriptParsing(t *testing.T) {
	text := prompts.RenderSideConversation("Can you explain the unrelated change?")
	for _, peer := range []bool{false, true} {
		line := map[string]any{"type": "user", "uuid": "synthetic-user", "timestamp": "2026-11-01T12:00:00Z", "message": map[string]any{"role": "user", "content": text}}
		if peer {
			line["origin"] = map[string]any{"kind": "peer", "name": "Persona", "body": text}
		}
		raw, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		items := ParseLine(1, raw, &Meta{})
		found := false
		for _, item := range items {
			found = found || strings.Contains(item.Text, "<persona-side-conversation />")
		}
		if !found {
			t.Fatalf("side provenance stripped (peer=%v): %+v", peer, items)
		}
	}
}

func TestFoldPreservesSupervisionVisibility(t *testing.T) {
	cases := []struct {
		name, tool, input, result string
		failed, visible           bool
	}{
		{"notification", "mcp__persona__notify_user", `{}`, "Notification sent.", false, true},
		{"question", "mcp__persona__ask_user", `{}`, "The user answered.", false, true},
		{"claude-question", "AskUserQuestion", `{}`, "The user answered.", false, true},
		{"antigravity-question", "ask_question", `{}`, "The user answered.", false, true},
		{"codex-question", "request_user_input", `{}`, "The user answered.", false, true},
		{"codex-async-question", "request_user_input_async", `{}`, `{"accepted":true}`, false, true},
		{"dsh-question", "ask_user_question", `{}`, "The user answered.", false, true},
		{"released-native-question", "AskUserQuestion", `{}`, prompts.RenderQuestionReleased(prompts.QuestionAskedLater{ID: "ix_test"}), true, true},
		{"posted-native-question", "ask_user_question", `{}`, prompts.RenderQuestionAskedLater(prompts.QuestionAskedLater{ID: "ix_test"}), true, true},
		{"failed-native-question", "AskUserQuestion", `{}`, "Unable to open the question card.", true, false},
		{"other-server-question", "mcp__example__ask_question", `{}`, "The user answered.", false, false},
		{"failed", "mcp__persona__notify_user", `{}`, "Not sent.", true, false},
		{"accepted-review", "mcp__persona__task_review", `{"verdict":"accepted"}`, "Accepted.", false, true},
		{"legacy-notification", "mcp__" + compat.MCPServer + "__notify_user", `{}`, "Notification sent.", false, true},
		{"legacy-question", "mcp__" + compat.MCPServer + "__ask_user", `{}`, "The user answered.", false, true},
		{"legacy-accepted-review", "mcp__" + compat.MCPServer + "__task_review", `{"verdict":"accepted"}`, "Accepted.", false, true},
		{"legacy-failed", "mcp__" + compat.MCPServer + "__notify_user", `{}`, "Not sent.", true, false},
		{"agy-notification", "mcp_persona_notify_user", `{}`, "Notification sent.", false, true},
		{"agy-scoped-notification", "mcp_persona_0c671287_notify_user", `{}`, "Notification sent.", false, true},
		{"agy-legacy-scoped-review", "mcp_" + compat.MCPServer + "_0c671287_task_review", `{"verdict":"accepted"}`, "Accepted.", false, true},
		{"agy-other-server", "mcp_persona_other_notify_user", `{}`, "Not a Persona notification.", false, false},
		{"decision-review", "task_review", `{"verdict":"needs_user"}`, "Decision card sent.", false, true},
		{"rework", "task_review", `{"verdict":"rework"}`, "Sent back.", false, false},
		{"accept", "mcp__persona__task_review", `{"todo_id":"todo_x","accept":{"evidence":[{"criterion":1,"proof":"ok"}]}}`, "Accepted.", false, true},
		{"escalate", "task_review", `{"todo_id":"todo_x","escalate":{"question":"Which?","options":[],"recommend":"A"}}`, "Decision card sent.", false, true},
		{"close-cannot", "task_review", `{"todo_id":"todo_x","close":{"outcome":"cannot","why":"no"}}`, "Closed.", false, true},
		{"close-unwanted", "task_review", `{"todo_id":"todo_x","close":{"outcome":"unwanted","why":"no"}}`, "Closed.", false, false},
		{"plan-close", "task_review", `{"todo_id":"plan_x","close":{"outcome":"cannot","why":"no"}}`, "Withdrew.", false, false},
		{"verb-rework", "task_review", `{"todo_id":"todo_x","rework":{"gaps":["more"]}}`, "Sent back.", false, false},
		{"other-server-notification", "mcp__example__notify_user", `{}`, "Not a Persona notification.", false, false},
		{"other-tool", "Read", `{}`, "Synthetic file.", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items := []proto.Item{
				{ID: "thought", Seq: 1, Kind: proto.KindThinking, Text: "Checking this supervision signal."},
				{ID: "call", Seq: 2, Kind: proto.KindToolUse, ToolUseID: "call-example", ToolName: tc.tool, ToolInput: json.RawMessage(tc.input)},
				{ID: "result", Seq: 3, Kind: proto.KindToolResult, ToolUseID: "call-example", Text: tc.result, IsError: tc.failed},
			}
			folded := FoldWork(items)
			visible := HasUserVisibleAction(folded) // a review stays on the page and is read there
			if len(folded) == 1 && folded[0].Fold != nil {
				visible = folded[0].Fold.SupervisionUser // of a folded call the fold says it
			}
			if visible != tc.visible {
				t.Fatalf("folded visibility: %+v, want %v", folded, tc.visible)
			}
			if len(items) != 3 || items[2].Text != tc.result {
				t.Fatal("folding discarded the audit transcript")
			}
		})
	}
}

// The mark of a supervision turn's line is what the turn decided: a review, or a question it passed on. Those calls stay on
// the page beside the fold, by whichever name a runtime calls them.
func TestAReviewAndAQuestionPassedOnStayBesideTheFold(t *testing.T) {
	for _, tool := range []string{"task_review", "decision_request", "ask_escalate", "report_to_supervisor"} {
		for _, call := range []struct{ name, input string }{
			{"mcp__persona__" + tool, `{"todo_id":"todo_x"}`},
			{"mcp__persona__persona_call", `{"name":"` + tool + `","arguments":{"todo_id":"todo_x"}}`},
			{"Bash", `{"command":"personad tool ` + tool + ` '{\"todo_id\":\"todo_x\"}'"}`},
		} {
			items := make([]proto.Item, 0, 8)
			for i, c := range []struct{ name, input string }{{"Read", `{}`}, {"Read", `{}`}, call} {
				id := string(rune('a' + i))
				items = append(items, proto.Item{ID: id, Seq: 2*i + 1, Kind: proto.KindToolUse, ToolUseID: id, ToolName: c.name, ToolInput: json.RawMessage(c.input)},
					proto.Item{ID: id + "-r", Seq: 2*i + 2, Kind: proto.KindToolResult, ToolUseID: id, Text: "ok"})
			}
			if folded := FoldWork(items); len(folded) != 3 || folded[0].Fold == nil || folded[1].ToolName != call.name || folded[2].Kind != proto.KindToolResult {
				t.Errorf("%s %s: %+v", call.name, call.input, folded)
			}
		}
	}
}
