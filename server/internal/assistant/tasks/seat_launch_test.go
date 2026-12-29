package tasks

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSeatSessionTakesOnlyTheExactLaunch(t *testing.T) {
	launch := managerstore.TaskSeatLaunch{Agent: managerstore.TodoAgentRow{SessionID: "native"}, LaunchID: "prepared"}
	for _, tc := range []struct {
		session, created string
		want             bool
	}{
		{"native", "", true},
		{"native", "prepared", true},
		{"own-id", "prepared", true},
		{"own-id", "native", true},
		{"own-id", "", false},
		{"own-id", "another", false},
	} {
		c := proto.Session{SessionID: tc.session, Hierarchy: &proto.SessionHierarchy{CreationID: tc.created}}
		if got := SeatSession(launch, c); got != tc.want {
			t.Errorf("session %q created as %q = %t", tc.session, tc.created, got)
		}
	}
	if SeatSession(managerstore.TaskSeatLaunch{Agent: managerstore.TodoAgentRow{SessionID: "native"}}, proto.Session{SessionID: "own-id"}) {
		t.Error("a launch without a prepared ID matched a session without a creation record")
	}
}

func TestSeatCheckoutIsTheWorktreeItsLinkRecorded(t *testing.T) {
	const main, blue = "/code/main", "/code/.worktrees/blue"
	for _, tc := range []struct{ name, root, linked, cwd, want string }{
		{"given a worktree from the main checkout", main, blue, main, blue},
		{"in the main checkout itself", main, main, main, main},
		{"sits in the worktree", main, blue, blue, blue},
		{"moved elsewhere since", main, blue, "/code/other", "/code/other"},
		{"no repository", "", blue, main, main},
		{"no recorded folder", main, "", main, main},
	} {
		if got := SeatCheckout(tc.root, tc.linked, proto.Session{Cwd: tc.cwd}); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
