// Package a2aproject reads the supervision control plane as A2A v1.0 (internal/a2awire), for the owner: each
// supervised to-do is a Task "todo:<id>" whose status follows its review, whose history is its agents' supervisor
// reports (report_to_supervisor) and whose artifacts are its criteria's evidence and its task_review verdicts. It
// only reads; the to-dos, their ledgers and their reports are the assistant's (assistant supervise.go, agent_control.go).
package a2aproject

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Store is what the projection reads (satisfied by *managerstore.Store).
type Store interface {
	ListTodos(ctx context.Context) ([]managerstore.TodoRow, error)
	ListTodoSupervision(ctx context.Context) ([]managerstore.TodoSupervisionRow, error)
	FeedByRef(ctx context.Context, ref string, kinds []string, limit int) ([]managerstore.FeedRow, error)
}

var _ Store = (*managerstore.Store)(nil)

// Clock is the projection's time: it decides whether a criterion's verification has expired.
type Clock interface{ Now() time.Time }

// Dependencies are the projection's collaborators. Store is read when used (nil, or a nil store: the projection is
// unavailable); a nil Clock is the wall clock and a nil Logf logs nothing.
type Dependencies struct {
	Store func() Store
	Clock Clock
	Logf  func(string, ...any)
}

// Domain is the read-only A2A projection of the supervised to-dos.
type Domain struct {
	store func() Store
	clock Clock
	logf  func(string, ...any)
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// New makes the projection.
func New(deps Dependencies) *Domain {
	d := &Domain{store: deps.Store, clock: deps.Clock, logf: deps.Logf}
	if d.clock == nil {
		d.clock = wallClock{}
	}
	if d.logf == nil {
		d.logf = func(string, ...any) {}
	}
	return d
}

// The page size of List: DefaultLimit when none is asked, at most MaxLimit.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// ErrUnavailable: the manager has no store to read.
var ErrUnavailable = errors.New("the supervision store is unavailable")

// ProjectedTask is one supervised to-do as A2A: its task, its title, and when the to-do or its supervision ledger
// last changed (the list's order, newest first).
type ProjectedTask struct {
	Task      a2awire.Task `json:"task"`
	Title     string       `json:"title"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// Page is the projections route's answer.
type Page struct {
	Tasks []ProjectedTask `json:"tasks"`
}

// List projects the limit (1 to MaxLimit; out of range is clamped) supervised to-dos that changed last, newest first:
// to-dos with a supervision ledger, each with its newest reports.
func (d *Domain) List(ctx context.Context, limit int) ([]ProjectedTask, error) {
	var st Store
	if d.store != nil {
		st = d.store()
	}
	if st == nil {
		return nil, ErrUnavailable
	}
	ledgers, err := st.ListTodoSupervision(ctx)
	if err != nil {
		return nil, err
	}
	todos, err := st.ListTodos(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]managerstore.TodoRow, len(todos))
	for _, t := range todos {
		byID[t.ID] = t
	}
	type pick struct {
		src     Source
		updated time.Time
	}
	picks := make([]pick, 0, len(ledgers))
	for _, l := range ledgers {
		if t, ok := byID[l.TodoID]; ok {
			picks = append(picks, pick{Source{Todo: t, Ledger: l}, later(t.UpdatedAt, l.UpdatedAt)})
		}
	}
	slices.SortFunc(picks, func(a, b pick) int {
		return cmp.Or(b.updated.Compare(a.updated), strings.Compare(b.src.Todo.ID, a.src.Todo.ID))
	})
	picks = picks[:min(len(picks), max(1, min(limit, MaxLimit)))]
	now := d.clock.Now()
	out := make([]ProjectedTask, 0, len(picks))
	for _, p := range picks {
		if p.src.Reports, err = st.FeedByRef(ctx, p.src.Todo.ID, []string{feedReport}, maxHistory); err != nil {
			return nil, err
		}
		out = append(out, ProjectedTask{Task: Project(p.src, now), Title: name(p.src.Todo.Title), UpdatedAt: p.updated.UTC()})
	}
	return out, nil
}
