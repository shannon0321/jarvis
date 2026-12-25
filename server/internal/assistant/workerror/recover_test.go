package workerror

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestWhoCanRecoverAFailedTurn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, kind, text, want string
	}{
		{"conflict refusal is the supervisor's", "", "API Error: 409 conflict: the request was refused by policy", RecoverSupervisor},
		{"conflict the runtime calls transient", proto.TurnErrorTransient, "API Error: 409 conflict", RecoverSupervisor},
		{"request too large", "", "API Error: 413 request too large", RecoverSupervisor},
		{"bad request", "", "API Error: 400 invalid_request_error", RecoverSupervisor},
		{"full context", proto.TurnErrorUser, "prompt is too long", RecoverSupervisor},
		{"sealed conversation", proto.TurnErrorUnrecoverable, "anything", RecoverSupervisor},
		{"unnamed error", "", "something odd happened", RecoverSupervisor},
		{"runtime user kind without a cause", proto.TurnErrorUser, "the model is not available to this account", RecoverSupervisor},
		{"key refused", "", "API Error: 401 invalid api key", RecoverOwner},
		{"permission refused", "", "API Error: 403 forbidden", RecoverOwner},
		{"signed out", proto.TurnErrorUser, "Not logged in · Please run /login", RecoverOwner},
		{"billing", "", "Your credit balance is too low", RecoverOwner},
		{"owner aborted", "", "Request was aborted.", RecoverOwner},
		{"auth outranks a transient kind", proto.TurnErrorTransient, "authentication_error", RecoverOwner},
		{"overloaded", "", "API Error: 529 overloaded", RecoverSystem},
		{"usage limit", proto.TurnErrorUsageLimit, "usage limit reached", RecoverSystem},
	} {
		if got := RecoverableBy(c.kind, c.text); got != c.want {
			t.Errorf("%s: RecoverableBy(%q, %q) = %q, want %q", c.name, c.kind, c.text, got, c.want)
		}
	}
}

// A user abort and the auth failures still read as user errors no "Continue" fixes.
func TestAbortsStayUserErrors(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"Request was aborted.", "interrupted by user"} {
		if Class("", text) != proto.TurnErrorUser || TransientError(text) {
			t.Errorf("%q: class %q, transient %v", text, Class("", text), TransientError(text))
		}
	}
}
