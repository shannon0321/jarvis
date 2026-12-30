package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func (d *Domain) checkContext(ctx context.Context, r roomstore.Room, me, task string) error {
	if !d.TasksReady(r, me) {
		return Fail(w.CodeRoomTasksUnavailable, nil)
	}
	if task != "" {
		book, err := d.taskBook(ctx, r, me, task)
		if err != nil {
			return err
		}
		if book.tasks[task] == nil {
			return taskConflict(nil)
		}
	}
	return nil
}

func roomAddresses(r roomstore.Room, me, text string) addresses {
	people := make([]w.RoomPerson, 0, len(r.People))
	for _, p := range r.People {
		people = append(people, personOf(p))
	}
	return addressesIn(taskURLs.ReplaceAllString(text, " "), me, true, people)
}

// taskMove derives the recipient from the public request. Side identities,
// snapshots and delivery receipts never come from tool arguments.
func (d *Domain) taskMove(ctx context.Context, r roomstore.Room, me string, line roomstore.Line, text, answers string, in w.RoomTaskInput) (Said, error) {
	a := w.RoomTaskAction{Op: in.Op, RoomTaskID: in.RoomTaskID, Text: text, Answers: answers, Links: in.Links,
		IfRev: in.IfRev, IfUpdatedSeq: in.IfUpdatedSeq, Title: in.Title, Goal: in.Goal, Acceptance: in.Acceptance, HumanReply: in.HumanReply, StepID: in.StepID}
	if a.Op == w.RoomTaskCreate && a.RoomTaskID == "" {
		a.RoomTaskID = line.ID
	}
	switch a.Op {
	case w.RoomTaskCreate, w.RoomTaskHandoff, w.RoomTaskWaitHuman:
		to := roomAddresses(r, me, text)
		switch {
		case a.Op == w.RoomTaskCreate && len(to.calls) == 0:
		case strings.TrimSpace(to.plain) == "":
			return Said{}, badRequest(errors.New("a task request needs an action"))
		case a.Op == w.RoomTaskWaitHuman && len(to.humans) == 1 && len(to.calls) == 0:
			a.To = &w.RoomTaskActor{Side: to.humans[0], Kind: w.RoomActorHuman}
		case a.Op != w.RoomTaskWaitHuman && len(to.calls) == 1:
			a.To = assistantActor(to.calls[0].Side)
		default:
			return Said{}, badRequest(errors.New("a task request needs one recipient"))
		}
	}
	line.Kind = w.RoomKindRoomTask
	line.Body, _ = json.Marshal(a)
	if !a.Known() || len(line.Body) > bodyBytes || !ValidRoomTaskAction(a, d.deps.Guard) {
		return Said{}, badRequest(errors.New("invalid public task action"))
	}
	b, err := d.taskBook(ctx, r, me, a.RoomTaskID)
	if err != nil {
		return Said{}, err
	}
	line.Seq = b.through + 1
	if !b.apply(line, a) {
		return Said{}, taskConflict(b.tasks[a.RoomTaskID])
	}
	line.Seq = 0
	out, err := d.utter(ctx, r, me, line)
	if err != nil {
		return Said{}, err
	}
	verdict, err := d.TaskVerdict(ctx, r.ID, line.ID)
	verdict.Away, verdict.Repeated, verdict.Cursor = out.Away, out.Repeated, out.Cursor
	return verdict, err
}

// TaskVerdict reconciles a local proposal by its original line ID. A number
// beyond a gap proves neither acceptance nor conflict.
func (d *Domain) TaskVerdict(ctx context.Context, room, id string) (Said, error) {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return Said{}, err
	}
	l, ok, err := d.store().Line(ctx, id)
	if err != nil {
		return Said{}, err
	}
	if !ok || l.Room != room || l.Side != me || l.Kind != w.RoomKindRoomTask {
		return Said{}, Fail(w.CodeRoomUnknown, nil)
	}
	var a w.RoomTaskAction
	if err = json.Unmarshal(l.Body, &a); err != nil {
		return Said{}, err
	}
	book, err := d.taskBook(ctx, r, me, a.RoomTaskID)
	if err != nil {
		return Said{}, err
	}
	out := Said{Line: id}
	t := book.tasks[a.RoomTaskID]
	if t != nil {
		out.Task = &t.RoomTaskSummary
	}
	if l.Seq == 0 || l.Seq > book.through {
		if a.Op == w.RoomTaskCreate {
			out.Task = &w.RoomTaskSummary{RoomTaskID: id, CreatorSide: me, Steps: []w.RoomTaskStepView{}}
		}
		return out, nil
	}
	out.Seq = l.Seq
	if t == nil || !slices.ContainsFunc(t.history, func(v roomstore.Line) bool { return v.ID == id }) {
		return out, taskConflict(t)
	}
	if a.To != nil && a.To.Kind == w.RoomActorAssistant && t.Rev == l.Seq {
		out.Wakes, _, _, _ = callOf(l)
	}
	return out, nil
}

// planTask allows a local plan to reserve work against its own pending
// create. The public projection never includes unnumbered work.
func planTask(b taskBook, me, task string, pending roomstore.Line) (w.RoomTaskSummary, error) {
	if pending.ID == task && pending.Side == me && pending.Seq == 0 && pending.Kind == w.RoomKindRoomTask {
		var a w.RoomTaskAction
		if json.Unmarshal(pending.Body, &a) == nil && a.Op == w.RoomTaskCreate {
			b.apply(pending, a)
		}
	}
	t := b.tasks[task]
	if t == nil || !t.live() || !b.active[me] {
		return w.RoomTaskSummary{}, taskConflict(t)
	}
	return t.RoomTaskSummary, nil
}

func (d *Domain) taskForPlan(ctx context.Context, r roomstore.Room, me, task string) (w.RoomTaskSummary, error) {
	if !d.TasksReady(r, me) {
		return w.RoomTaskSummary{}, Fail(w.CodeRoomTasksUnavailable, nil)
	}
	book, err := d.taskBook(ctx, r, me, task)
	if err != nil {
		return w.RoomTaskSummary{}, err
	}
	var pending roomstore.Line
	if book.tasks[task] == nil {
		pending, _, err = d.store().Line(ctx, task)
		if err != nil {
			return w.RoomTaskSummary{}, err
		}
		if pending.Room != r.ID {
			return w.RoomTaskSummary{}, taskConflict(nil)
		}
	}
	return planTask(book, me, task, pending)
}

func (d *Domain) TaskForPlan(ctx context.Context, room, task string) (w.RoomTaskSummary, error) {
	r, me, err := d.openRoom(ctx, room)
	if err != nil {
		return w.RoomTaskSummary{}, err
	}
	return d.taskForPlan(ctx, r, me, task)
}

func (d *Domain) BindTasks(ctx context.Context, room, task string, todos []string) error {
	r, me, err := d.openRoom(ctx, room)
	if err != nil {
		return err
	}
	current, err := d.taskForPlan(ctx, r, me, task)
	if err != nil {
		return err
	}
	keys := make([]roomstore.Binding, 0, len(todos))
	for _, todo := range todos {
		if todo == "" {
			return badRequest(errors.New("missing to-do id"))
		}
		id, err := d.newID(cardPrefix)
		if err != nil {
			return err
		}
		keys = append(keys, roomstore.Binding{Todo: todo, Step: id})
	}
	err = d.store().BindSteps(ctx, room, task, r.Rev, keys)
	if errors.Is(err, roomstore.ErrBinding) {
		return &Failure{Code: w.CodeRoomTaskConflict, Task: &current}
	}
	return err
}
