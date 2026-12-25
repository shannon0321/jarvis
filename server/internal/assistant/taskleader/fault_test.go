package taskleader

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TestAFaultASupervisorCannotRemedyGoesToTheDispatcher: a check that falls due beside a worker poisoned by a request
// the service refuses wakes the supervisor once for the check; the fault goes to the conversation that dispatches.
func TestAFaultASupervisorCannotRemedyGoesToTheDispatcher(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		class string
		want  Destination
	}{
		{proto.TurnErrorUser, ToMain},
		{proto.TurnErrorUnrecoverable, ToMain},
		{proto.TurnErrorTransient, ToSupervisor},
		{proto.TurnErrorUsageLimit, ToSupervisor},
		{"", ToSupervisor},
	} {
		if got := RouteFault(c.class); got != c.want {
			t.Errorf("class %q: %s, want %s", c.class, got, c.want)
		}
	}
	if Route(KindCheckDue, "", "") != ToSupervisor {
		t.Fatal("the due check left its supervisor")
	}
}
