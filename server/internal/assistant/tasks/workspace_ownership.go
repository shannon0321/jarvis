package tasks

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type WorkspaceOwner struct {
	ID, Title string
}

type WorkspaceTarget struct {
	Machine, Path string
}

// WorkspaceOwners reads active links from the to-do ledger.
type WorkspaceOwners interface {
	FindByID(string) *WorkspaceOwner
	FindActive(context.Context, string, func(machine, directory string) bool) *WorkspaceOwner
}

type WorkspaceBusy struct {
	Machine, Path, OwnerID, OwnerTitle string
}

func (e *WorkspaceBusy) Error() string {
	return fmt.Sprintf("workspace %s on %s is occupied by task %s (%s); queued", e.Path, e.Machine, e.OwnerID, e.OwnerTitle)
}

func (d *Domain) DirectoryKey(ctx context.Context, machine string) func(string) string {
	m, ok := d.machines.Lookup(ctx, machine)
	if effective := d.machines.Canonical(machine); !ok && effective != machine {
		m, _ = d.machines.Lookup(ctx, effective)
	}
	return func(directory string) string { return HomeDirectoryKey(directory, m.Home, m.HomeReal) }
}

// WorkspaceOwner checks both the admission claim and the active task links. Reuse checks descendants as well.
func (d *Domain) WorkspaceOwner(ctx context.Context, machine, cwd, except string, descendants bool) *WorkspaceOwner {
	key := d.DirectoryKey(ctx, machine)
	machine, cwd = d.machines.Canonical(machine), key(cwd)
	matches := func(dir string) bool {
		dir = key(dir)
		return dir == cwd || descendants && strings.HasPrefix(strings.ReplaceAll(dir, `\`, "/"),
			strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")+"/")
	}
	d.workspaceMu.Lock()
	owner := d.workspaceClaims[WorkspaceTarget{machine, cwd}]
	if (owner == "" || owner == except) && descendants {
		for target, id := range d.workspaceClaims {
			if target.Machine == machine && id != except && matches(target.Path) {
				owner = id
				break
			}
		}
	}
	d.workspaceMu.Unlock()
	if owner != "" && owner != except {
		if found := d.owners.FindByID(owner); found != nil {
			return found
		}
	}
	return d.owners.FindActive(ctx, except, func(linkMachine, linkDirectory string) bool {
		return d.machines.Canonical(linkMachine) == machine && matches(linkDirectory)
	})
}

func (d *Domain) ClaimWorkspace(ctx context.Context, machine, cwd, todo string) {
	target := WorkspaceTarget{d.machines.Canonical(machine), d.DirectoryKey(ctx, machine)(cwd)}
	d.workspaceMu.Lock()
	d.workspaceClaims[target] = todo
	d.workspaceMu.Unlock()
}

func (d *Domain) PreclaimWorkspace(ctx context.Context, machine, cwd, todo string) bool {
	d.workspaceAdmission.Lock()
	defer d.workspaceAdmission.Unlock()
	if d.WorkspaceOwner(ctx, machine, cwd, todo, false) != nil {
		return false
	}
	d.ClaimWorkspace(ctx, machine, cwd, todo)
	return true
}

func (d *Domain) ReleaseWorkspaces(todo string) []WorkspaceTarget {
	if todo == "" {
		return nil
	}
	d.workspaceMu.Lock()
	defer d.workspaceMu.Unlock()
	var released []WorkspaceTarget
	for target, owner := range d.workspaceClaims {
		if owner == todo {
			delete(d.workspaceClaims, target)
			if target.Machine != "" && target.Path != "" {
				released = append(released, target)
			}
		}
	}
	return released
}

func (d *Domain) WorkspaceDispatching(todo string) bool {
	d.workspaceMu.Lock()
	defer d.workspaceMu.Unlock()
	return d.dispatching[todo]
}

func (d *Domain) SetWorkspaceDispatching(todo string, active bool) {
	d.workspaceMu.Lock()
	defer d.workspaceMu.Unlock()
	if active {
		d.dispatching[todo] = true
	} else {
		delete(d.dispatching, todo)
	}
}

// NextWorkspaceQueueTime advances the FIFO timestamp even when the clock has not ticked.
func (d *Domain) NextWorkspaceQueueTime() time.Time {
	now := d.now().UTC().Truncate(time.Microsecond)
	d.workspaceMu.Lock()
	defer d.workspaceMu.Unlock()
	if !now.After(d.lastQueued) {
		now = d.lastQueued.Add(time.Microsecond)
	}
	d.lastQueued = now
	return now
}
