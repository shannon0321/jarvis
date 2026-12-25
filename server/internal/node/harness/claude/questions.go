package claude

import (
	"cmp"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PopulateQuestion reads the native AskUserQuestion input shared by both Claude hooks.
func PopulateQuestion(raw json.RawMessage, ix *proto.Interaction) bool {
	var input struct {
		Questions []struct {
			Question    string                 `json:"question"`
			Header      string                 `json:"header"`
			MultiSelect bool                   `json:"multiSelect"`
			Options     []proto.QuestionOption `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &input) != nil || len(input.Questions) == 0 {
		return false
	}
	ix.Kind, ix.CanCancel = proto.IxQuestion, true
	for _, q := range input.Questions {
		ix.Questions = append(ix.Questions, proto.Question{Question: q.Question, Header: q.Header, MultiSelect: q.MultiSelect, Options: q.Options})
	}
	return true
}

// QuestionWithoutAnswers matches PostToolUse's answered input to PermissionRequest's original input.
func QuestionWithoutAnswers(raw json.RawMessage) json.RawMessage {
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil {
		return raw
	}
	delete(input, "answers")
	normalized, _ := json.Marshal(input)
	return normalized
}

func QuestionHasAnswers(raw json.RawMessage) bool {
	var input struct{ Answers map[string]string }
	return json.Unmarshal(raw, &input) == nil && len(input.Answers) > 0
}

// QuestionWithAnswers preserves the remaining tool input when Claude applies updatedInput.
func QuestionWithAnswers(raw json.RawMessage, answers map[string]string) map[string]any {
	var input map[string]any
	_ = json.Unmarshal(raw, &input)
	input["answers"] = answers
	return input
}

// PreQuestionAnswer ends a headless question with an answer or a model-readable refusal.
func PreQuestionAnswer(raw json.RawMessage, answer proto.Resolution) any {
	output := map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny"}
	if answer.Dismiss || answer.Cancel || len(answer.Answers) == 0 {
		reason := answer.Message
		if answer.Reason == proto.DismissedInChat {
			reason = prompts.RenderQuestionUserSpoke()
		}
		output["permissionDecisionReason"] = cmp.Or(reason, prompts.RenderQuestionCancelled())
	} else {
		output["permissionDecision"] = "allow"
		output["updatedInput"] = QuestionWithAnswers(raw, answer.Answers)
	}
	return map[string]any{"hookSpecificOutput": output}
}
