package rooms

import (
	"encoding/json"
	"slices"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// taskBook is rebuilt from a contiguous host prefix. Presence, local clocks,
// display names and current link capabilities never decide a past move.
type taskBook struct {
	host     string
	through  int64
	gap      bool
	active   map[string]bool
	tasks    map[string]*roomTask
	rejected map[string]roomstore.Line
}

type roomTask struct {
	w.RoomTaskSummary
	requester string
	replies   map[string]bool
	history   []roomstore.Line
	latest    map[string]proposal
}

type proposal struct {
	seq     int64
	applied bool
}

func foldTasks(r roomstore.Room, lines []roomstore.Line) taskBook {
	b := taskBook{host: r.Host, active: make(map[string]bool), tasks: make(map[string]*roomTask), rejected: make(map[string]roomstore.Line)}
	for _, p := range r.People {
		b.active[p.Side] = true
	}
	for _, l := range lines {
		if l.Room != r.ID {
			continue
		}
		if l.Seq <= 0 && l.Kind != w.RoomKindRoomTask {
			continue
		}
		switch l.Kind {
		case w.RoomKindEvent:
			e := eventBody(l)
			if l.Side == r.Host && r.Name != "" && e.What == w.RoomLeft && b.active[e.Side] && e.Side != r.Host {
				delete(b.active, e.Side)
				for _, t := range b.tasks {
					t.depart(l, e.Side)
				}
			}
		case w.RoomKindSaid:
			body := saidBody(l)
			t := b.tasks[body.RoomTaskID]
			if t != nil && t.live() && b.active[l.Side] {
				if !l.Assistant && t.State == w.RoomTaskWaitingHuman && t.NextActor.Side == l.Side {
					t.replies[l.ID] = true
				}
				t.record(l)
			}
		case w.RoomKindRoomTask:
			// Older installations retained unknown kinds as opaque objects.
			// Apply the ingress contract before trusting a historical action.
			raw, ok := theirBody(w.RoomLine{ID: l.ID, Kind: l.Kind, Assistant: l.Assistant, Body: l.Body})
			var a w.RoomTaskAction
			if !ok || json.Unmarshal(raw, &a) != nil {
				continue
			}
			l.Body = raw
			applied := l.Seq > 0 && b.apply(l, a)
			if a.Op == w.RoomTaskCreate && !applied && l.Seq > 0 {
				b.rejected[l.ID] = l
			}
			if t := b.tasks[a.RoomTaskID]; t != nil {
				t.latest[l.Side] = proposal{seq: l.Seq, applied: applied}
			}
		}
	}
	if r.Closed != nil {
		for _, t := range b.tasks {
			t.ReadOnly = true
		}
	}
	return b
}

func (t *roomTask) live() bool { return !t.ReadOnly && t.NextActor != nil }

func (t *roomTask) record(l roomstore.Line) {
	t.UpdatedSeq = l.Seq
	t.history = append(t.history, l)
}

func assistantActor(side string) *w.RoomTaskActor {
	return &w.RoomTaskActor{Side: side, Kind: w.RoomActorAssistant}
}

func (t *roomTask) depart(l roomstore.Line, side string) {
	if !t.live() || side != t.CreatorSide && side != t.NextActor.Side && side != t.requester {
		return
	}
	t.State, t.NextActor, t.NextAction = w.RoomTaskBlocked, assistantActor(t.CreatorSide), ""
	t.requester, t.Rev = "", l.Seq
	t.record(l)
}

func (t *roomTask) step(side, id string) int {
	return slices.IndexFunc(t.Steps, func(s w.RoomTaskStepView) bool { return s.Side == side && s.StepID == id })
}

// apply consumes a shape-checked action. A losing proposal is still numbered
// but contributes neither an event nor a change of revision.
func (b taskBook) apply(l roomstore.Line, a w.RoomTaskAction) bool {
	if !l.Assistant || !b.active[l.Side] {
		return false
	}
	t := b.tasks[a.RoomTaskID]
	if !a.Known() {
		if t != nil && t.live() {
			t.ReadOnly = true
		}
		return false
	}
	if a.To != nil && (!b.active[a.To.Side] || a.To.Kind == w.RoomActorAssistant && a.To.Side == l.Side) {
		return false
	}
	if a.Op == w.RoomTaskCreate {
		if t != nil || a.RoomTaskID != l.ID {
			return false
		}
		t = &roomTask{latest: make(map[string]proposal), RoomTaskSummary: w.RoomTaskSummary{
			RoomTaskID: l.ID, CreatorSide: l.Side, Title: a.Title, Goal: a.Goal, Acceptance: a.Acceptance,
			State: w.RoomTaskOpen, NextActor: assistantActor(l.Side), Steps: []w.RoomTaskStepView{},
		}}
		b.tasks[l.ID] = t
	} else if t == nil || !t.live() {
		return false
	}

	switch a.Op {
	case w.RoomTaskUpdate:
		if a.StepID != "" && t.step(l.Side, a.StepID) < 0 {
			return false
		}
	case w.RoomTaskStepOp:
		s := w.RoomTaskStepView{RoomTaskStep: *a.Step, Side: l.Side, UpdatedSeq: l.Seq}
		i := t.step(l.Side, s.StepID)
		if i < 0 {
			t.Steps = append(t.Steps, s)
		} else {
			old := t.Steps[i]
			if s.Version <= old.Version || old.State == w.RoomStepWithdrawn {
				return false
			}
			t.Steps[i] = s
		}
	default:
		if a.IfRev != t.Rev || !t.control(l.Side, a, b.host, !b.active[t.CreatorSide]) {
			return false
		}
		t.Rev = l.Seq
		if t.NextActor != nil {
			t.NextAction = a.Text
		} else {
			t.NextAction, t.Result = "", a.Text
		}
	}
	t.record(l)
	return true
}

func (t *roomTask) control(side string, a w.RoomTaskAction, host string, creatorLeft bool) bool {
	holder := t.NextActor.Side == side && t.NextActor.Kind == w.RoomActorAssistant
	switch a.Op {
	case w.RoomTaskCreate:
		if a.To != nil {
			t.State, t.NextActor = w.RoomTaskWaitingPeer, a.To
		}
	case w.RoomTaskJoin:
		if t.State == w.RoomTaskWaitingHuman {
			if t.requester != side || !t.replies[a.HumanReply] {
				return false
			}
		} else if !holder || a.HumanReply != "" || t.State == w.RoomTaskInProgress {
			return false
		}
		t.State, t.NextActor, t.requester, t.replies = w.RoomTaskInProgress, assistantActor(side), "", nil
	case w.RoomTaskHandoff:
		if !holder {
			return false
		}
		t.State, t.NextActor = w.RoomTaskWaitingPeer, a.To
	case w.RoomTaskWaitHuman:
		if !holder || t.State != w.RoomTaskInProgress {
			return false
		}
		t.State, t.NextActor, t.requester, t.replies = w.RoomTaskWaitingHuman, a.To, side, make(map[string]bool)
	case w.RoomTaskBlock:
		if !holder || t.State != w.RoomTaskInProgress && t.State != w.RoomTaskWaitingPeer {
			return false
		}
		t.State = w.RoomTaskBlocked
	case w.RoomTaskDone:
		if !holder || side != t.CreatorSide || t.State != w.RoomTaskInProgress || a.IfUpdatedSeq != t.UpdatedSeq {
			return false
		}
		for _, s := range t.Steps {
			if s.State != w.RoomCardDone {
				return false
			}
		}
		t.State, t.NextActor = w.RoomTaskDone, nil
	case w.RoomTaskCancel:
		if side != t.CreatorSide && !(creatorLeft && side == host && t.State == w.RoomTaskBlocked) {
			return false
		}
		t.State, t.NextActor = w.RoomTaskCancelled, nil
	}
	return true
}
