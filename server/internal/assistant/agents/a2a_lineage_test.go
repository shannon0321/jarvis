package agents

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestA2ALaunchLineagePreservesTheImmediateParentAcrossMachines(t *testing.T) {
	t.Parallel()
	root := Ref{"first", "worker"}
	started := time.Unix(100, 0)
	rows := []managerstore.A2ALaunchOrigin{
		{Machine: "second", Session: "peer", ParentMachine: root.Machine, ParentSession: root.Session, Created: started},
		{Machine: "third", Session: "nested", ParentMachine: "second", ParentSession: "peer", Created: started.Add(time.Second)},
	}
	session := proto.Session{SessionID: "nested"}
	match := func(r Ref, at time.Time) (string, bool) {
		if r == root && at.Equal(started) {
			return "task", true
		}
		return "", false
	}
	spawn := AnnotateTaskSpawns("third", []proto.Session{session}, rows, match)
	if spawn[0].SpawnFrom != "task@second/peer" || session.SpawnFrom != "" {
		t.Fatalf("wrong or in-place lineage: %+v", spawn)
	}
	stopped := AnnotateTaskSpawns("third", []proto.Session{session}, rows, func(r Ref, at time.Time) (string, bool) {
		if r == (Ref{"second", "peer"}) {
			return "", true // an explicit, different assignment wins over the old A2A edge
		}
		return match(r, at)
	})
	if stopped[0].SpawnFrom != "" {
		t.Fatal("an old parent overrode an explicit assignment")
	}
}
