package assistant

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A worker a plan starts outside a terminal tab (Claude Code or Codex the node runs itself) has no tab to name it: its
// task's title does from its start, never "Claude Code" or its folder's name, until the user or Persona's naming names
// it otherwise. One in a herdr tab keeps the tab's name.
func TestPlanWorkerWithoutATabIsNamedAfterItsTask(t *testing.T) {
	s, f := defaultsHub(t)
	ctx := context.Background()
	task := defaultsTask()
	_, sid, err := s.startTaskAgent(ctx, &task, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []proto.Session{
		{SessionID: sid, Title: "Claude Code", Cwd: task.Cwd, Agent: "claude"},
		{SessionID: sid, Title: "app", Cwd: task.Cwd, Agent: "codex"},
		{SessionID: sid, Title: "fix the build", Cwd: task.Cwd, Agent: "claude", TitleSource: proto.TitleSourcePrompt},
	} {
		if got := s.agentDisplayName("box", row); got != task.Title {
			t.Fatalf("%q is shown as %q, want the task's title %q", row.Title, got, task.Title)
		}
	}
	if got := s.agentDisplayName("box", proto.Session{SessionID: sid, Title: "Renamed", TitleManual: true}); got != "" {
		t.Fatalf("a session the user named is shown as %q", got)
	}
	f.startReply = func(_ map[string]any, sess *proto.Session) {
		sess.SlotID, sess.SlotName, sess.SpaceKind = "t1", "fix-build", "herdr"
	}
	_, tabbed, err := s.startTaskAgent(ctx, &task, true)
	if err != nil {
		t.Fatal(err)
	}
	if r := agentNameRecordOf(s, "box", tabbed); r.InitialTitle != "" {
		t.Fatalf("a worker in a herdr tab took the initial title %q", r.InitialTitle)
	}
}
