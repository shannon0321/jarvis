package workerror

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// TransientError reports whether a model API error text represents a temporary service failure worth retrying,
// rather than an error the user must resolve (sign-in, key, invalid request, context length, user abort).
func TransientError(text string) bool {
	if proto.UnrecoverableTurnErrorCode(text) != "" || userError(text) {
		return false
	}
	return modelretry.Temporary(text)
}

// RateLimitError reports whether a transient error is a rate limit (429) that warrants a longer backoff.
func RateLimitError(text string) bool {
	t := strings.ToLower(text)
	return rateLimitStatus.MatchString(t) || strings.Contains(t, "rate limit") || strings.Contains(t, "rate_limit") ||
		strings.Contains(t, "too many requests")
}

var (
	// userErrorStatus: HTTP statuses a "Continue" cannot fix: a bad request (400), sign-in or permission (401, 403),
	// a conflict/compliance refusal (409), or a request too large (413).
	userErrorStatus = lazyre.New(`\b(400|401|403|409|413)\b`)
	rateLimitStatus = lazyre.New(`\b429\b`)
	userErrorWords  = append(append(slices.Clone(turnmodel.AuthErrorWords), turnmodel.ImageLimitErrorWords...),
		"invalid_request_error", "invalid request", "prompt is too long", "context length", "context window", "context_length_exceeded",
		"maximum context", "too many tokens")
)
