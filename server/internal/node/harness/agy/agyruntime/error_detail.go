package agyruntime

import (
	"cmp"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type turnFailure struct {
	Code    string
	Kind    string
	Message string
}

var (
	errorURLPattern    = lazyre.New(`https?://\S+`)
	errorSignalPattern = lazyre.New(`(?i)\b(?:400|401|402|403|404|408|409|413|422|429|500|502|503|504|520|521|522|523|524|529|DEADLINE_EXCEEDED|UNAVAILABLE|INTERNAL|RESOURCE_EXHAUSTED|UNAUTHENTICATED|PERMISSION_DENIED|INVALID_ARGUMENT|FAILED_PRECONDITION|ABORTED)\b|deadline exceeded|service unavailable|internal error|overloaded|rate limit|too many requests|quota|connection reset|connection refused|connection closed|unexpected eof|timed out|timeout`)
)

func hasPermanentOrQuotaEvidence(text string) bool {
	return proto.UnrecoverableTurnErrorCode(text) != "" ||
		isQuotaFailure(strings.ToLower(text)) ||
		turnmodel.ImageLimitErrorText(text) ||
		modelretry.Permanent(text)
}

func isStackTraceLine(line string) bool {
	return strings.HasPrefix(line, "goroutine ") ||
		strings.HasPrefix(line, "at ") ||
		strings.HasPrefix(line, "created by ")
}

func firstDiagnosticLine(full string) string {
	full = strings.TrimSpace(full)
	if full == "" {
		return ""
	}
	var fallback, signal string
	for line := range strings.SplitSeq(full, "\n") {
		line = sanitizeNativeErrorLine(line)
		if line == "" || isStackTraceLine(line) {
			continue
		}
		if fallback == "" {
			fallback = line
		}
		if hasPermanentOrQuotaEvidence(line) {
			return line
		}
		if signal == "" && errorSignalPattern.MatchString(line) {
			signal = line
		}
	}
	return firstNonEmpty(signal, fallback)
}

func sanitizeDiagnosticLines(full string) string {
	full = strings.TrimSpace(full)
	if full == "" {
		return ""
	}
	var head, signals []string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(full, "\n") {
		line = sanitizeNativeErrorLine(line)
		if line == "" || isStackTraceLine(line) {
			continue
		}
		if len(head) < 6 {
			head = append(head, line)
			seen[line] = true
			continue
		}
		if !seen[line] && (hasPermanentOrQuotaEvidence(line) || errorSignalPattern.MatchString(line)) {
			signals = append(signals, line)
			seen[line] = true
		}
	}
	return strings.Join(append(head, signals...), " ")
}

func sanitizeNativeErrorLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = textfmt.OneLine(s)
	s = redact.Text(s, "[redacted]")
	s = errorURLPattern.ReplaceAllString(s, "[url]")
	return strings.TrimSpace(s)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isQuotaFailure(lower string) bool {
	if strings.Contains(lower, "quota reached") ||
		strings.Contains(lower, "individual quota") ||
		strings.Contains(lower, "usage limit") ||
		strings.Contains(lower, "usage_limit") ||
		strings.Contains(lower, "quota_exhausted") ||
		strings.Contains(lower, "insufficient_quota") {
		return true
	}
	if strings.Contains(lower, "resource_exhausted") || strings.Contains(lower, "resourceexhausted") {
		// Distinguish burst rate limits (429 / rate limit / overloaded) from exhausted quotas.
		if strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") ||
			strings.Contains(lower, "rate_limit") || strings.Contains(lower, "too many requests") ||
			strings.Contains(lower, "overloaded") || strings.Contains(lower, "at capacity") {
			return false
		}
		return true
	}
	return false
}

// classifyTurnFailure classifies a failed agy turn (a refused prompt or the ⚠ notice agy
// prints instead of a reply) using all sanitized evidence, so permanent or quota details
// win over transient summaries, while exposing the concise display string.
func classifyTurnFailure(display, evidence string) turnFailure {
	detail := strings.TrimSpace(display)
	ev := strings.TrimSpace(evidence)
	combined := ev
	switch {
	case combined == "":
		combined = detail
	case detail != "" && !strings.Contains(combined, detail):
		combined = combined + " | " + detail
	}
	if detail == "" && combined == "" {
		return turnFailure{
			Code:    "agy_turn_failed",
			Kind:    proto.TurnErrorTransient,
			Message: i18n.T(i18n.Default, "rpc-errors.agy_turn_failed"),
		}
	}
	msg := cmp.Or(detail, textfmt.Clip(textfmt.OneLine(combined), 240))
	if code := proto.UnrecoverableTurnErrorCode(combined); code != "" {
		return turnFailure{Code: code, Kind: proto.TurnErrorUnrecoverable, Message: msg}
	}
	if isQuotaFailure(strings.ToLower(combined)) {
		if detail == "" {
			msg = i18n.T(i18n.Default, "rpc-errors.agy_provider_quota")
		}
		return turnFailure{Code: "resource_exhausted", Kind: proto.TurnErrorUsageLimit, Message: msg}
	}
	if turnmodel.ImageLimitErrorText(combined) {
		// The conversation's pictures exceed what one request may carry: a Continue resends them and fails again.
		return turnFailure{Code: proto.TurnErrorImagesTooLarge, Kind: proto.TurnErrorUser, Message: msg}
	}
	if modelretry.MissingCatalogKey(combined) {
		return turnFailure{Code: modelCatalogUnavailable, Kind: proto.TurnErrorTransient, Message: i18n.T(i18n.Default, "rpc-errors.model_catalog_unavailable")}
	}
	if modelretry.Permanent(combined) {
		return turnFailure{Code: "agy_turn_failed", Kind: proto.TurnErrorUser, Message: msg}
	}
	// Remaining native backend failures without permanent/quota evidence are treated as
	// transient so bounded automatic retries run before escalating a decision card.
	return turnFailure{Code: "agy_turn_failed", Kind: proto.TurnErrorTransient, Message: msg}
}

func isHeldCLIWarningFailure(raw string) bool {
	text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "⚠"))
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	return strings.HasPrefix(lower, "agent executor error:") ||
		strings.Contains(lower, "transport error") ||
		strings.Contains(lower, "stream was interrupted") ||
		proto.UnrecoverableTurnErrorCode(text) != "" ||
		turnmodel.ImageLimitErrorText(text) ||
		isQuotaFailure(lower)
}
