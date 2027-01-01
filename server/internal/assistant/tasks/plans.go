package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

type PlanStore interface {
	CreateTaskPlanWithTodos(context.Context, managerstore.TaskPlanRow, managerstore.TaskPlanTree) error
	TaskPlan(context.Context, string) (*managerstore.TaskPlanRow, error)
	TaskPlans(context.Context, string) ([]managerstore.TaskPlanRow, error)
	UpdateTaskPlan(context.Context, string, string, string, json.RawMessage, time.Time) (bool, error)
}

type PlanTaskEditor interface {
	EditStartedPlanTask(context.Context, string, int, func(json.RawMessage) (json.RawMessage, error)) (*managerstore.TaskPlanRow, error)
}

var ErrPlanNotFound = errors.New("plan not found")

func (d *Domain) SavePlan(ctx context.Context, row managerstore.TaskPlanRow, tree managerstore.TaskPlanTree) error {
	return d.plans().CreateTaskPlanWithTodos(ctx, row, tree)
}

func (d *Domain) LoadPlan(ctx context.Context, id string) (*managerstore.TaskPlanRow, error) {
	row, err := d.plans().TaskPlan(ctx, id)
	if errors.Is(err, managerstore.ErrTaskPlanNotFound) || (err == nil && row == nil) {
		return nil, ErrPlanNotFound
	}
	return row, err
}

func (d *Domain) ConversationPlans(ctx context.Context, conversation string) ([]managerstore.TaskPlanRow, error) {
	return d.plans().TaskPlans(ctx, conversation)
}

// MovePlan changes the plan only when its persisted state matches from.
func (d *Domain) MovePlan(ctx context.Context, row managerstore.TaskPlanRow, from string) (bool, error) {
	return d.plans().UpdateTaskPlan(ctx, row.ID, from, row.State, row.Tasks, row.UpdatedAt)
}

// EditPlanTask preserves the store's atomic per-task edit when the store supports it.
func (d *Domain) EditPlanTask(ctx context.Context, id string, index int, edit func(json.RawMessage) (json.RawMessage, error)) (*managerstore.TaskPlanRow, bool, error) {
	editor, ok := d.plans().(PlanTaskEditor)
	if !ok {
		return nil, false, nil
	}
	row, err := editor.EditStartedPlanTask(ctx, id, index, edit)
	if errors.Is(err, managerstore.ErrTaskPlanNotFound) {
		err = ErrPlanNotFound
	}
	return row, true, err
}

func AppendPlanProblem(problems []error, index int, err error) []error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			problems = AppendPlanProblem(problems, index, child)
		}
	} else if err != nil {
		problems = append(problems, fmt.Errorf("task %d: %w", index+1, err))
	}
	return problems
}

// derivedRole is the shape of a derived role's id (assistant/sessioncap).
var derivedRole = lazyre.New(`^[a-z][a-z0-9_-]{1,31}$`)

// WorkerRole reads a task's role: the built-in worker, omitted or named, or one of the owner's derived roles beside it,
// which the manager checks against the planner's authority before anything starts.
func WorkerRole(role string) (worker, derived string, err error) {
	switch {
	case role == "" || role == "worker":
		return "worker", "", nil
	case derivedRole.MatchString(role) && !slices.Contains([]string{"main", "assistant", "scheduled", "supervisor", "guest", "leader"}, role):
		return "worker", role, nil
	}
	return role, "", fmt.Errorf("role %q is invalid: omit role, use %q, or name a role of tool_policy", role, "worker")
}

// MemoryPlans provides the storeless plan ledger. The Manager guards accesses
// with the same lock it uses to compose plan edits and feed reads.
type MemoryPlans[T AssignedTask] map[string]*Plan[T]

func (m MemoryPlans[T]) Save(plan *Plan[T]) {
	m[plan.ID] = plan.snapshot()
}

func (m MemoryPlans[T]) Load(id string) (*Plan[T], error) {
	plan := m[id]
	if plan == nil {
		return nil, ErrPlanNotFound
	}
	return plan.snapshot(), nil
}

func (m MemoryPlans[T]) Move(plan *Plan[T], from string) bool {
	current := m[plan.ID]
	if current == nil || current.State != from {
		return false
	}
	m.Save(plan)
	return true
}

func (m MemoryPlans[T]) InConversation(conversation string) []*Plan[T] {
	var plans []*Plan[T]
	for _, plan := range m {
		if plan.Conversation == conversation {
			plans = append(plans, plan.snapshot())
		}
	}
	return plans
}

func (m MemoryPlans[T]) All() []*Plan[T] {
	plans := make([]*Plan[T], 0, len(m))
	for _, plan := range m {
		plans = append(plans, plan.snapshot())
	}
	return plans
}

func (m MemoryPlans[T]) ExecutionHistory() *PlanHistory[T] {
	history := newPlanHistory[T](len(m))
	for _, plan := range m {
		if plan.State == PlanStarted || plan.State == "dismissed" {
			history.add(plan, plan.snapshot)
		}
	}
	return history
}

type taskCloner[T any] interface {
	CloneTask() T
}

func (p *Plan[T]) snapshot() *Plan[T] {
	cp := *p
	if p.Tasks != nil {
		cp.Tasks = append([]T(nil), p.Tasks...)
		for i := range cp.Tasks {
			if c, ok := any(cp.Tasks[i]).(taskCloner[T]); ok {
				cp.Tasks[i] = c.CloneTask()
			}
		}
	}
	return &cp
}

type HistoryReader[T AssignedTask] func(context.Context) (*PlanHistory[T], error)

// PlanHistoryOnce caches one history read for the duration of a sweep, including a read failure.
func PlanHistoryOnce[T AssignedTask](read HistoryReader[T]) HistoryReader[T] {
	var once sync.Once
	var plans *PlanHistory[T]
	var err error
	return func(ctx context.Context) (*PlanHistory[T], error) {
		once.Do(func() { plans, err = read(ctx) })
		return plans, err
	}
}

// PatchStartedTask applies one change to a valid slot. The caller persists it with a state fence.
func (p *Plan[T]) PatchStartedTask(index int, edit func(*T)) bool {
	if p.State != PlanStarted || index < 0 || index >= len(p.Tasks) {
		return false
	}
	edit(&p.Tasks[index])
	return true
}
