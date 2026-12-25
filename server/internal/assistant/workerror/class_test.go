package workerror

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTheErrorClassOfAFailedTurn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind, text, want string
	}{
		{"", "API Error: 409 conflict: the request was refused by policy", proto.TurnErrorUser},
		{proto.TurnErrorTransient, "API Error: 409 conflict", proto.TurnErrorUser},
		{"", "API Error: 401 invalid api key", proto.TurnErrorUser},
		{proto.TurnErrorUnrecoverable, "anything", proto.TurnErrorUnrecoverable},
		{"", "API Error: 529 overloaded", proto.TurnErrorTransient},
		{proto.TurnErrorUser, "the model is not available to this account", proto.TurnErrorUser},
		{proto.TurnErrorUsageLimit, "usage limit reached", proto.TurnErrorUsageLimit},
		{proto.TurnErrorUsageLimit, "HTTP 403 当前模型的24 小时额度已经用完，额度将在 2026-12-18 09:30:00 恢复", proto.TurnErrorUsageLimit},
		{"", "API Error: 403 forbidden", proto.TurnErrorUser},
		{"", "something odd happened", ""},
		{proto.TurnErrorNoOutput, "no output", ""},
	} {
		if got := Class(c.kind, c.text); got != c.want {
			t.Errorf("Class(%q, %q) = %q, want %q", c.kind, c.text, got, c.want)
		}
		if transient := Class(c.kind, c.text) == proto.TurnErrorTransient; c.kind == "" && transient != TransientError(c.text) {
			t.Errorf("%q: Class and TransientError disagree", c.text)
		}
	}
}
