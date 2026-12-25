package assistant

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestNativeSidecarAncestryAloneDoesNotLinkATodo(t *testing.T) {
	s, f := newQuietService(t)
	todo := startTaskLeader(t, s, f)
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).Agents[0].Source = "manual"
	todoEdit.Close()
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Agent: "codex", Launcher: "codex",
		Cwd: "/code/app", Status: proto.StatusWorking})
	s.autoLinkTodos("box", []proto.Session{{SessionID: "sidecar", Agent: "codex", IsSubagent: true,
		ParentSessionID: "s1", RootSessionID: "s1", Cwd: "/code/app"}})
	if len(onlyTodo(s).Agents) != 1 {
		t.Fatal("display ancestry silently became task membership")
	}
	s.autoLinkTodos("box", []proto.Session{{SessionID: "tracked", Agent: "codex",
		SpawnFrom: todo.ID + "@box/s1", Cwd: "/code/app"}})
	if a := onlyTodo(s).Agents; len(a) != 2 || a[1].Source != "spawned" || a[1].Via != "box/s1" {
		t.Fatalf("explicit spawned marker was not attributed: %+v", a)
	}
}
