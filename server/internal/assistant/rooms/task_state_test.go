package rooms_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func openShared(t *testing.T, s *roomstest.Side, room, text string) rooms.Said {
	t.Helper()
	out, err := s.Domain.Send(t.Context(), rooms.Say{Room: room, Text: text, Task: &w.RoomTaskInput{Op: "create", Title: "Check", Goal: "Verify rollout", Acceptance: "All green"}})
	if err != nil || out.Task == nil || out.Task.RoomTaskID != out.Line {
		t.Fatalf("create: %+v %v", out, err)
	}
	return out
}

func snapshot(t *testing.T, s *roomstest.Side, room, id string) w.RoomTaskSummary {
	t.Helper()
	out, err := s.Domain.TaskDetail(t.Context(), room, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return out.Task
}

func move(t *testing.T, s *roomstest.Side, room string, task w.RoomTaskSummary, op, text string) rooms.Said {
	t.Helper()
	a := &w.RoomTaskInput{RoomTaskID: task.RoomTaskID, Op: op, IfRev: task.Rev}
	if op == "done" {
		a.IfUpdatedSeq = task.UpdatedSeq
	}
	out, err := s.Domain.Send(t.Context(), rooms.Say{Room: room, Text: text, Task: a})
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out
}

func TestSharedRoomStaleProposalsLoseInHostOrder(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	created := openShared(t, a, room, "@Kira check")
	if created.Task.State != "waiting_peer" || len(created.Wakes) != 1 {
		t.Fatalf("handoff %+v", created)
	}
	n.Sync()
	// Two local senders race on the same holder and revision while offline.
	var sent [2]rooms.Said
	var errs [2]error
	var wg sync.WaitGroup
	for i := range sent {
		wg.Go(func() {
			sent[i], errs[i] = b.Domain.Send(ctx, rooms.Say{Room: room, Text: "@Friday review", Task: &w.RoomTaskInput{Op: "handoff", RoomTaskID: created.Line, IfRev: created.Seq}})
		})
	}
	wg.Wait()
	for i, v := range sent {
		if errs[i] != nil || v.Seq != 0 || len(v.Wakes) > 0 {
			t.Fatalf("pending %+v %v", v, errs[i])
		}
	}
	n.Sync()
	applied, conflicts := 0, 0
	for _, v := range sent {
		result, err := b.Domain.TaskVerdict(ctx, room, v.Line)
		var f *rooms.Failure
		switch {
		case err == nil && result.Seq == 3 && len(result.Wakes) == 1:
			applied++
		case errors.As(err, &f) && f.Code == w.CodeRoomTaskConflict && f.Task != nil && f.Task.Rev == 3:
			conflicts++
		default:
			t.Fatalf("proposal: %+v %v", result, err)
		}
	}
	if applied != 1 || conflicts != 1 {
		t.Fatalf("applied=%d lost=%d", applied, conflicts)
	}
	id := created.Line
	if task := b.Lines(room)[1].RoomTask; task.SyncStatus != "failed" || task.DeliveryError != w.CodeRoomTaskConflict {
		t.Fatalf("no conflict %+v", task)
	}
	current := snapshot(t, a, room, id)
	join := move(t, a, room, current, "join", "Verify")
	putTask(t, b, room, w.RoomTaskAction{Op: "update", RoomTaskID: id, Text: "More evidence"})
	n.Sync()
	if _, err := a.Domain.Send(ctx, rooms.Say{Room: room, Text: "Passed", Task: &w.RoomTaskInput{Op: "done", RoomTaskID: id, IfRev: join.Seq, IfUpdatedSeq: join.Seq}}); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatalf("accepted unseen progress: %v", err)
	}
	result := move(t, a, room, snapshot(t, a, room, id), "done", "Passed all checks")
	if result.Task.NextActor != nil || result.Task.State != "done" || result.Task.Result != "Passed all checks" {
		t.Fatalf("done: %+v", result)
	}
	putTask(t, b, room, w.RoomTaskAction{Op: "block", RoomTaskID: id, IfRev: result.Seq, Text: "Late"})
	n.Sync()
	a.Start()
	b.Start()
	before, err := a.Domain.TaskDetail(ctx, room, id, 0)
	after, otherErr := b.Domain.TaskDetail(ctx, room, id, 0)
	if err != nil || otherErr != nil || !reflect.DeepEqual(before.Task, after.Task) || !reflect.DeepEqual(*result.Task, before.Task) || len(after.History) != 5 || len(before.History) != 5 {
		t.Fatalf("restart mismatch: %+v %+v %v %v", before, after, err, otherErr)
	}
	if _, err = a.Domain.Send(ctx, rooms.Say{Room: room, Text: "Pending", Task: &w.RoomTaskInput{Op: "update", RoomTaskID: id}}); rooms.CodeOf(err) != w.CodeRoomTasksUnavailable {
		t.Fatalf("restart gate: %v", err)
	}
}

func TestSharedRoomHumanResumeAndClose(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	create := openShared(t, a, room, "Start")
	join := move(t, a, room, *create.Task, "join", "Checking")
	wait := move(t, a, room, *join.Task, "wait_human", "@Bob choose a day")
	n.Sync()
	if wait.Task.State != "waiting_human" || wait.Task.NextActor.Kind != "human" {
		t.Fatal(wait.Task)
	}
	reply := func(s *roomstest.Side) string {
		id := roomstest.ID("line_")
		path := "/api/v1/rooms/" + room + "/lines"
		if status, _, raw := s.Route("POST", path, w.RoomSay{ID: id, RoomTaskID: create.Line, Text: "Monday"}); status != 200 {
			t.Fatalf("%d %s", status, raw)
		}
		if status, _, raw := s.Route("POST", path+"/"+id, w.RoomLineDo{Do: "send"}); status != 200 {
			t.Fatalf("%d %s", status, raw)
		}
		n.Sync()
		return id
	}
	resume := func(s *roomstest.Side, id string) error {
		_, err := s.Domain.Send(ctx, rooms.Say{Room: room, Text: "Resuming", Task: &w.RoomTaskInput{Op: "join", RoomTaskID: create.Line, IfRev: wait.Seq, HumanReply: id}})
		return err
	}
	if err := resume(a, reply(a)); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatalf("wrong person: %v", err)
	}
	right := reply(b)
	if err := resume(b, right); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatalf("wrong requester: %v", err)
	}
	if err := resume(a, right); err != nil {
		t.Fatal(err)
	}
	latest := snapshot(t, a, room, create.Line)
	if latest.State != "in_progress" || latest.NextActor.Side != latest.CreatorSide {
		t.Fatal(latest)
	}
	a.Leave(room)
	frozen := snapshot(t, a, room, create.Line)
	if !frozen.ReadOnly || frozen.UpdatedSeq != latest.UpdatedSeq {
		t.Fatalf("closed: %+v", frozen)
	}
	if _, err := a.Domain.Send(ctx, rooms.Say{Room: room, Text: "Late", Task: &w.RoomTaskInput{Op: "update", RoomTaskID: create.Line}}); rooms.CodeOf(err) != w.CodeRoomClosed {
		t.Fatal(err)
	}
}

func TestSharedRoomStepsWaitCoalesceAndWithdraw(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	id := openShared(t, b, room, "Plan").Line
	const todo = "private-work"
	bind := func() error { return b.Domain.BindTasks(ctx, room, id, []string{todo}) }
	if err := bind(); err != nil {
		t.Fatal(err)
	}
	card := func(state string) {
		t.Helper()
		if err := b.Domain.Task(ctx, rooms.Card{Room: room, Todo: todo, Title: "Public check", State: state, Call: "private-call"}); err != nil {
			t.Fatal(err)
		}
	}
	card("working")
	card("working")
	pending, err := b.Store.Unsent(ctx, room, row(t, b, room).Me, 10)
	if err != nil || len(pending) != 1 || pending[0].ID != id {
		t.Fatalf("steps crossed before confirmation: %+v %v", pending, err)
	}
	n.Sync()
	// The first confirmed step admits the pending plan. Its join is a
	// control move, distinct from either version of the step.
	page, err := a.Domain.TaskDetail(ctx, room, id, 0)
	if err != nil || !page.Complete || len(page.History) != 3 || page.History[0].ID != id ||
		page.Task.State != w.RoomTaskInProgress || page.Task.Rev != 4 || page.Task.UpdatedSeq != 4 {
		t.Fatalf("admission: %+v %v", page, err)
	}
	var first, join w.RoomTaskAction
	if json.Unmarshal(page.History[1].Body, &first) != nil || first.Op != w.RoomTaskStepOp || first.Step == nil ||
		first.Step.Version != 1 || first.Step.State != "working" || json.Unmarshal(page.History[2].Body, &join) != nil ||
		join.Op != w.RoomTaskJoin || join.IfRev != 2 {
		t.Fatalf("expected one step followed by its join: %+v", page.History)
	}
	if err := bind(); err != nil {
		t.Fatal(err)
	}
	card("blocked")
	n.Sync()
	task := snapshot(t, a, room, id)
	if len(task.Steps) != 1 || task.Steps[0].Version != 2 || task.Steps[0].State != "blocked" || task.Rev != page.Task.Rev || task.UpdatedSeq != 5 {
		t.Fatalf("coalescing: %+v", task)
	}
	if own, peer := b.Lines(room)[1].RoomTask.Steps[0], a.Lines(room)[1].RoomTask.Steps[0]; own.LocalTodoID != todo || peer.LocalTodoID != "" || own.StepID != peer.StepID {
		t.Fatalf("binding: %+v %+v", own, peer)
	}
	if snapshot(t, b, room, id).Steps[0].LocalTodoID != "" {
		t.Fatal("private owner field in tool projection")
	}
	card("gone")
	card("done")
	n.Sync()
	late := task.Steps[0].RoomTaskStep
	late.State = "done"
	putTask(t, b, room, w.RoomTaskAction{Op: "step", RoomTaskID: id, Step: &late})
	n.Sync()
	if got := snapshot(t, a, room, id); got.UpdatedSeq != 6 || got.Rev != task.Rev || got.Steps[0].State != "withdrawn" || got.Steps[0].Version != 3 {
		t.Fatalf("late snapshot: %+v", got)
	}
	if steps, err := b.Store.LocalSteps(ctx, room); err != nil || len(steps) != 0 {
		t.Fatal(steps, err)
	}
	if cards, err := b.Store.Cards(ctx, room); err != nil || len(cards) > 0 {
		t.Fatal(cards, err)
	}
	if strings.Contains(strings.Join(n.Wire, " "), "private-") {
		t.Fatal("local pointer on wire")
	}
	if found, err := a.Domain.PeerMessagesAfter(ctx, room, 1); err != nil || found.After(1, "") {
		t.Fatal(found, err)
	}
}

func TestSharedRoomConfirmedDepartureAndHostCancel(t *testing.T) {
	p := five(t)
	id := openShared(t, p.bob, p.group, "@Otto confirm").Line
	p.n.Sync()
	p.carol.Leave(p.group)
	p.n.Sync()
	task := snapshot(t, p.alice, p.group, id)
	if task.State != "blocked" || task.NextActor.Side != task.CreatorSide {
		t.Fatal(task)
	}
	move(t, p.bob, p.group, task, "join", "Take it back")
	p.n.Sync()
	p.bob.Leave(p.group)
	p.n.Sync()
	blocked := snapshot(t, p.alice, p.group, id)
	if blocked.State != "blocked" || blocked.Rev <= task.Rev {
		t.Fatal(blocked)
	}
	end := move(t, p.alice, p.group, blocked, "cancel", "Creator left")
	p.n.Sync()
	if end.Task.State != "cancelled" || !reflect.DeepEqual(snapshot(t, p.eve, p.group, id), *end.Task) {
		t.Fatal(end.Task)
	}
}

func TestSharedRoomSuppressesForgedControlsAndFutureOperations(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	id := openShared(t, a, room, "Check").Line
	n.Sync()
	putTask(t, b, room, w.RoomTaskAction{Op: "cancel", RoomTaskID: id, IfRev: 2, Text: "Forged"})
	putTask(t, b, room, w.RoomTaskAction{Op: "handoff", RoomTaskID: id, IfRev: 2, Text: "@Friday check", To: &w.RoomTaskActor{Side: row(t, a, room).Me, Kind: "assistant"}})
	putTask(t, b, room, w.RoomTaskAction{Op: "update", RoomTaskID: id, StepID: roomstest.ID("card_"), Text: "Not mine"})
	n.Sync()
	if got := snapshot(t, a, room, id); got.Rev != 2 || got.UpdatedSeq != 2 || got.State != "open" {
		t.Fatal(got)
	}
	other := n.Connect(a, n.Side("Carol", "Otto"))
	if _, err := a.Domain.Send(ctx, rooms.Say{Room: other, Text: "Cross", Task: &w.RoomTaskInput{Op: "join", RoomTaskID: id, IfRev: 2}}); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatal(err)
	}
	putTask(t, b, room, w.RoomTaskAction{Op: "future", RoomTaskID: id, Text: "Unknown"})
	n.Sync()
	if got := snapshot(t, a, room, id); !got.ReadOnly || got.Rev != 2 {
		t.Fatal(got)
	}
	if len(a.Lines(room)) != 2 {
		t.Fatal("rejected action on chat page")
	}
}
