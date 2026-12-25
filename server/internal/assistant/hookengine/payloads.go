package hookengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Signal struct {
	Kind     string   `json:"signal_kind"`
	Text     string   `json:"text"`
	Evidence []string `json:"evidence,omitempty"`
}

type TaskText struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
}

// Plan changes the text of the planned work while preserving the validated routing and start fields.
func (e *Engine) Plan(ctx context.Context, session hookwire.SessionContext, plan any, texts []TaskText) ([]TaskText, error) {
	type change struct{ Tasks []TaskText }
	result := e.dispatch(ctx, hookwire.TaskPlanned, session, plan, func(raw json.RawMessage) bool {
		var updated change
		if json.Unmarshal(raw, &updated) != nil || len(updated.Tasks) != len(texts) {
			return false
		}
		for _, task := range updated.Tasks {
			if strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Prompt) == "" {
				return false
			}
		}
		return true
	})
	if err := result.Err(); err != nil {
		return nil, err
	}
	if result.TransformPayload != nil {
		var updated change
		_ = json.Unmarshal(result.TransformPayload, &updated)
		for i, task := range updated.Tasks {
			texts[i] = TaskText{Title: strings.TrimSpace(task.Title), Prompt: strings.TrimSpace(task.Prompt)}
		}
	}
	for i := range texts {
		texts[i].Prompt = hookwire.WithContext(texts[i].Prompt, result.InjectContext)
	}
	return texts, nil
}

func ReportEvidence(input []string) []string {
	out := make([]string, 0, min(len(input), 8))
	for _, item := range input {
		if item = textfmt.Clip(strings.TrimSpace(item), 300); item != "" && len(out) < 8 {
			out = append(out, item)
		}
	}
	return out
}

func (e *Engine) Signal(ctx context.Context, session hookwire.SessionContext, kind, text string, evidence []string) (Signal, Result) {
	signal := Signal{Kind: kind, Text: text, Evidence: evidence}
	result := e.dispatch(ctx, hookwire.TaskSignalRaised, session, signal, func(raw json.RawMessage) bool {
		var next Signal
		return json.Unmarshal(raw, &next) == nil && next.Kind == kind && strings.TrimSpace(next.Text) != ""
	})
	if result.TransformPayload != nil {
		_ = json.Unmarshal(result.TransformPayload, &signal)
		signal.Text = textfmt.Clip(strings.TrimSpace(signal.Text), 2000)
		signal.Evidence = ReportEvidence(signal.Evidence)
	}
	for _, hint := range result.InjectContext {
		if hint.Text != "" && len(signal.Evidence) < 8 {
			signal.Evidence = append(signal.Evidence, textfmt.Clip(hint.Text, 300))
		}
	}
	return signal, result
}

type Escalation struct {
	TodoID    string `json:"todo_id"`
	Reason    string `json:"reason"`
	Recommend string `json:"recommend"`
	Urgent    bool   `json:"urgent"`
	// Options are the answers the owner picks from when the question goes to their queue (no card carries it).
	Options []string `json:"options,omitempty"`
}

// maxEscalationOptions is how many answers an escalation offers the owner's queue.
const maxEscalationOptions = 4

func ReadEscalation(raw json.RawMessage) (Escalation, error) {
	var a Escalation
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("arguments: %w", err)
	}
	a.Reason = textfmt.Clip(textfmt.OneLine(a.Reason), 120)
	a.Recommend = textfmt.Clip(textfmt.OneLine(a.Recommend), 120)
	options := a.Options[:0:0]
	for _, o := range a.Options {
		if o = textfmt.Clip(textfmt.OneLine(o), 200); o != "" {
			options = append(options, o)
		}
	}
	if len(options) > maxEscalationOptions {
		return a, errors.New("options holds at most 4 answers")
	}
	a.Options = options
	if a.Reason == "" {
		return a, errors.New("reason is required: in a sentence, what the user is to decide")
	}
	return a, nil
}

func (e *Engine) Escalation(ctx context.Context, session hookwire.SessionContext, a Escalation) (Escalation, Result) {
	result := e.dispatch(ctx, hookwire.OwnerEscalated, session, a, func(raw json.RawMessage) bool {
		next, err := ReadEscalation(raw)
		return err == nil && next.TodoID == a.TodoID
	})
	if result.TransformPayload != nil {
		a, _ = ReadEscalation(result.TransformPayload)
	}
	return a, result
}
