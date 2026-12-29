package managerstore

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestPreparedTaskBindingRetainsOneIntentAndRejectsAnOldEpoch(t *testing.T) {
	db, ctx := open(t), t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := "prepare-root"
	if err := db.CreateTodo(ctx, TodoRow{ID: id, Title: "Inspect", Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	ledger := TodoSupervisionRow{TodoID: id, Supervisor: "main", Revision: 4, UpdatedAt: now}
	if err := db.PutTodoSupervision(ctx, ledger); err != nil {
		t.Fatal(err)
	}
	binding := assistantwire.SessionBinding{LaunchID: "launch", LogicalID: "logical", TodoID: id,
		Role: "supervisor", Machine: "local", PreparedAt: now, State: assistantwire.SessionPrepared, Epoch: 3,
		Intent: assistantwire.FirstIntent{ID: "first", Text: "Inspect the result"},
		Spec:   assistantwire.ModelSpec{Driver: "agy", ModelID: "gemini-4-neon-xhigh", Effort: "xhigh", Revision: 1}}
	if err := db.PrepareTaskSession(ctx, binding); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("stale preparation error = %v", err)
	}
	binding.Epoch = ledger.Revision
	for i := 0; i < 2; i++ {
		if err := db.PrepareTaskSession(ctx, binding); err != nil {
			t.Fatalf("idempotent preparation: %v", err)
		}
	}
	conflicting := binding
	conflicting.Intent.Text = "A different first instruction"
	if err := db.PrepareTaskSession(ctx, conflicting); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("the same launch reused a different intent: %v", err)
	}
	pending, err := db.PendingTaskSessions(ctx, 10)
	if err != nil || len(pending) != 1 || pending[0].Intent.Text != binding.Intent.Text || pending[0].Spec.Effort != "xhigh" {
		t.Fatalf("prepared binding readback: %+v, %v", pending, err)
	}
	binding.NativeID, binding.State, binding.Reachable = "native", assistantwire.SessionReady, "mcp"
	if err := db.UpdateTaskSession(ctx, binding, assistantwire.SessionPrepared); err != nil {
		t.Fatal(err)
	}
	ledger.Revision++
	if err := db.PutTodoSupervision(ctx, ledger); err != nil {
		t.Fatal(err)
	}
	binding.State = assistantwire.SessionAccepted
	if err := db.UpdateTaskSession(ctx, binding, assistantwire.SessionReady); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("a superseded Ready could commit a delivery: %v", err)
	}
	binding.State = assistantwire.SessionClosed
	if err := db.UpdateTaskSession(ctx, binding, assistantwire.SessionReady); err != nil {
		t.Fatal(err)
	}
}

func TestPendingTaskBindingRetainsLegacyAttachmentText(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC()
	const id, launch = "old-task", "old-launch"
	if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: "Inspect", Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// The removed instruction channel must not drop the user's stored attachments.
	_, err := d.Exec(ctx, `INSERT INTO supervision_session_bindings (launch_id, todo_id, binding)
		VALUES ($1, $2, $3)`, launch, id, string(`{"launch_id":"old-launch","todo_id":"old-task","state":"prepared","intent":{"id":"first-input-old-launch","text":"Inspect the build","policy":"Old report form","attachments":"Attached: build log"}}`))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.PendingTaskSessions(ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].LaunchID != launch ||
		rows[0].Intent.ID != "first-input-"+launch || rows[0].Intent.Text != "Inspect the build\n\nAttached: build log" {
		t.Fatalf("legacy first intent: %+v, %v", rows, err)
	}
}

func TestTaskSeatCanPrepareToolsForTheExactFinishedGeneration(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC()
	const task, next = "finished-task", "reserved-replacement"
	if err := d.CreateTodo(ctx, TodoRow{ID: task, Title: "Inspect", Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	closed, ok, err := d.CloseTodo(ctx, task, Close{By: DoneByReview, Reason: "accepted"}, now.Add(time.Second))
	if err != nil || !ok {
		t.Fatalf("close task: %v, %v", ok, err)
	}
	binding := assistantwire.SessionBinding{LaunchID: next, LogicalID: next, TodoID: task, Role: "leader",
		Machine: "local", PreparedAt: now, State: assistantwire.SessionPrepared,
		Intent: assistantwire.FirstIntent{ID: "first", Text: "Check the revised result"}}
	if err := d.PrepareTaskSession(WithTaskSeatClosure(ctx, now), binding); !errors.Is(err, ErrTodoCompleted) {
		t.Fatalf("stale acceptance prepared replacement: %v", err)
	}
	if err := d.PrepareTaskSession(WithTaskSeatClosure(ctx, *closed.DoneAt), binding); err != nil {
		t.Fatal(err)
	}
	if granted, err := d.HasPreparedSupervisor(ctx, "local", next); err != nil || granted {
		t.Fatalf("an unreserved closed task granted tool discovery: %v, %v", granted, err)
	}
	reservation := TaskSeatLaunch{Agent: TodoAgentRow{TodoID: task, MachineID: "local", SessionID: next},
		ClosedAt: closed.DoneAt, CanSettleAt: now.Add(time.Minute)}
	if err := d.BeginTaskSeatLaunch(ctx, reservation); err != nil {
		t.Fatal(err)
	}
	if granted, err := d.HasPreparedSupervisor(ctx, "local", next); err != nil || !granted {
		t.Fatalf("reserved supervisor cannot discover its initial tools: %v, %v", granted, err)
	}
	binding.State = assistantwire.SessionReady
	if err := d.UpdateTaskSession(ctx, binding, assistantwire.SessionPrepared); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("closed generation admitted business input before reopening: %v", err)
	}
}

// A workspace scan can link a task's new Agent before its launch answers. The seat's own write takes that link over,
// releases the Agent it replaces with it, and never takes an Agent another to-do has.
func TestReplaceTodoAgentTakesOverItsWorkspaceLink(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"task", "other"} {
		if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: id, Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	link := func(todo, session, source string, at time.Time) {
		t.Helper()
		if _, err := d.LinkTodoAgentWithSource(ctx, todo, "box", session, session, "/code", "codex", "", source, "", at); err != nil {
			t.Fatal(err)
		}
	}
	link("task", "old", "manual", now)
	if err := d.SetTodoAgentAssignment(ctx, "task", "box", "old", json.RawMessage(`{"title":"API"}`), now); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := d.AutoLinkUnlinkedTodoAgent(ctx, "task", "box", "next", "next", "/code", "codex", "", "space", "box/blue", now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("workspace link: %t, %v", ok, err)
	}
	link("other", "busy", "manual", now)
	previous := []TodoAgentRow{{MachineID: "box", SessionID: "old", LinkedAt: now}}
	at := now.Add(2 * time.Second)
	if err := d.ReplaceTodoAgent(ctx, TodoAgentRow{TodoID: "task", MachineID: "box", SessionID: "busy", Source: "manual", LinkedAt: at}, previous, false); !errors.Is(err, ErrTodoAgentAssigned) {
		t.Fatalf("took an Agent of another to-do: %v", err)
	}
	if err := d.ReplaceTodoAgent(ctx, TodoAgentRow{TodoID: "task", MachineID: "box", SessionID: "next", Source: "manual", LinkedAt: at}, previous, false); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceTodoAgent(ctx, TodoAgentRow{TodoID: "task", MachineID: "box", SessionID: "next", Source: "manual", LinkedAt: at.Add(time.Second)}, previous, false); !errors.Is(err, ErrTodoChanged) {
		t.Fatalf("released the same generation twice: %v", err)
	}
	// A finished to-do holds nobody: its Agent takes the seat and leaves that one's link.
	if _, closed, err := d.CloseTodo(ctx, "other", Close{By: DoneByReview}, at); err != nil || !closed {
		t.Fatalf("close: %v %v", closed, err)
	}
	if err := d.CreateTodo(ctx, TodoRow{ID: "later", Title: "later", Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	link("later", "resting", "manual", now)
	if err := d.ReplaceTodoAgent(ctx, TodoAgentRow{TodoID: "later", MachineID: "box", SessionID: "busy", Source: "manual", LinkedAt: at},
		[]TodoAgentRow{{MachineID: "box", SessionID: "resting", LinkedAt: now}}, false); err != nil {
		t.Fatalf("an Agent whose last to-do is done: %v", err)
	}
	rows, err := d.ListAllTodoAgents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		switch row.SessionID {
		case "busy", "resting":
			if held := row.TodoID == "later" && row.SessionID == "busy"; held != (row.ReleasedAt == nil) {
				t.Errorf("link of a finished or replaced Agent = %+v", row)
			}
		case "old":
			if row.ReleasedAt == nil || !row.ReleasedAt.Equal(at) || row.DismissedAt != nil {
				t.Errorf("replaced link = %+v", row)
			}
		case "next":
			if row.ReleasedAt != nil || row.Source != "manual" || row.Via != "" || !row.LinkedAt.Equal(at) || string(row.Assignment) != `{"title":"API"}` {
				t.Errorf("seat link = %+v", row)
			}
		}
	}
}

func TestTaskSeatLaunchesListsOnlyOpenReservations(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC()
	for _, id := range []string{"a", "b"} {
		if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: id, Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	prepared := assistantwire.SessionBinding{LaunchID: "launch-a", LogicalID: "launch-a", TodoID: "a", Role: "leader", Machine: "box",
		PreparedAt: now, State: assistantwire.SessionPrepared, Intent: assistantwire.FirstIntent{ID: "first", Text: "Check"}}
	if err := d.PrepareTaskSession(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	want := TaskSeatLaunch{Agent: TodoAgentRow{TodoID: "a", MachineID: "box", SessionID: "native-a", Source: "leader"}, LaunchID: "launch-a",
		PlanID: "plan", PlanIndex: 1, Causal: CausalLineage{RootID: "demo", DispatchGen: 1, Trust: "external_untrusted"}, CanSettleAt: now}
	for _, launch := range []TaskSeatLaunch{want, {Agent: TodoAgentRow{TodoID: "b", MachineID: "box", SessionID: "native-b"}, CanSettleAt: now}} {
		if err := d.BeginTaskSeatLaunch(ctx, launch); err != nil {
			t.Fatal(err)
		}
	}
	launches, err := d.TaskSeatLaunches(ctx)
	if err != nil || len(launches) != 2 {
		t.Fatalf("open launches = %+v, %v", launches, err)
	}
	if got := launches[0]; got.Agent.SessionID != "native-a" || got.LaunchID != want.LaunchID || got.PlanID != want.PlanID || got.PlanIndex != 1 || got.Causal != want.Causal {
		t.Fatalf("a launch lost part of its identity: %+v", got)
	}
	if err := d.EndTaskSeatLaunch(ctx, launches[1]); err != nil {
		t.Fatal(err)
	}
	if launches, err = d.TaskSeatLaunches(ctx); err != nil || len(launches) != 1 || launches[0].Agent.TodoID != "a" {
		t.Fatalf("after one ended = %+v, %v", launches, err)
	}
}
