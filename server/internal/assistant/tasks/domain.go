// Package tasks owns the policy and state for planning and placing assistant tasks.
package tasks

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Dependencies are the Manager services that task policy reads or updates.
type Dependencies struct {
	BackendNodes    BackendWorkspaceNodes
	BackendStore    func() BackendWorkspaceStore
	BackendNaming   func() BackendWorkspacePlans
	Delivery        Delivery
	Herdr           HerdrWorkspaces
	Machines        Machines
	Placement       PlacementPolicy
	Workspaces      WorkspaceNode
	WorkspacePolicy WorkspacePolicy
	NewTodoID       func() string
	Logf            func(string, ...any)
	Owners          WorkspaceOwners
	Plans           func() PlanStore
	Now             func() time.Time
}

type Domain struct {
	backendNodes    BackendWorkspaceNodes
	backendStore    func() BackendWorkspaceStore
	backendNaming   func() BackendWorkspacePlans
	delivery        Delivery
	files           taskFileBook
	herdr           HerdrWorkspaces
	spaces          herdrWorkspaceBook
	machines        Machines
	placement       PlacementPolicy
	workspaces      WorkspaceNode
	workspacePolicy WorkspacePolicy
	newTodoID       func() string
	logf            func(string, ...any)
	owners          WorkspaceOwners
	plans           func() PlanStore
	now             func() time.Time

	startsMu sync.Mutex
	starts   map[string]*Start
	bindings map[string]bool

	workspaceAdmission sync.Mutex
	workspaceMu        sync.Mutex
	workspaceClaims    map[WorkspaceTarget]string
	dispatching        map[string]bool
	lastQueued         time.Time
}

func New(deps Dependencies) *Domain {
	return &Domain{
		backendNodes: deps.BackendNodes, backendStore: deps.BackendStore, backendNaming: deps.BackendNaming,
		delivery: deps.Delivery, files: taskFileBook{files: make(map[string][]File)},
		herdr: deps.Herdr, spaces: herdrWorkspaceBook{tried: make(map[string]time.Time)},
		machines: deps.Machines, placement: deps.Placement, workspaces: deps.Workspaces,
		owners: deps.Owners, plans: deps.Plans, now: deps.Now,
		workspacePolicy: deps.WorkspacePolicy, newTodoID: deps.NewTodoID, logf: deps.Logf,
		starts: make(map[string]*Start), bindings: make(map[string]bool),
		workspaceClaims: make(map[WorkspaceTarget]string), dispatching: make(map[string]bool),
	}
}

// Machines resolves names and aliases to the current device and canonical ID.
type Machines interface {
	Lookup(context.Context, string) (assistantwire.Device, bool)
	Canonical(string) string
}
