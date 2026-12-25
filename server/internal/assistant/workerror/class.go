package workerror

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Class is the error class of a turn that ended with error text, its runtime's kind of it (proto.TurnErrorKind) when
// the runtime said one: proto.TurnErrorUnrecoverable, proto.TurnErrorUser, proto.TurnErrorUsageLimit,
// proto.TurnErrorTransient, or "" when neither the kind nor the text tells. A permanent cause in the text outranks a
// runtime's generic kind, as TransientError reads it.
func Class(kind, text string) string {
	switch {
	case kind == proto.TurnErrorUnrecoverable || proto.UnrecoverableTurnErrorCode(text) != "":
		return proto.TurnErrorUnrecoverable
	case kind == proto.TurnErrorUsageLimit:
		return kind
	case userError(text):
		return proto.TurnErrorUser
	case kind == proto.TurnErrorUser || kind == proto.TurnErrorTransient:
		return kind
	case modelretry.Temporary(text):
		return proto.TurnErrorTransient
	}
	return ""
}

// userError reports whether text names a cause the user must resolve (userErrorStatus, userErrorWords, abortWords).
func userError(text string) bool {
	t := strings.ToLower(text)
	return userErrorStatus.MatchString(t) || containsAny(t, userErrorWords) || containsAny(t, abortWords)
}
