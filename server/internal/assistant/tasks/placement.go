package tasks

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/textfmt"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	MachineFixed    = "fixed"
	MachineFlexible = "flexible"
)

type PlacementPolicy interface {
	IsWorkMachine(string) bool
	StartLauncher(context.Context, string) string
	HealthDetour(ctx context.Context, m assistantwire.Device, launcher, model string, suitable func(assistantwire.Device) bool) (assistantwire.Device, string, bool)
	Admit(context.Context, launchpolicy.Dispatch) error
	DirectoryExists(context.Context, string, string) bool
	Rehome(string, assistantwire.Device, assistantwire.Device) string
}

type Reroute struct {
	FromMachine string `json:"from_machine"`
	ToMachine   string `json:"to_machine"`
	Reason      string `json:"reason,omitempty"`
}

type Placement struct {
	Machine, Directory, Policy string
	Launcher, Model            string
	Role, Project, Repo        string
	Why                        string
	Reroute                    *Reroute
}

// NormalizeMachinePolicy treats old plans without a policy as fixed. A backend checkout is machine-local.
func NormalizeMachinePolicy(policy string, backend bool) (string, error) {
	if backend || policy == "" {
		return MachineFixed, nil
	}
	if policy != MachineFixed && policy != MachineFlexible {
		return policy, fmt.Errorf("unknown machine_policy %q; use fixed or flexible", policy)
	}
	return policy, nil
}

func (d *Domain) Locate(ctx context.Context, machine, directory string) (string, string, bool) {
	found, ok := d.machines.Lookup(ctx, machine)
	if !ok {
		return machine, directory, false
	}
	return found.ID, proto.ExpandHome(directory, found.Home), true
}

// PlaceHealthy moves a flexible task only when its launcher, trust, and mapped directory permit it.
func (d *Domain) PlaceHealthy(ctx context.Context, p Placement) (Placement, bool) {
	if p.Policy != MachineFlexible {
		return p, false
	}
	m, ok := d.machines.Lookup(ctx, p.Machine)
	if !ok {
		return p, false
	}
	policy := d.placement
	alt, note, moved := policy.HealthDetour(ctx, m, policy.StartLauncher(ctx, p.Launcher), p.Model, func(alt assistantwire.Device) bool {
		if p.Role == "leader" && policy.IsWorkMachine(alt.ID) {
			return false
		}
		dir := policy.Rehome(p.Directory, m, alt)
		if policy.Admit(ctx, launchpolicy.Dispatch{
			Machine: alt.ID, Home: alt.Home, Cwd: dir, Launcher: p.Launcher,
			Tags: launchpolicy.TaskTags(p.Role, false, p.Project, p.Repo),
		}) != nil {
			return false
		}
		return policy.DirectoryExists(ctx, alt.ID, dir)
	})
	p.Why = NotePlacement(p.Why, note)
	if moved {
		from := textfmt.FirstNonEmpty(m.Name, m.ID)
		if p.Reroute != nil {
			from = p.Reroute.FromMachine
		}
		p.Reroute = &Reroute{FromMachine: from, ToMachine: textfmt.FirstNonEmpty(alt.Name, alt.ID), Reason: note}
		p.Machine, p.Directory = alt.ID, policy.Rehome(p.Directory, m, alt)
	}
	return p, moved
}

func NotePlacement(why, note string) string {
	if note != "" && !strings.Contains(why, note) {
		return strings.TrimSpace(why + " (" + note + ")")
	}
	return why
}

// CheckLeader keeps leaders off work-trust devices, where their tools cannot supervise workers.
func (d *Domain) CheckLeader(role string, machine assistantwire.Device) error {
	if role == "leader" && d.placement.IsWorkMachine(machine.ID) {
		return fmt.Errorf("role \"leader\" cannot run on %s: a work-trust computer gives its agents only the reporting tools, so it could "+
			"not supervise workers. Put the task leader on a computer you own", machine.Name)
	}
	return nil
}

// AssistantWorkspace recognizes the reserved assistant and track directories advertised by a device.
func AssistantWorkspace(dataDirectory, cwd string) bool {
	if identity.IsAssistantDir(cwd) {
		return true
	}
	clean := path.Clean(identity.NodePath(cwd))
	name := path.Base(clean)
	data := path.Clean(identity.NodePath(dataDirectory))
	if identity.ValidTrackSlug(name) && identity.IsManagerDirName(path.Base(path.Dir(clean)), "tracks") {
		return dataDirectory != "" && path.Dir(path.Dir(clean)) == data
	}
	if !identity.IsManagerDirName(name, "assistant") {
		return false
	}
	return dataDirectory != "" && path.Dir(clean) == data
}
