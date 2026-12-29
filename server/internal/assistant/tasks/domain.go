// Package tasks owns the policy and state for planning and placing assistant tasks.
package tasks

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Dependencies are the Manager services that task policy reads or updates.
type Dependencies struct {
	SeatStore  func() SeatStore
	Delivery   Delivery
	Herdr      HerdrWorkspaces
	Machines   Machines
	Placement  PlacementPolicy
	Workspaces WorkspaceNode
	Logf       func(string, ...any)
	Plans      func() PlanStore
	Now        func() time.Time
}

type Domain struct {
	seatStore    func() SeatStore
	seatLaunches map[string]managerstore.TaskSeatLaunch
	delivery     Delivery
	files        taskFileBook
	herdr        HerdrWorkspaces
	spaces       herdrWorkspaceBook
	machines     Machines
	placement    PlacementPolicy
	workspaces   WorkspaceNode
	logf         func(string, ...any)
	plans        func() PlanStore
	now          func() time.Time

	startsMu sync.Mutex
	starts   map[string]*Start
	bindings map[string]bool
}

func New(deps Dependencies) *Domain {
	return &Domain{
		seatStore: deps.SeatStore, seatLaunches: make(map[string]managerstore.TaskSeatLaunch),
		delivery: deps.Delivery, files: taskFileBook{files: make(map[string][]File)},
		herdr: deps.Herdr, spaces: herdrWorkspaceBook{tried: make(map[string]time.Time)},
		machines: deps.Machines, placement: deps.Placement, workspaces: deps.Workspaces,
		plans: deps.Plans, now: deps.Now, logf: deps.Logf,
		starts: make(map[string]*Start), bindings: make(map[string]bool),
	}
}

// Machines resolves names and aliases to the current device and canonical ID.
type Machines interface {
	Lookup(context.Context, string) (assistantwire.Device, bool)
}
