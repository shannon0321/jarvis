package tasks

import (
	"context"
	"errors"
	"testing"
)

type assignedTodo string

func (t assignedTodo) HistoricalEffects() (string, []string) { return "", nil }

func (t assignedTodo) AssignedTodo() string { return string(t) }

func TestTaskAssignmentFollowsAnUnambiguousStartedSlot(t *testing.T) {
	t.Parallel()
	old := &Plan[assignedTodo]{ID: "old", Conversation: "previous", State: "retired", Tasks: []assignedTodo{"task"}}
	current := &Plan[assignedTodo]{ID: "current", Conversation: "owner", State: PlanStarted, Tasks: []assignedTodo{"other", "task"}}
	assign := Assignment{Todo: "task", Plan: old.ID, Origin: old.Conversation, Supervisor: current.Conversation}
	load := func(context.Context, string) (*Plan[assignedTodo], error) { return old, nil }
	loads := 0
	history := func(context.Context) (*PlanHistory[assignedTodo], error) {
		h := newPlanHistory[assignedTodo](2)
		h.add(old, func() *Plan[assignedTodo] { loads++; return old })
		h.add(current, func() *Plan[assignedTodo] { loads++; return current })
		return h, nil
	}
	plan, slot, err := CurrentAssignment(t.Context(), assign, load, history)
	if err != nil || plan != current || slot != 1 {
		t.Fatalf("handoff resolved to plan %+v, slot %d, error %v", plan, slot, err)
	}

	old.State = PlanStarted
	if _, _, err := CurrentAssignment(t.Context(), assign, load, history); !errors.Is(err, ErrTaskNotInPlan) {
		t.Fatalf("ambiguous assignments returned %v", err)
	}

	old.State = "retired"
	current.Tasks = append(current.Tasks, "task")
	if _, _, err := CurrentAssignment(t.Context(), assign, load, history); !errors.Is(err, ErrTaskNotInPlan) {
		t.Fatalf("duplicate slots in one plan returned %v", err)
	}
	if loads != 1 {
		t.Fatalf("loaded %d plans, want only the unambiguous match", loads)
	}
	old.State = PlanStarted
	assign.Supervisor = old.Conversation
	plan, slot, err = CurrentAssignment(t.Context(), assign, load, func(context.Context) (*PlanHistory[assignedTodo], error) {
		t.Fatal("the direct binding queried task history")
		return nil, nil
	})
	if err != nil || plan != old || slot != 0 {
		t.Fatalf("direct binding resolved to plan %+v, slot %d, error %v", plan, slot, err)
	}
}
