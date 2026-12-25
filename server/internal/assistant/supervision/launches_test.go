package supervision

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestLaunchProjectionRequiresAnActiveAttempt(t *testing.T) {
	t.Parallel()
	var attempts Launches
	const id = "example-task"
	queue := &TaskQueue{}
	check := func(want assistantwire.TodoLaunchState, blockers ...string) {
		t.Helper()
		if got := attempts.State(id, blockers, true, queue); got != want {
			t.Fatalf("state = %q, want %q", got, want)
		}
	}
	check(assistantwire.TodoLaunchWaiting, "example-prerequisite")
	check(assistantwire.TodoLaunchQueued)
	queue.Claimed = true
	check(assistantwire.TodoLaunchUnconfirmed)
	finish := attempts.Track(id)
	check(assistantwire.TodoLaunchStarting)
	check(assistantwire.TodoLaunchWaiting, "example-reopened-prerequisite")
	finish()
	check(assistantwire.TodoLaunchUnconfirmed)
}
