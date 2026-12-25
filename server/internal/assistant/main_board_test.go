package assistant

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/continuity"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// mainBoardDevs is a fleet whose nodes put Main's board into their messages (nodeproto.MainBoard).
type mainBoardDevs struct{ *fleetDevs }

func (mainBoardDevs) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.MainBoard
}

// boardService is the assistant (Main conv1 on server) on a fleet that takes the board, with one open to-do of Main's
// and an Agent working on server that no to-do holds.
func boardService(t *testing.T) (*Service, *fleetDevs, Todo) {
	t.Helper()
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	fd := newFleetDevs()
	fd.add("server", "server")
	fd.setSessions("server", []proto.Session{{MachineID: "server", SessionID: "conv1", Assistant: true},
		{MachineID: "server", SessionID: "loose-agent", Status: proto.StatusWorking, State: proto.StateWorking, Title: "Sweep the logs"}})
	s.devs = mainBoardDevs{fd}
	todo, err := s.createTaskTodo(t.Context(), "Fix the retry queue", "Drain in order after a restart.", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return s, fd, todo
}

// mainBoardOf is what conversation conv1 on server is told with its next message, its receipts confirmed when ack.
func mainBoardOf(t *testing.T, s *Service, recovery string, ack bool) ContextResult {
	t.Helper()
	out := s.Context(t.Context(), ContextParams{MachineID: "server", SessionID: "conv1", RecoveryID: recovery})
	if ack && len(out.Receipts) > 0 {
		s.Context(t.Context(), ContextParams{MachineID: "server", SessionID: "conv1", Ack: out.Receipts})
	}
	return out
}

// Main's messages carry the board through the per-message context answer, read from the to-dos the manager holds:
// whole on the first, nothing once it is confirmed and nothing changed, the changed line when a to-do moved, whole
// again after a compaction; a message never carries the [Tasks Watch] line beside it, and a conversation that is not
// Main gets none.
func TestMainMessagesCarryTheBoardInsteadOfTheTasksWatch(t *testing.T) {
	s, _, todo := boardService(t)
	ctx := t.Context()
	first := mainBoardOf(t, s, "", true)
	if !strings.Contains(first.Board, `<persona-context kind="tasks-watch" rev="`) || !strings.Contains(first.Board, todo.ID+" next=") ||
		!strings.Contains(first.Board, "[Board] Open to-dos") {
		t.Fatalf("first message: %+v", first)
	}
	if got := mainBoardOf(t, s, "", true); got.Board != "" {
		t.Fatalf("nothing changed, yet: %s", got.Board)
	}
	now := time.Now()
	s.supervise.stalls.Observe(todo.ID, supervision.StallFacts{Now: now.Add(-17 * time.Minute), Supervised: true, SupervisorLive: true, Lost: supervision.StallWorkerOffline})
	moved := mainBoardOf(t, s, "", true)
	if !strings.Contains(moved.Board, "[Board changes since rev ") || !strings.Contains(moved.Board, `stalled="worker offline"`) {
		t.Fatalf("a stalled to-do: %s", moved.Board)
	}
	params, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: "conv1", Params: map[string]any{"text": "status?"}})
	if text, _ := params["text"].(string); err != nil || strings.Contains(text, "Tasks Watch") {
		t.Fatalf("a message with the board also carries the [Tasks Watch] line: %q (%v)", text, err)
	}
	if again := mainBoardOf(t, s, "checkpoint-1", true); !strings.Contains(again.Board, "[Board] Open to-dos") {
		t.Fatalf("after a compaction: %s", again.Board)
	}
	if other := s.Context(ctx, ContextParams{MachineID: "server", SessionID: "side"}); other.Board != "" {
		t.Fatalf("a side conversation got the board: %s", other.Board)
	}
	t.Logf("whole board with one open to-do: %d bytes; its changes: %d bytes", len(first.Board), len(moved.Board))
}

func TestMainBoardWaitsForTheNodeCapability(t *testing.T) {
	s, fd, todo := boardService(t)
	s.devs = fd // a node that cannot consume or acknowledge the board
	if got := mainBoardOf(t, s, "", true); got.Board != "" {
		t.Fatalf("an older node received the new board field: %+v", got)
	}
	if got := s.Context(t.Context(), ContextParams{MachineID: "server", SessionID: "conv1", RecoveryID: "checkpoint", RecoveryOnly: true}); strings.Contains(got.Recovery, "[Board]") {
		t.Fatalf("an older compaction hook received the board: %s", got.Recovery)
	}
	s.devs = mainBoardDevs{fd}
	if got := mainBoardOf(t, s, "", true); !strings.Contains(got.Board, todo.ID+" next=") || !strings.Contains(got.Board, "[Board] Open to-dos") {
		t.Fatalf("the same conversation did not receive its first whole board after the capability appeared: %+v", got)
	}
}

// On a runtime whose compaction hook delivers recovery before the next step (Claude Code's SessionStart), the whole
// board goes with it inside the recovery's budget, and the next message carries none.
func TestTheCompactionHookCarriesTheWholeBoard(t *testing.T) {
	s, _, todo := boardService(t)
	mainBoardOf(t, s, "", true)
	hook := s.Context(t.Context(), ContextParams{MachineID: "server", SessionID: "conv1", RecoveryID: "checkpoint", RecoveryOnly: true})
	if !strings.Contains(hook.Recovery, "Compaction recovery") || !strings.Contains(hook.Recovery, "[Board] Open to-dos") ||
		!strings.Contains(hook.Recovery, todo.ID+" next=") || len(hook.Recovery) > continuity.MainBytes {
		t.Fatalf("hook recovery (%d bytes):\n%s", len(hook.Recovery), hook.Recovery)
	}
	if next := mainBoardOf(t, s, "", true); next.Board != "" {
		t.Fatalf("the hook delivered the board, yet the next message carries it: %s", next.Board)
	}
}

// Compaction recovery restores what the rollover seed carries beside the to-dos: the open external decisions, the
// follow-ups still to run and the Agents no open to-do holds (from the fleet's rows, asking no node), after the to-dos.
func TestCompactRecoveryCarriesTheRolloverSeedsLedgers(t *testing.T) {
	s, fd, todo := boardService(t)
	ctx := t.Context()
	args, _ := json.Marshal(map[string]any{"question": "Ship the canary now?", "options": []string{"Ship", "Wait"}, "recommend": "1", "todo_id": todo.ID})
	if res, err := s.decisions.Tool(ctx, "decision_request", args); err != nil || res.IsError {
		t.Fatalf("decision_request: %+v %v", res, err)
	}
	if _, err := runJSON(t, s, "conv1", "schedule_followup", map[string]any{"title": "Canary check", "prompt": "Check the canary", "every": "30m"}); err != nil {
		t.Fatal(err)
	}
	asked := len(fd.callsTo("server", "sessions.list"))
	got := html.UnescapeString(s.Context(ctx, ContextParams{MachineID: "server", SessionID: "conv1", RecoveryID: "r1", RecoveryOnly: true}).Recovery)
	todoAt, decisionAt := strings.Index(got, "todo_get id="+todo.ID), strings.Index(got, "[state | decision/")
	for _, want := range []string{"Ship the canary now?", "[state | followup/", "Canary check", "[state | agent/server/loose-agent]", "Sweep the logs"} {
		if !strings.Contains(got, want) {
			t.Errorf("recovery lacks %q:\n%s", want, got)
		}
	}
	if todoAt < 0 || decisionAt < todoAt || strings.Contains(got, "agent/server/conv1") {
		t.Fatalf("the ledgers do not follow the to-dos, or Main counts as an Agent:\n%s", got)
	}
	if len(fd.callsTo("server", "sessions.list")) != asked {
		t.Fatal("recovery asked a node for its sessions")
	}
}

// The ledgers come after the to-dos within the recovery's 16 KiB, so they are the first to go when it runs short.
func TestRecoveryLedgersAreTrimmedBeforeTheToDos(t *testing.T) {
	data := prompts.CompactRecovery{Language: "en", ID: "checkpoint"}
	for i := range 60 {
		data.State = append(data.State, prompts.RecoveryTodoEntry(prompts.RecoveryTodo{ID: fmt.Sprintf("todo_%03d", i), Stage: "working",
			Title: strings.Repeat("A long task title ", 6), Notes: strings.Repeat("Background of the task. ", 12)}))
	}
	for i := range 16 {
		data.State = append(data.State, prompts.RecoveryEntry{Source: fmt.Sprintf("decision/dec_%02d", i), Text: "[pending] dec (queue): " + strings.Repeat("question ", 10)})
	}
	got := prompts.RenderBoundedCompactRecovery(data, continuity.MainBytes)
	if len(got) > continuity.MainBytes || !utf8.ValidString(got) {
		t.Fatalf("recovery of %d bytes", len(got))
	}
	last := -1
	for i := range 60 {
		if strings.Contains(got, fmt.Sprintf("todo_get id=todo_%03d", i)) {
			last = i
		}
	}
	if strings.Contains(got, "decision/dec_") && last != 59 {
		t.Fatalf("a ledger line was kept while to-do %d of 60 was the last one:\n%s", last, got)
	}
}

// The board as Main reads it: whole, then the changes since it.
func TestGoldenMainBoard(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 5, 0, 0, time.UTC)
	book := turnctx.New(func() time.Time { return at })
	rows := []turnctx.BoardRow{
		{ID: "todo_example_review", Title: "Review the export change", Phase: "ready", Actor: "main", Since: at.Add(-40 * time.Minute)},
		{ID: "todo_example_window", Title: "Pick the release window", Phase: "needs_you", Actor: "owner", Since: at.Add(-3 * time.Hour), Decision: "dec_example"},
		{ID: "todo_example_queue", Title: "Fix the retry queue", Phase: "working", Actor: "supervisor", Since: at.Add(-time.Hour),
			Check: at.Add(30 * time.Minute), Stalled: "worker offline", Err: "403_quota"},
		{ID: "todo_example_parent", Title: "Rework the export service", Phase: "working", Actor: "system", Since: at.Add(-2 * time.Hour),
			Steps: &assistantwire.TodoStepCount{Done: 1, Total: 4, Running: 2, Queued: 1}},
		{ID: "todo_example_vendor", Title: "Wait for the vendor's answer", Phase: "waiting", Actor: "external", Since: at.Add(-26 * time.Hour)},
	}
	whole, rev := book.BoardTurn("main", rows)
	book.BoardDelivered("main", []assistantwire.ViewErrorReceipt{{ItemID: turnctx.BoardReceipt, Digest: rev}})
	rows[0].Phase, rows = "working", rows[:4]
	changes, _ := book.BoardTurn("main", rows)
	golden(t, "main_board.whole", whole)
	golden(t, "main_board.changes", changes)
}
