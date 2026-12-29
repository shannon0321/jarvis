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
