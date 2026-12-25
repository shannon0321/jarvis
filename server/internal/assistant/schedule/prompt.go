package schedule

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/promptcontent"
)

// Rich editors put their serialized prompt only in structured_prompt. An older manager requires
// prompt, so it rejects this write without changing the task or silently dropping its references.
func readStructuredTaskPrompt(raw map[string]json.RawMessage, in *Task) error {
	content, rich := raw["structured_prompt"]
	if !rich {
		return nil
	}
	for field := range raw {
		if strings.EqualFold(field, "prompt") {
			return errors.New("specify only one task prompt")
		}
	}
	var prompt string
	if err := json.Unmarshal(content, &prompt); err != nil {
		return err
	}
	if prefix, _ := TaskPromptBody(prompt); prefix == "" {
		return i18n.Err("assistant-schedule.input_context_unavailable")
	}
	in.Prompt = prompt
	return nil
}

func (t Task) PromptParts() (prefix, body string) {
	if !t.PromptSelections {
		return "", t.Prompt
	}
	return TaskPromptBody(t.Prompt)
}

// Keep the original envelope before the schedule header, so the shared selection parsers see it.
func TaskPromptBody(prompt string) (string, string) {
	prefix, body := promptcontent.Split(prompt)
	if prefix == "" {
		return "", prompt
	}
	files, fileErr := promptcontent.Files(prefix)
	skills, skillErr := assistantskills.References(prefix)
	if fileErr == nil && skillErr == nil && len(files) == 0 && len(skills) == 0 {
		return "", prompt
	}
	return strings.TrimSpace(prefix), strings.TrimLeft(body, "\r\n")
}

var ErrTaskSelectionsOwner = errors.New("change the run settings of a task with selected content in the Persona app")

// A tool-authored prompt is literal even when it matches the task's previous text.
func (t *Task) setLiteralPrompt(prompt string) {
	t.Prompt, t.PromptSelections = prompt, false
}
