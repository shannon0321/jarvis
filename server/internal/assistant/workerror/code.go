package workerror

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var httpStatus = lazyre.New(`\b([45]\d\d)\b`)

// BoardCode is the first failure among a task's run sessions as one standard token for Main's board (err=), or ""
// when none of them failed: the HTTP status the error text names with its kind (400_restricted, 403_quota,
// 429_rate_limited), else the runtime's code or kind (not_logged_in, usage_limit), so one board shows whether a
// failure is one run's or a whole model channel's.
func BoardCode(sessions []proto.Session) string {
	for _, c := range sessions {
		if code := TurnCode(c); code != "" {
			return code
		}
	}
	return ""
}

// TurnCode is session c's turn error as BoardCode reads it; "" without one.
func TurnCode(c proto.Session) string {
	if c.TurnError == "" && c.TurnErrorCode == "" && (c.TurnErrorKind == "" || proto.SilentTurnKind(c.TurnErrorKind)) {
		return ""
	}
	text := strings.ToLower(c.TurnError)
	kind := ""
	switch {
	case c.TurnErrorKind == proto.TurnErrorUsageLimit || containsAny(text, []string{"quota", "usage limit", "usage_limit", "insufficient", "billing", "exceeded your"}):
		kind = "quota"
	case containsAny(text, []string{"restrict", "forbidden", "not allowed", "policy", "permission"}):
		kind = "restricted"
	case RateLimitError(text) || c.TurnErrorCode == proto.TurnErrorRateLimited:
		kind = "rate_limited"
	}
	if m := httpStatus.FindStringSubmatch(text); m != nil {
		if kind == "" {
			return m[1]
		}
		return m[1] + "_" + kind
	}
	for _, code := range []string{c.TurnErrorCode, kind, c.TurnErrorKind} {
		if code != "" {
			return code
		}
	}
	return "turn_error"
}

// StallCode is the stall watch's words as one token (worker offline: worker_offline); "" when not stalled.
func StallCode(words string) string {
	return strings.Join(strings.Fields(strings.ToLower(words)), "_")
}
