package tasks

import (
	"context"
	"errors"
	"testing"
)

type assignedTodo string

func (t assignedTodo) AssignedTodo() string { return string(t) }

func TestTaskAssignmentFollowsAnUnambiguousStartedSlot(t *testing.T) {
	t.Parallel()
	old := &Plan[assignedTodo]{ID: "old", Conversation: "previous", State: "retired", Tasks: []assignedTodo{"task"}}
	current := &Plan[assignedTodo]{ID: "current", Conversation: "owner", State: PlanStarted, Tasks: []assignedTodo{"other", "task"}}
	assign := Assignment{Todo: "task", Plan: old.ID, Origin: old.Conversation, Supervisor: current.Conversation}
	load := func(context.Context, string) (*Plan[assignedTodo], error) { return old, nil }
	history := func(context.Context) ([]*Plan[assignedTodo], error) {
		return []*Plan[assignedTodo]{old, current}, nil
	}
	plan, slot, err := CurrentAssignment(t.Context(), assign, load, history)
	if err != nil || plan != current || slot != 1 {
		t.Fatalf("handoff resolved to plan %+v, slot %d, error %v", plan, slot, err)
	}

	old.State = PlanStarted
	if _, _, err := CurrentAssignment(t.Context(), assign, load, history); !errors.Is(err, ErrTaskNotInPlan) {
		t.Fatalf("ambiguous assignments returned %v", err)
	}

	assign.Supervisor = old.Conversation
	plan, slot, err = CurrentAssignment(t.Context(), assign, load, func(context.Context) ([]*Plan[assignedTodo], error) {
		t.Fatal("the direct binding queried task history")
		return nil, nil
	})
	if err != nil || plan != old || slot != 0 {
		t.Fatalf("direct binding resolved to plan %+v, slot %d, error %v", plan, slot, err)
	}
}
