// Package modelretry classifies temporary model failures and bounds retry delays.
package modelretry

import (
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

var permanentStatusCodes = []string{"400", "401", "402", "403", "404", "405", "409", "410", "413", "422", "501", "505"}
var temporaryStatus = lazyre.New(`\b(?:408|429|500|502|503|504|520|521|522|523|524|529)\b`)
var upstream5xxStatusCodes = []string{"500", "502", "503", "504", "520", "521", "522", "523", "524", "529"}
var rateLimitStatusCodes = []string{"429"}
var missingCatalogKey = lazyre.New(`(?i)\bunknown model key MODEL_PLACEHOLDER_\w+: model not found\b`)

// MissingCatalogKey identifies the executor's internal lookup failure. Older
// runners passed this diagnostic through as a rejection of the selected model.
func MissingCatalogKey(text string) bool { return missingCatalogKey.MatchString(text) }

var explicitHTTPStatus = lazyre.New(`(?i)\b(?:http(?:/[0-9.]+)?(?: status(?: code)?| error)?|(?:http_)?status(?:[ _]code)?|api error|returned(?: status)?)\b\s*["=: (]*\s*(5[0-9]{2})\b`)

func isASCIIWordByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

func hasStatusCode(text string, codes []string) bool {
	for i := 0; i+3 <= len(text); i++ {
		if text[i] < '4' || text[i] > '5' {
			continue
		}
		if (i > 0 && isASCIIWordByte(text[i-1])) || (i+3 < len(text) && isASCIIWordByte(text[i+3])) {
			continue
		}
		tok := text[i : i+3]
		for _, c := range codes {
			if tok == c {
				return true
			}
		}
	}
	return false
}

// containsFoldASCII matches an ASCII lowercase marker case-insensitively without allocating a lowercased copy.
func containsFoldASCII(text, lowerMarker string) bool {
	for i := 0; i+len(lowerMarker) <= len(text); i++ {
		c := text[i]
		if c == lowerMarker[0] || (c >= 'A' && c <= 'Z' && c+('a'-'A') == lowerMarker[0]) {
			if strings.EqualFold(text[i:i+len(lowerMarker)], lowerMarker) {
				return true
			}
		}
	}
	return false
}

// Temporary requires positive evidence of a recoverable failure. Permanent
// evidence wins even when an error also quotes an upstream temporary failure.
func Temporary(text string) bool {
	t := strings.ToLower(text)
	if Permanent(t) {
		return false
	}
	if temporaryStatus.MatchString(t) {
		return true
	}
	for _, word := range []string{
		"rate limit", "rate_limit", "too many requests", "overloaded", "at capacity", "no eligible upstream",
		"timed out", "timeout", "deadline exceeded", "deadline_exceeded", "socket hang up", "econnreset", "econnrefused", "eai_again",
		"connection reset", "connection refused", "connection closed", "connection error", "connection lost", "connection dropped",
		"broken pipe", "reset by peer", "unexpected eof", ": eof", "network error",
		"upstream connect error", "upstream request timeout", "upstream unavailable", "upstream error",
		"network is unreachable", "fetch failed", "stream disconnected", "stream error", "stream interrupted", "stream was interrupted",
		"internal server error", "internal error", "internal_error", "code = internal", "code=internal", "(internal)",
		"service unavailable", "bad gateway", "gateway timeout", "temporarily unavailable",
		"code = unavailable", "code=unavailable", "status: unavailable", "(unavailable)", "unavailable:",
		"code = deadlineexceeded", "code=deadlineexceeded", "(deadline_exceeded)",
		"code = aborted", "code=aborted",
		"can't reach the api server", "unable to connect to api", "no response from api",
	} {
		if strings.Contains(t, word) {
			return true
		}
	}
	return false
}

var accountExhaustedWords = []string{
	"no other eligible account",
	"no eligible upstream",
	"upstream attempt budget is exhausted",
	"upstream attempt budget exhausted",
}

var rateLimitWords = []string{"rate limit", "rate_limit", "too many requests"}

var upstreamServerWords = []string{
	"internal server error",
	"bad gateway",
	"service unavailable",
	"gateway timeout",
	"overloaded",
	"at capacity",
	"temporarily unavailable",
	"upstream connect error",
	"upstream request timeout",
	"upstream unavailable",
}

var permanentWords = []string{
	"unauthorized", "unauthenticated", "authentication", "permission denied", "permission_denied", "access denied", "forbidden", "invalid api key",
	"api key missing", "missing api key", "not logged in", "sign in", "login required", "token expired",
	"invalid_request", "invalid request", "invalid_argument", "failed_precondition", "out_of_range", "unimplemented",
	"model_not_found", "model not found", "model does not exist",
	"context length", "context window", "context_length", "prompt is too long", "too many tokens",
	"usage limit", "usage_limit", "quota_exhausted", "insufficient_quota", "individual quota",
	"privacy compliance", "policy violation",
	"interrupted by user", "aborted by user", "user aborted", "request was aborted", "cancelled", "canceled",
	"tool loop", "repeated tool", "user decision required",
}

// AccountExhausted recognizes a provider response saying that its upstream
// account pool has no account available for another attempt. It remains a
// transient classification; the caller's policy decides whether to retry it.
func AccountExhausted(text string) bool {
	for _, word := range accountExhaustedWords {
		if containsFoldASCII(text, word) {
			return true
		}
	}
	return false
}

// TransientHTTP5xx uses the structured status when supplied and otherwise reads the CLI's error text.
func TransientHTTP5xx(text string, status int) bool {
	if AccountExhausted(text) || Permanent(text) || hasStatusCode(text, rateLimitStatusCodes) {
		return false
	}
	if status != 0 {
		return slices.Contains(upstream5xxStatusCodes, strconv.Itoa(status))
	}
	match := explicitHTTPStatus.FindStringSubmatch(text)
	return len(match) > 0 && slices.Contains(upstream5xxStatusCodes, match[1])
}

// UpstreamServerError recognizes an upstream 5xx or gateway/capacity outage
// (including explicit account-pool exhaustion), distinct from 4xx client/auth
// failures, 429 rate limits, subscription usage limits, and local socket timeouts.
func UpstreamServerError(text string) bool {
	if AccountExhausted(text) {
		return true
	}
	if Permanent(text) || hasStatusCode(text, rateLimitStatusCodes) {
		return false
	}
	for _, rl := range rateLimitWords {
		if containsFoldASCII(text, rl) {
			return false
		}
	}
	if hasStatusCode(text, upstream5xxStatusCodes) {
		return true
	}
	for _, word := range upstreamServerWords {
		if containsFoldASCII(text, word) {
			return true
		}
	}
	return false
}

// Permanent recognizes explicit evidence that continuation cannot fix.
func Permanent(text string) bool {
	if hasStatusCode(text, permanentStatusCodes) {
		return true
	}
	for _, word := range turnmodel.AuthErrorWords {
		if containsFoldASCII(text, word) {
			return true
		}
	}
	for _, word := range permanentWords {
		if containsFoldASCII(text, word) {
			return true
		}
	}
	return false
}
