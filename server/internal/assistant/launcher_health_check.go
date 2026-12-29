package assistant

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// healthLaunchers lists candidates for the explicit health check.
func (s *Service) healthLaunchers(ctx context.Context, machine string) (names []string, err error) {
	list, err := s.machineLaunchers(ctx, machine)
	if err != nil {
		return nil, err
	}
	var runtimes []string
	for _, l := range list {
		switch {
		case startableLauncher(l):
			names = append(names, l.Name)
		case runtimeLauncher(l):
			runtimes = append(runtimes, l.Name)
		}
	}
	d := s.startLauncher(ctx, "")
	if _, managed := s.managedNamed(ctx, d); managed && !slices.Contains(names, d) && s.launcherScopeErr(ctx, machine, d) == nil {
		names = append(names, d)
	}
	for _, name := range []string{s.launcherNow(ctx), d} {
		if slices.Contains(runtimes, name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// runtimeLauncher: l is a runtime's launcher (DSH, Paseo, agy…: its source is the runtime's id), which the node checks
// through the runtime. Not the desktop apps' (their check runs no prompt and always fails) nor an external source's.
func runtimeLauncher(l proto.Launcher) bool {
	source := compat.Source(l.Source)
	return runtimeSource(l.Source) && source != proto.SourceClaudeDesktop && source != codexAppSource &&
		source != proto.ExternalLauncherSource && !proto.IsExternalLauncher(l.Name)
}

// codexAppSource is the source of codex-app, a new chat in the Codex App (node/codexapp_new.go).
const codexAppSource = "codex_app"

// startLauncher is the launcher a start with launcher runs: itself, else model settings › Agents', else claude.
func (s *Service) startLauncher(ctx context.Context, launcher string) string {
	if launcher != "" {
		return launcher
	}
	if b, err := s.resolveModel(ctx, "agent.new"); err == nil {
		if name, ok := strings.CutPrefix(b.Provider, "launcher."); ok && name != "" {
			return name
		}
	}
	return "claude"
}

// checkMachine runs the health checks requested by the owner.
func (s *Service) checkMachine(ctx context.Context, d Device, only string) []LauncherHealth {
	names, err := s.healthLaunchers(ctx, d.ID)
	if err != nil {
		s.logf("launcher health: %s: launchers: %v", d.ID, err)
		return nil
	}
	var out []LauncherHealth
	for _, name := range names {
		if ctx.Err() != nil {
			break
		}
		if only != "" && name != only {
			continue
		}
		if res, ok := s.probeLauncherHealth(ctx, d.ID, name); ok {
			out = append(out, s.catalog.RecordHealth(ctx, d.ID, name, res))
		}
	}
	return out
}

// ---- picking a machine ----

// healthyMachine is another reachable machine that runs launcher and whose check of it did not fail: one where it
// passed first, then one where it was never checked. Optional filters keep candidates that can host the work.
func (s *Service) healthyMachine(ctx context.Context, launcher, model, except string, suitable ...func(Device) bool) (Device, bool) {
	best, rank := Device{}, 3
	for _, d := range s.devices(ctx) {
		if d.ID == except || !d.Reachable {
			continue
		}
		r, bad := s.launcherUnusableFor(ctx, d.ID, launcher, model)
		n := 1
		switch {
		case bad:
			continue
		case r.State == healthOK:
			n = 0
		}
		if n >= rank || !s.launcherOn(ctx, d.ID, launcher) {
			continue
		}
		if slices.ContainsFunc(suitable, func(accept func(Device) bool) bool { return !accept(d) }) {
			continue
		}
		best, rank = d, n
	}
	return best, rank < 3
}

// launcherOn: machine has launcher (a managed one is on every machine in its scope; a failed list says no).
func (s *Service) launcherOn(ctx context.Context, machine, launcher string) bool {
	if proto.IsExternalLauncher(launcher) {
		return false // external targets are never automatic relocation candidates
	}
	if l, managed := s.managedNamed(ctx, launcher); managed && l.Kind != "api" {
		return s.launcherScopeErr(ctx, machine, launcher) == nil
	}
	if launcher == "claude" {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := s.machineLaunchers(cctx, machine)
	return err == nil && slices.ContainsFunc(list, func(l proto.Launcher) bool {
		return l.Name == launcher && l.Source != proto.ExternalLauncherSource && !proto.IsExternalLauncher(l.Name)
	})
}

// rehome moves dir from one machine's home to another's (a path outside the home stays).
func rehome(dir string, from, to Device) string {
	if from.Home == "" || to.Home == "" || from.Home == to.Home {
		return dir
	}
	if dir == from.Home {
		return to.Home
	}
	if rest, ok := strings.CutPrefix(dir, from.Home+"/"); ok {
		return path.Join(to.Home, rest)
	}
	return dir
}

// healthDetour is where a start with launcher on machine m goes instead: another machine when its last check failed
// there and another has it healthy (moved), with a line saying so for whoever started it; no other: m, and the line
// says it may fail. A usage limit with a known reset says when that is, and a saturated account pool (capacity.go)
// adds the fleet-wide "no schedulable account" fact and its nearest recovery when the data is fresh.
func (s *Service) healthDetour(ctx context.Context, m Device, launcher, model string, suitable ...func(Device) bool) (Device, string, bool) {
	r, bad := s.launcherUnusableFor(ctx, m.ID, launcher, model)
	if !bad {
		return m, "", false
	}
	alt, moved := s.healthyMachine(ctx, launcher, model, m.ID, suitable...)
	// The pool is provider-level: resolve it once from the failed machine.
	poolNote := poolSuffix(s.capacityNote(ctx, s.launcherProvider(ctx, m.ID, launcher)))
	if note := launcherResetNote(r); note != "" {
		what := fmt.Sprintf("launcher %s is at its subscription usage limit on %s (%s)", launcher, m.ID, note)
		if moved {
			return alt, what + poolNote + fmt.Sprintf(", so this runs on %s instead", alt.ID), true
		}
		return m, what + poolNote + " and no other machine has it healthy; started there anyway", false
	}
	why := fmt.Sprintf("%s: %s", r.Kind, clip(r.Error, 160))
	if moved {
		return alt, fmt.Sprintf("launcher %s failed its health check on %s (%s), so this runs on %s instead%s", launcher, m.ID, why, alt.ID, poolNote), true
	}
	return m, fmt.Sprintf("launcher %s failed its last health check on %s (%s) and no other machine has it healthy; started there anyway%s", launcher, m.ID, why, poolNote), false
}

// healthLines are agents_list's lines about the launchers that do not work (machine: only there).
func (s *Service) healthLines(ctx context.Context, machine string) string {
	var b strings.Builder
	for _, r := range s.healthRecords(ctx, "", machine) {
		if !r.Unusable(time.Now()) {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Launchers that do not work now (task_plan moves off them):\n")
		}
		fmt.Fprintf(&b, "- machine=%s launcher=%s · %s · %s: %s · checked %s", r.Machine, r.Launcher, r.State, r.Kind, clip(r.Error, 200), ago(r.CheckedAt))
		if limited := r.ModelLimits(); limited != nil {
			b.WriteString(" · only for model " + strings.Join(limited, ", "))
		}
		if note := launcherResetNote(r); note != "" {
			b.WriteString(" · " + note)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// launcherWithHealth is a launcher of the "New Agent" picker with how its last check went on that machine. Its
// display_name is the launcher's own (proto.Launcher.DisplayName): a runtime's name for its provider (#8261), which a
// Persona-managed provider's own name replaces (launcher_auto_name).
type launcherWithHealth struct {
	Speed string `json:"speed,omitempty"`
	proto.Launcher
	ContextPolicy        *proto.ContextPolicy           `json:"context_policy,omitempty"`
	ModelContextPolicies map[string]proto.ContextPolicy `json:"model_context_policies,omitempty"`
	Health               *launcherHealthView            `json:"health,omitempty"`
}

type launcherHealthView struct {
	State     string     `json:"state"`
	Kind      string     `json:"kind,omitempty"`
	Error     string     `json:"error,omitempty"`
	CheckedAt time.Time  `json:"checked_at"`
	ResetsAt  *time.Time `json:"resets_at,omitempty"` // a usage limit's reset: unusable until then
}

// withHealth is list as the web gets it. Interactive pickers keep installed launchers visible for an explicit retry. Every
// launcher says what its sessions can do: one nobody described (likeItsCLI) gets its CLI's declaration.
func (s *Service) withHealth(ctx context.Context, machine string, list []proto.Launcher, keep string, showFailures bool) []launcherWithHealth {
	out := make([]launcherWithHealth, 0, len(list))
	for _, l := range list {
		if l.Harness == nil {
			l.Harness = harnesspolicy.DescribeLauncher(l, false)
		}
		v := launcherWithHealth{Launcher: l}
		if r, ok := s.launcherHealth(ctx, machine, l.Name); ok {
			if _, bad := s.launcherUnusableFor(ctx, machine, l.Name, ""); bad && !showFailures && r.Kind != errKindNotInTerminal && l.Name != keep {
				continue
			}
			if r.State == healthOK || r.Unusable(time.Now()) { // not a failure too old to count
				v.Health = &launcherHealthView{State: r.State, Kind: r.Kind, Error: r.Error, CheckedAt: r.CheckedAt}
				if reset, limited := r.LimitReset(); limited {
					v.Health.ResetsAt = &reset
				}
			}
		}
		out = append(out, v)
	}
	return out
}
