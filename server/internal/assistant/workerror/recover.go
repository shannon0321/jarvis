package workerror

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// Who can recover a failed turn: the to-do projection's next actor reads it for an interrupted run.
const (
	RecoverSystem     = "system"     // the hub retries it, or waits out a usage limit
	RecoverSupervisor = "supervisor" // its supervisor (or a recovery policy) reroutes, splits or resumes the work
	RecoverOwner      = "owner"      // sign-in, a key, a permission or billing, or the owner stopped it: only they can
)

// RecoverableBy is who can recover a turn that ended with error text, kind its runtime's kind of it when it said one:
// the owner for a sign-in, key, permission or billing failure (401, 403, the auth words) and for a turn the owner
// aborted; the system for a moment's failure or a usage limit; else its supervisor, which can reroute, split or resume
// the work. So a conflict or compliance refusal (409), a request too large (413), a bad request, a full context, too
// many pictures, a sealed conversation and an error nobody named are the supervisor's, though a "Continue" fixes none
// of them (Class still calls most of them the user's).
func RecoverableBy(kind, text string) string {
	t := strings.ToLower(text)
	if ownerErrorStatus.MatchString(t) || turnmodel.AuthErrorText(t) || containsAny(t, abortWords) {
		return RecoverOwner
	}
	if c := Class(kind, text); c == proto.TurnErrorTransient || c == proto.TurnErrorUsageLimit {
		return RecoverSystem
	}
	return RecoverSupervisor
}

var (
	// ownerErrorStatus: sign-in or permission refused (401, 403).
	ownerErrorStatus = lazyre.New(`\b(401|403)\b`)
	// abortWords: the owner stopped the request.
	abortWords = []string{"interrupted by user", "request was aborted", "aborted by user", "user aborted"}
)

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}
