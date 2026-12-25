package workerror

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAFailedRunReadsAsOneStandardShortCode(t *testing.T) {
	t.Parallel()
	for want, c := range map[string]proto.Session{
		"403_quota":        {TurnError: `API Error: 403 {"type":"usage_limit"}`},
		"400_restricted":   {TurnError: "API Error: 400 model access is restricted for this account"},
		"429_rate_limited": {TurnError: "429 Too Many Requests"},
		"500":              {TurnError: "API Error: 500 internal error"},
		"not_logged_in":    {TurnError: "please log in", TurnErrorCode: proto.TurnErrorNotLoggedIn},
		"quota":            {TurnError: "limit reached", TurnErrorKind: proto.TurnErrorUsageLimit},
		"turn_error":       {TurnError: "something odd"},
		"":                 {TurnErrorKind: proto.TurnErrorNoOutput},
	} {
		if got := TurnCode(c); got != want {
			t.Errorf("%+v: %q, want %q", c, got, want)
		}
	}
	if BoardCode([]proto.Session{{}, {TurnError: "API Error: 403 quota exceeded"}}) != "403_quota" || BoardCode(nil) != "" {
		t.Error("board code takes the first failed run")
	}
	if StallCode("worker  offline") != "worker_offline" || StallCode("") != "" {
		t.Error("stall code")
	}
}
