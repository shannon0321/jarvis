// Package workerror formats model-service failure cards and classifies errors for agent work triage.
package workerror

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// LegacyTransientTurnError reports whether a session carries a legacy opaque provider turn-failure
// without permanent error evidence.
func LegacyTransientTurnError(c proto.Session) bool {
	if modelretry.Permanent(c.TurnError) {
		return false
	}
	if c.TurnErrorCode == "agy_turn_failed" {
		return true
	}
	text := strings.TrimSpace(c.TurnError)
	if text == "" {
		return false
	}
	for _, l := range i18n.Langs {
		if text == i18n.T(l, "rpc-errors.agy_turn_failed") {
			return true
		}
	}
	return false
}

// ServiceLabel names the provider and model behind a failed session turn.
func ServiceLabel(l i18n.Lang, c proto.Session) string {
	provider := textfmt.FirstNonEmpty(strings.TrimSpace(c.AgentLabel), strings.TrimSpace(c.Launcher), strings.TrimSpace(c.Agent))
	model := strings.TrimSpace(c.Model)
	switch {
	case provider != "" && model != "" && !strings.EqualFold(provider, model):
		return i18n.T(l, "assistant-agents_work.model_service_with_model", i18n.Args{"service": provider, "model": model})
	case provider != "":
		return provider
	case model != "":
		return model
	default:
		return i18n.T(l, "assistant-agents_work.model_service_default")
	}
}

// ModelErrorLine formats the compact list summary for a model service error.
func ModelErrorLine(l i18n.Lang, c proto.Session, errText string) string {
	service := ServiceLabel(l, c)
	return textfmt.Clip(textfmt.OneLine(i18n.T(l, "assistant-agents_work.model_error", i18n.Args{
		"service": service,
		"error":   errText,
	})), 60)
}

func pauseOption(l i18n.Lang) proto.QuestionOption {
	return proto.QuestionOption{
		Label:       i18n.T(l, "assistant-agents_work.answer_pause_task"),
		Description: i18n.T(l, "assistant-agents_work.answer_pause_task_desc"),
		Action:      proto.QuestionOptionDefer,
	}
}

func manualContinueOption(l i18n.Lang) proto.QuestionOption {
	return proto.QuestionOption{
		Label:       i18n.T(l, "assistant-agents_work.answer_manual_continue"),
		Description: i18n.T(l, "assistant-agents_work.answer_manual_continue_desc"),
	}
}

// ManualErrorWork builds the paused user-decision state for non-transient model errors
// (such as auth, permission, compliance 409, or invalid configuration).
func ManualErrorWork(l i18n.Lang, c proto.Session) *proto.WorkState {
	service := ServiceLabel(l, c)
	detail := textfmt.Clip(textfmt.OneLine(c.TurnError), 300)
	ask, options := "assistant-agents_work.model_error_ask", []proto.QuestionOption{manualContinueOption(l), pauseOption(l)}
	if c.TurnErrorCode == proto.TurnErrorImagesTooLarge || turnmodel.ImageLimitErrorText(c.TurnError) {
		// A Continue resends the same pictures: only a successor that starts from a summary gets past the limit.
		ask, options = "assistant-agents_work.images_too_large_ask", []proto.QuestionOption{pauseOption(l)}
	}
	return &proto.WorkState{
		Phase: proto.WorkBlocked,
		On:    proto.WaitUser,
		Line:  ModelErrorLine(l, c, c.TurnError),
		Questions: []proto.Question{{
			Header:   i18n.T(l, "assistant-agents_work.header_model"),
			Question: i18n.T(l, ask, i18n.Args{"service": service, "error": detail}),
			Options:  options,
		}},
	}
}

// LimitUnknownWork builds the paused user-decision state for a usage limit whose reset time is unknown.
func LimitUnknownWork(l i18n.Lang, c proto.Session) *proto.WorkState {
	service := ServiceLabel(l, c)
	detail := textfmt.Clip(textfmt.OneLine(c.TurnError), 300)
	return &proto.WorkState{
		Phase: proto.WorkBlocked,
		On:    proto.WaitUser,
		Line: textfmt.Clip(textfmt.OneLine(i18n.T(l, "assistant-agents_work.limit_line", i18n.Args{
			"service": service,
			"error":   c.TurnError,
		})), 60),
		Questions: []proto.Question{{
			Header: i18n.T(l, "assistant-agents_work.header_limit"),
			Question: i18n.T(l, "assistant-agents_work.limit_ask", i18n.Args{
				"service": service,
				"error":   detail,
			}),
			Options: []proto.QuestionOption{manualContinueOption(l), pauseOption(l)},
		}},
	}
}

// OffersModelRecovery recognizes the built-in recovery choices on a live or restored card.
func OffersModelRecovery(w proto.WorkState) bool {
	for _, q := range w.Questions {
		for _, option := range q.Options {
			if action := CanonicalAction(option.Label); action == "handled" || action == "retry" {
				return true
			}
		}
	}
	return false
}

// CanonicalAction maps localized model-error card option labels back to their action kind ("retry", "handled", "skip").
func CanonicalAction(label string) string {
	for _, l := range i18n.Langs {
		switch label {
		case i18n.T(l, "assistant-agents_work.answer_retry_once"):
			return "retry"
		case i18n.T(l, "assistant-agents_work.answer_manual_continue"):
			return "handled"
		case i18n.T(l, "assistant-agents_work.answer_pause_task"):
			return "skip"
		}
	}
	return ""
}

// CanonicalAnswer maps localized model-error card option labels back to their caller-supplied canonical constants.
func CanonicalAnswer(label, retryConst, handledConst, skipConst string) string {
	switch CanonicalAction(label) {
	case "retry":
		return retryConst
	case "handled":
		return handledConst
	case "skip":
		return skipConst
	default:
		return label
	}
}

// IsRetryOnceAnswer reports whether any answer is the localized "Retry once" option,
// saved in a legacy model-error card.
func IsRetryOnceAnswer(answers []string) bool {
	for _, a := range answers {
		for _, l := range i18n.Langs {
			if a == i18n.T(l, "assistant-agents_work.answer_retry_once") {
				return true
			}
		}
	}
	return false
}

// IsPauseTaskAnswer reports whether label is the localized "Pause task" option.
func IsPauseTaskAnswer(label string) bool {
	for _, l := range i18n.Langs {
		if label == i18n.T(l, "assistant-agents_work.answer_pause_task") {
			return true
		}
	}
	return false
}

// DeferredLine returns the localized work summary line after the user pauses or skips a card.
func DeferredLine(l i18n.Lang, answers []string) string {
	for _, a := range answers {
		if IsPauseTaskAnswer(a) {
			return i18n.T(l, "assistant-agents_work.you_paused")
		}
	}
	return i18n.T(l, "assistant-agents_work.you_skipped")
}

// DeferredOption only interprets an option actually offered on this card. A
// free-text answer, or one part of a multiple selection, remains an agent answer.
func DeferredOption(q proto.Question, answer string, isPause func(string) bool) bool {
	if q.MultiSelect {
		return false
	}
	for _, option := range q.Options {
		if option.Label != answer {
			continue
		}
		if option.Action == proto.QuestionOptionDefer {
			return true
		}
		// Legacy cards predate structured option actions. Migrate this explicit
		// pause label only; substring matching could discard a conditional answer.
		return option.Action == "" && legacyDeferredLabel(answer, isPause)
	}
	return false
}

// legacyDeferredWorkLabel recognizes a standalone pause followed by an explicit
// postponement. The bounded suffixes intentionally exclude conditional requests.
func legacyDeferredLabel(label string, isPause func(string) bool) bool {
	parts := strings.FieldsFunc(label, func(r rune) bool { return r == ',' || r == '，' })
	if len(parts) != 2 {
		return false
	}
	if !isPause(strings.TrimSpace(parts[0])) {
		return false
	}
	switch strings.TrimSpace(parts[1]) {
	case "稍后再处理", "稍后再验收", "稍后再决定", "稍后再确认", "稍后再回复", "稍后再讨论", "稍后再继续", "稍后再说", "以后再说": // i18n-ignore: compatibility with persisted model-generated option labels
		return true
	default:
		return false
	}
}
