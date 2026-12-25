package tasks

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/keylock"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// HerdrWorkspaces provides the persisted workspace records, task membership, and node inventory.
type HerdrWorkspaces interface {
	Load(context.Context) (map[string]HerdrWorkspace, error)
	Save(context.Context, map[string]HerdrWorkspace) error
	Canonical(string) string
	Reachability(context.Context) map[string]bool
	Done(string) bool
	Agents(string) []HerdrWorkspaceAgent
	Sessions(context.Context, string) ([]proto.Session, error)
	Close(ctx context.Context, machine, task, workspace string) (bool, error)
}

type HerdrWorkspace struct {
	Machine string `json:"machine"`
	ID      string `json:"workspace_id,omitempty"`
	Label   string `json:"label"`
}

type HerdrWorkspaceAgent struct {
	Machine, Session string
}

type herdrWorkspaceBook struct {
	mu     sync.Mutex
	loaded bool
	spaces map[string]HerdrWorkspace
	locks  keylock.Map[string] // by root
	tried  map[string]time.Time
}

func (d *Domain) loadHerdrWorkspacesLocked(ctx context.Context) bool {
	b := &d.spaces
	if b.loaded {
		return true
	}
	spaces, err := d.herdr.Load(ctx)
	if err != nil {
		d.logf("task workspaces: load: %v", err)
		return false
	}
	if spaces == nil {
		spaces = map[string]HerdrWorkspace{}
	}
	b.spaces, b.loaded = spaces, true
	return true
}

func (d *Domain) HerdrWorkspace(ctx context.Context, root string) (HerdrWorkspace, bool) {
	d.spaces.mu.Lock()
	defer d.spaces.mu.Unlock()
	if root == "" || !d.loadHerdrWorkspacesLocked(ctx) {
		return HerdrWorkspace{}, false
	}
	space, ok := d.spaces.spaces[root]
	return space, ok
}

func (d *Domain) RecordHerdrWorkspace(ctx context.Context, root string, space HerdrWorkspace) error {
	d.spaces.mu.Lock()
	defer d.spaces.mu.Unlock()
	if root == "" || !d.loadHerdrWorkspacesLocked(ctx) {
		return nil
	}
	if current, ok := d.spaces.spaces[root]; ok && current == space {
		return nil
	}
	next := maps.Clone(d.spaces.spaces)
	next[root] = space
	if err := d.herdr.Save(ctx, next); err != nil {
		return err
	}
	d.spaces.spaces = next
	return nil
}

func (d *Domain) LockHerdrWorkspace(root string) func() {
	if root == "" {
		return func() {}
	}
	return d.spaces.locks.Lock(root)
}

// PrepareHerdrStart selects the task workspace and pins it through dispatch and start reconciliation.
func (d *Domain) PrepareHerdrStart(ctx context.Context, root, machine, title string, leader bool) (HerdrWorkspace, func(), error) {
	unlock := d.LockHerdrWorkspace(root)
	space, ok := d.HerdrWorkspace(ctx, root)
	machine = d.herdr.Canonical(machine)
	if ok && d.herdr.Canonical(space.Machine) == machine {
		return space, unlock, nil
	}
	if !leader {
		unlock()
		return HerdrWorkspace{}, nil, nil
	}
	space = HerdrWorkspace{Machine: machine, Label: textfmt.Clip(textfmt.OneLine(textfmt.FirstNonEmpty(strings.TrimSpace(title), root)), 60)}
	if err := d.RecordHerdrWorkspace(ctx, root, space); err != nil {
		unlock()
		return HerdrWorkspace{}, nil, err
	}
	return space, unlock, nil
}

func (d *Domain) herdrWorkspaceTried(root string) time.Time {
	d.spaces.mu.Lock()
	defer d.spaces.mu.Unlock()
	return d.spaces.tried[root]
}

// HerdrWorkspaceBusy requires every Agent under the top-level task, and anything else live in that workspace, to be gone
// or confirmed stopped. Every agent's own machine must have answered a session list; a missing machine is never
// proof of retirement. LastStop distinguishes a stale idle row from a genuinely resumed Agent with newer activity.
func HerdrWorkspaceBusy(workspace string, members []HerdrWorkspaceAgent, lists map[string][]proto.Session, seen idlereap.Sightings[[2]string]) bool {
	rows := map[[2]string]proto.Session{}
	for machine, sessions := range lists {
		for _, row := range sessions {
			rows[[2]string{machine, row.SessionID}] = row
		}
	}
	retired := map[[2]string]bool{}
	busy := false
	for _, agent := range members {
		key := [2]string{agent.Machine, agent.Session}
		if _, listed := lists[key[0]]; !listed {
			busy = true
			continue
		}
		row, ok := rows[key]
		if !ok || row.PaneID == "" || row.Status == proto.StatusOffline {
			retired[key] = true
			continue
		}
		watched := seen[key]
		if watched.Stopped && !watched.LastStop.IsZero() && !row.UpdatedAt.After(watched.LastStop) {
			retired[key] = true
			continue
		}
		busy = true
	}
	if busy {
		return true
	}
	for key, row := range rows {
		if row.WorkspaceID == workspace && row.PaneID != "" && row.Status != proto.StatusOffline && !retired[key] {
			return true
		}
	}
	return false
}

// CloseHerdrWorkspaces runs in the same pass that retires done tasks' Agents, so accepted and cancelled tasks share
// the same gate. A closed record keeps its label for later rework but has no ID and is idempotent on later passes.
func (d *Domain) CloseHerdrWorkspaces(ctx context.Context, now time.Time, seen idlereap.Sightings[[2]string], retry time.Duration) {
	d.spaces.mu.Lock()
	if !d.loadHerdrWorkspacesLocked(ctx) {
		d.spaces.mu.Unlock()
		return
	}
	spaces := maps.Clone(d.spaces.spaces)
	d.spaces.mu.Unlock()
	reachable := d.herdr.Reachability(ctx)
	lists := map[string][]proto.Session{}
nextTask:
	for root, recorded := range spaces {
		if recorded.ID == "" || !reachable[d.herdr.Canonical(recorded.Machine)] || now.Sub(d.herdrWorkspaceTried(root)) < retry {
			continue
		}
		unlock := d.LockHerdrWorkspace(root)
		done := d.herdr.Done(root)
		space, ok := d.HerdrWorkspace(ctx, root)
		if !done || !ok || space.ID == "" || space.ID != recorded.ID {
			unlock()
			continue
		}
		machine := d.herdr.Canonical(space.Machine)
		machines := map[string]bool{machine: true}
		for _, member := range d.herdr.Agents(root) {
			machines[member.Machine] = true
		}
		for machineID := range machines {
			if !reachable[machineID] {
				unlock()
				continue nextTask
			}
			if _, loaded := lists[machineID]; loaded {
				continue
			}
			got, err := d.herdr.Sessions(ctx, machineID)
			if err != nil {
				unlock()
				continue nextTask
			}
			lists[machineID] = got
		}
		if HerdrWorkspaceBusy(space.ID, d.herdr.Agents(root), lists, seen) {
			unlock()
			continue
		}
		d.closeHerdrWorkspace(ctx, root, space, now)
		unlock()
	}
}

func (d *Domain) closeHerdrWorkspace(ctx context.Context, root string, space HerdrWorkspace, now time.Time) {
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	closed, err := d.herdr.Close(callCtx, space.Machine, root, space.ID)
	cancel()
	var rpcErr *rpc.Error
	switch {
	case err == nil:
		if closed {
			d.logf("task %s: closed its workspace %s/%s", root, space.Machine, space.ID)
		}
	case errors.As(err, &rpcErr) && rpcErr.Code == "not_task_workspace":
		d.logf("task %s: workspace %s/%s left open: %v", root, space.Machine, space.ID, err)
	default:
		d.logf("task %s: close workspace %s/%s: %v", root, space.Machine, space.ID, err)
		d.spaces.mu.Lock()
		d.spaces.tried[root] = now
		d.spaces.mu.Unlock()
		return
	}
	d.spaces.mu.Lock()
	delete(d.spaces.tried, root)
	d.spaces.mu.Unlock()
	space.ID = ""
	if err := d.RecordHerdrWorkspace(ctx, root, space); err != nil {
		d.logf("task %s: record closed workspace: %v", root, err)
	}
}
