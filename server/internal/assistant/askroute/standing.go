package askroute

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// StandingIntent is what going ahead on a question card does, as Main named it when it handed the card to the owner
// (ask_escalate's standing). An owner's standing authorization answers a card on this alone: the card's own words are
// never read for it, and a card without an intent stays the owner's.
type StandingIntent struct {
	// Proceed is the label of the option that goes ahead; empty for a question without options.
	Proceed string `json:"proceed,omitempty"`
	// Actions are every effect going ahead takes, in the standing-authorization vocabulary.
	Actions []string `json:"actions"`
	// Target is the pull request it acts on, by URL; empty when it names none.
	Target string `json:"target,omitempty"`
	// Paths are the directories it acts in, absolute, "~/…" or relative to the session's directory.
	Paths []string `json:"paths,omitempty"`
}

// ReadStandingIntents reads the standing of ask_escalate's arguments: each card's intent by its interaction id. A field
// outside StandingIntent is refused.
func ReadStandingIntents(args json.RawMessage) (map[string]StandingIntent, error) {
	var a struct {
		Standing map[string]json.RawMessage `json:"standing"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("arguments: %w", err)
	}
	intents := make(map[string]StandingIntent, len(a.Standing))
	for id, raw := range a.Standing {
		var intent StandingIntent
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&intent); err != nil {
			return nil, fmt.Errorf("standing for %s: %w (its fields: proceed, actions, target, paths)", id, err)
		}
		intents[strings.TrimSpace(id)] = intent
	}
	return intents, nil
}

// StandingCardCandidate: ix is an agent's own question a standing authorization could answer: plain questions (no
// secret, form or MCP elicitation, not an assistant conversation's own, no two alike) whose tool input, when it has one,
// holds those questions and nothing else.
func StandingCardCandidate(ix proto.Interaction) bool {
	if ix.Kind != proto.IxQuestion || len(ix.Questions) == 0 || ix.IsAssistantQuestion() || proto.HasDuplicateQuestionText(ix.Questions) ||
		ix.Secret || len(ix.Fields) > 0 || ix.Elicitation != nil {
		return false
	}
	if len(ix.ToolInput) == 0 {
		return true
	}
	type inputQuestion struct {
		Question        string                 `json:"question"`
		Header          string                 `json:"header"`
		MultiSelect     *bool                  `json:"multiSelect"`
		MultiSelectWire *bool                  `json:"multi_select"`
		Options         []proto.QuestionOption `json:"options"`
	}
	var input struct {
		Questions []inputQuestion `json:"questions"`
	}
	decoder := json.NewDecoder(bytes.NewReader(ix.ToolInput))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	return slices.EqualFunc(input.Questions, ix.Questions, func(in inputQuestion, q proto.Question) bool {
		if in.MultiSelect != nil && in.MultiSelectWire != nil && *in.MultiSelect != *in.MultiSelectWire {
			return false
		}
		multiple := in.MultiSelect != nil && *in.MultiSelect || in.MultiSelectWire != nil && *in.MultiSelectWire
		return in.Question == q.Question && in.Header == q.Header && multiple == q.MultiSelect && q.Recommend == "" &&
			slices.Equal(in.Options, q.Options)
	})
}

// StandingAnswer is how a standing authorization answers card ix whose going ahead is intent: its one single-select
// question, with intent.Proceed when that is the label of exactly one of its options and the option is a plain answer,
// or with "" (for the caller to word) when the question offers no options and intent names none. False for any other
// card.
func StandingAnswer(ix proto.Interaction, intent StandingIntent) (question, answer string, ok bool) {
	if !StandingCardCandidate(ix) || len(ix.Questions) != 1 || ix.Questions[0].MultiSelect {
		return "", "", false
	}
	q := ix.Questions[0]
	if len(q.Options) == 0 {
		return q.Question, "", intent.Proceed == ""
	}
	matched := slices.DeleteFunc(slices.Clone(q.Options), func(o proto.QuestionOption) bool { return o.Label != intent.Proceed })
	if len(matched) != 1 || matched[0].Action != "" {
		return "", "", false
	}
	return q.Question, intent.Proceed, true
}
