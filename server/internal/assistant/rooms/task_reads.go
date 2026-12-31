package rooms

import (
	"cmp"
	"context"
	"errors"
	"slices"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func (d *Domain) taskBook(ctx context.Context, r roomstore.Room, me, task string) (taskBook, error) {
	through, err := d.have(ctx, r, me)
	if err != nil {
		return taskBook{}, err
	}
	lines, err := d.store().TaskLog(ctx, r.ID, task, through)
	if err != nil {
		return taskBook{}, err
	}
	b := foldTasks(r, lines)
	b.through = through
	if r.Host != me {
		last, err := d.store().Last(ctx, r.ID)
		if err != nil {
			return taskBook{}, err
		}
		b.gap = through < last
	}
	return b, nil
}

func (b taskBook) activeCount() int {
	n := 0
	for _, t := range b.tasks {
		if t.NextActor != nil {
			n++
		}
	}
	return n
}

// TaskList returns the same ordered projection for the owner and room_read.
func (d *Domain) TaskList(ctx context.Context, room, filter string, before int64) (w.RoomTaskList, error) {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return w.RoomTaskList{}, err
	}
	b, err := d.taskBook(ctx, r, me, "")
	if err != nil {
		return w.RoomTaskList{}, err
	}
	return b.list(filter, before)
}

func (b taskBook) list(filter string, before int64) (w.RoomTaskList, error) {
	out := w.RoomTaskList{Tasks: []w.RoomTaskSummary{}}
	if before < 0 || filter != "" && filter != "active" && filter != "waiting" && filter != "recent" {
		return out, badRequest(errors.New("invalid room task filter or cursor"))
	}
	out.AsOfSeq = b.through
	for _, t := range b.tasks {
		if before > 0 && t.UpdatedSeq >= before || (filter == "recent") != (t.NextActor == nil) {
			continue
		}
		if filter == "waiting" && t.State != w.RoomTaskWaitingHuman && t.State != w.RoomTaskWaitingPeer && t.State != w.RoomTaskBlocked {
			continue
		}
		out.Tasks = append(out.Tasks, t.RoomTaskSummary)
	}
	slices.SortFunc(out.Tasks, func(a, b w.RoomTaskSummary) int {
		return cmp.Or(cmp.Compare(b.UpdatedSeq, a.UpdatedSeq), cmp.Compare(a.RoomTaskID, b.RoomTaskID))
	})
	// A departure may change several tasks at one sequence. Keep them
	// together so an exclusive cursor never loses a sibling.
	n := pageLines
	for n < len(out.Tasks) && out.Tasks[n].UpdatedSeq == out.Tasks[n-1].UpdatedSeq {
		n++
	}
	if n < len(out.Tasks) {
		out.Tasks = out.Tasks[:n]
		out.Next, out.More = out.Tasks[n-1].UpdatedSeq, true
	}
	out.Complete = !out.More && !b.gap
	return out, nil
}

func (d *Domain) TaskDetail(ctx context.Context, room, task string, after int64) (w.RoomTaskDetail, error) {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return w.RoomTaskDetail{}, err
	}
	b, err := d.taskBook(ctx, r, me, task)
	if err != nil {
		return w.RoomTaskDetail{}, err
	}
	return b.detail(task, after)
}

func (b taskBook) detail(task string, after int64) (w.RoomTaskDetail, error) {
	out := w.RoomTaskDetail{History: []w.RoomLine{}}
	if after < 0 {
		return out, badRequest(errors.New("invalid room task cursor"))
	}
	t := b.tasks[task]
	if t == nil {
		return out, Fail(w.CodeRoomUnknown, errors.New("no such room task"))
	}
	out.AsOfSeq, out.Task = b.through, t.RoomTaskSummary
	for _, l := range t.history {
		if l.Seq <= after {
			continue
		}
		if len(out.History) == pageLines {
			out.Next, out.More = out.History[pageLines-1].Seq, true
			break
		}
		out.History = append(out.History, w.RoomLine{ID: l.ID, Seq: l.Seq, Side: l.Side, Assistant: l.Assistant, At: l.At, Kind: l.Kind, ReplyTo: l.ReplyTo, Body: visibleBody(l)})
	}
	out.Complete = !out.More && !b.gap
	return out, nil
}

func taskConflict(t *roomTask) error {
	e := &Failure{Code: w.CodeRoomTaskConflict}
	if t != nil {
		e.Task = &t.RoomTaskSummary
	}
	return e
}

// failedCreate is a local delivery receipt. It never becomes a shared
// task, an anchor or a timeline entry.
func failedCreate(l roomstore.Line) error {
	return &Failure{Code: w.CodeRoomTaskConflict, Task: &w.RoomTaskSummary{
		RoomTaskID: l.ID, CreatorSide: l.Side, SyncStatus: "failed", DeliveryError: w.CodeRoomTaskConflict,
		ReadOnly: true, Steps: []w.RoomTaskStepView{},
	}}
}
