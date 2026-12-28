package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Main's board names a failed run's cause as a short code, and a to-do leaves it with the review that closes it.
func TestTheBoardShowsAFailuresShortCodeAndDropsAToDoItsReviewClosed(t *testing.T) {
	s, fd, it := boardService(t)
	ctx := t.Context()
	if err := s.linkTodoAgentWithSource(ctx, it.ID, "server", "w-1", it.Title, "", "claude", "", todo.SourceWorker, ""); err != nil {
		t.Fatal(err)
	}
	fd.setSessions("server", []proto.Session{{MachineID: "server", SessionID: "conv1", Assistant: true},
		{MachineID: "server", SessionID: "w-1", Status: proto.StatusIdle, TurnError: "API Error: 400 this model is restricted"}})
	board := mainBoardOf(t, s, "", true)
	if !strings.Contains(board.Board, it.ID+" ") || !strings.Contains(board.Board, "err=400_restricted") {
		t.Fatalf("board: %s", board.Board)
	}
	// A helper its worker started failed, and the worker goes on: that is no failure of the task. Nor is standing still one.
	if err := s.linkTodoAgentWithSource(ctx, it.ID, "server", "h-1", "Review", "", "claude", "", "spawned", ""); err != nil {
		t.Fatal(err)
	}
	fd.setSessions("server", []proto.Session{{MachineID: "server", SessionID: "conv1", Assistant: true},
		{MachineID: "server", SessionID: "w-1", Status: proto.StatusWorking, State: proto.StateWorking},
		{MachineID: "server", SessionID: "h-1", Status: proto.StatusOffline, TurnError: "API Error: 400 this model is restricted"}})
	s.supervise.stalls.Observe(it.ID, supervision.StallFacts{Now: time.Now(), Supervised: true, SupervisorLive: true, Lost: supervision.StallWorkerOffline})
	if board = mainBoardOf(t, s, "", true); !strings.Contains(board.Board, `stalled="worker offline"`) || strings.Contains(board.Board, "err=") {
		t.Fatalf("board: %s", board.Board)
	}
	if ok, err := s.closeTodo(ctx, it.ID, reviewClose(true, "Checked"), nil); err != nil || !ok {
		t.Fatalf("close: %v %v", ok, err)
	}
	for _, r := range s.mainBoardRows(ctx) {
		if r.ID == it.ID {
			t.Fatalf("a to-do its review closed is still on the board: %+v", r)
		}
	}
}
