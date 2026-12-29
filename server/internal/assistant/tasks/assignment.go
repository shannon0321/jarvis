package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const PlanStarted = "started"

// AssignedTask exposes the durable to-do binding of a plan slot.
type AssignedTask interface {
	AssignedTodo() string
}

// Plan is the task plan persisted by the Manager and shown on the conversation feed.
type Plan[T AssignedTask] struct {
	Space        string    `json:"space,omitempty"`
	ID           string    `json:"id"`
	Conversation string    `json:"conversation"`
	Tasks        []T       `json:"tasks"`
	State        string    `json:"state"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// PlanFromRow decodes the stored task list, including plans written before the current Manager version.
func PlanFromRow[T AssignedTask](row managerstore.TaskPlanRow) *Plan[T] {
	p := &Plan[T]{ID: row.ID, Conversation: row.Conversation, State: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
	_ = json.Unmarshal(row.Tasks, &p.Tasks)
	return p
}

var ErrTaskNotInPlan = i18n.Err("assistant-tasks.not_in_plan")

type Assignment struct {
	Todo, Plan, Origin, Supervisor string
}

// CurrentAssignment uses the direct binding while its conversation still owns it.
// A retired binding or conversation handoff requires exactly one started slot in the full history.
func CurrentAssignment[T AssignedTask](ctx context.Context, assignment Assignment,
	load func(context.Context, string) (*Plan[T], error),
	history func(context.Context) ([]*Plan[T], error),
) (*Plan[T], int, error) {
	if assignment.Plan != "" {
		plan, err := load(ctx, assignment.Plan)
		if err != nil && !errors.Is(err, ErrPlanNotFound) {
			return nil, 0, err
		}
		if err == nil {
			index := slices.IndexFunc(plan.Tasks, func(task T) bool { return task.AssignedTodo() == assignment.Todo })
			if index >= 0 && plan.Conversation == assignment.Origin &&
				(assignment.Supervisor == "" || assignment.Supervisor == plan.Conversation) {
				return plan, index, nil
			}
		}
	}
	plans, err := history(ctx)
	if err != nil {
		return nil, 0, err
	}
	var found *Plan[T]
	foundAt := -1
	for _, candidate := range plans {
		if candidate.State != PlanStarted {
			continue
		}
		for index, task := range candidate.Tasks {
			if task.AssignedTodo() != assignment.Todo {
				continue
			}
			if found != nil {
				return nil, 0, ErrTaskNotInPlan
			}
			found, foundAt = candidate, index
		}
	}
	if found == nil {
		return nil, 0, ErrTaskNotInPlan
	}
	return found, foundAt, nil
}
