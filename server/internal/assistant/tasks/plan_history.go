package tasks

import (
	"context"
	"iter"
	"slices"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type HistoryStore interface {
	TaskPlansMadeSince(context.Context, time.Time) ([]managerstore.TaskPlanRow, error)
}

type versionedPlans interface {
	PlanStoreID() uint64
	PlanVersion() uint64
}

type historyVersion struct {
	store, generation, local uint64
}

// HistoryCache shares one immutable index until the store or either write generation changes.
type HistoryCache[T AssignedTask] struct {
	local   atomic.Uint64
	history atomic.Pointer[PlanHistory[T]]
}

func (c *HistoryCache[T]) Invalidate() {
	c.local.Add(1)
}

func (c *HistoryCache[T]) Read(ctx context.Context, store HistoryStore) (*PlanHistory[T], error) {
	source, versioned := store.(versionedPlans)
	if !versioned {
		return readHistory[T](ctx, store)
	}
	version := func() historyVersion {
		return historyVersion{source.PlanStoreID(), source.PlanVersion(), c.local.Load()}
	}
	cached := c.history.Load()
	key := version()
	if cached != nil && cached.version == key {
		return cached, nil
	}

	history, err := readHistory[T](ctx, store)
	if err != nil {
		return nil, err
	}
	// Only replace the snapshot we read. A late read from another store must
	// not evict a newer publication even if its own version stayed unchanged.
	if key == version() && (cached == nil || key.store != cached.version.store || key.generation >= cached.version.generation) {
		history.version = key
		c.history.CompareAndSwap(cached, history)
	}
	return history, nil
}

type historyPlan[T AssignedTask] struct {
	id      string
	started bool
	load    func() *Plan[T]
}

type planSlot struct {
	plan, task int
}

// PlanHistory keeps exact execution slots separate from declarations, which also
// follow reuse targets and survive dismissal. Mutable plans never leave it by reference.
type PlanHistory[T AssignedTask] struct {
	version  historyVersion
	plans    []historyPlan[T]
	present  map[string]bool
	bindings map[string][]planSlot
	effects  map[string][]string
}

func newPlanHistory[T AssignedTask](size int) *PlanHistory[T] {
	return &PlanHistory[T]{
		plans: make([]historyPlan[T], 0, size), present: make(map[string]bool, size),
		bindings: make(map[string][]planSlot), effects: make(map[string][]string),
	}
}

func readHistory[T AssignedTask](ctx context.Context, store HistoryStore) (*PlanHistory[T], error) {
	rows, err := store.TaskPlansMadeSince(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	history := newPlanHistory[T](len(rows))
	for _, row := range rows {
		row.Tasks = slices.Clone(row.Tasks)
		load := func() *Plan[T] { return PlanFromRow[T](row) }
		history.add(load(), load)
	}
	return history, nil
}

func (h *PlanHistory[T]) add(plan *Plan[T], load func() *Plan[T]) {
	index := len(h.plans)
	h.plans = append(h.plans, historyPlan[T]{plan.ID, plan.State == PlanStarted, load})
	h.present[plan.ID] = true
	for i, task := range plan.Tasks {
		id := task.AssignedTodo()
		h.bindings[id] = append(h.bindings[id], planSlot{index, i})
		reuse, effects := task.HistoricalEffects()
		if len(effects) == 0 {
			continue
		}
		h.effects[id] = append(h.effects[id], effects...)
		if reuse != id {
			h.effects[reuse] = append(h.effects[reuse], effects...)
		}
	}
}

// Bindings yields every exact binding in history order, including dismissed plans.
func (h *PlanHistory[T]) Bindings(todo string) iter.Seq2[string, int] {
	return func(yield func(string, int) bool) {
		for _, slot := range h.bindings[todo] {
			if !yield(h.plans[slot.plan].id, slot.task) {
				return
			}
		}
	}
}

// Declarations returns caller-owned effects and whether the originating plan was observed.
func (h *PlanHistory[T]) Declarations(todo, plan string) ([]string, bool) {
	return slices.Clone(h.effects[todo]), plan == "" || h.present[plan]
}

// Plans yields independent plans in the store's order.
func (h *PlanHistory[T]) Plans(yield func(*Plan[T]) bool) {
	for _, plan := range h.plans {
		if !yield(plan.load()) {
			return
		}
	}
}
