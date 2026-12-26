package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	probes "github.com/shannon0321/jarvis/server/internal/assistant/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type machineFacts = fleettext.MachineFacts

var known = fleettext.Known

type machineModelProfile struct {
	Status    string             `json:"status"`
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Tiers     []machineModelTier `json:"tiers,omitzero"`       // machines_list include_models=true
	TierNames []string           `json:"tier_names,omitempty"` // without it: the tiers task_plan takes
}

type machineModelTier struct {
	Name string `json:"name"`
	ModelTier
}

func (s *Service) machineModelProfile(ctx context.Context) machineModelProfile {
	s.models.mu.Lock()
	p, active, err := s.activeModelProfile(ctx)
	s.models.mu.Unlock()

	out := machineModelProfile{ID: active, Tiers: []machineModelTier{}}
	switch {
	case err != nil:
		out.Status = "unavailable"
	case active == "":
		out.Status = "none"
	case p == nil:
		out.Status = "missing"
	default:
		out.Status, out.Name = "active", p.Name
		descriptions := make(map[string]int)
		for _, tier := range p.Tiers {
			descriptions[tier.Description]++
		}
		for _, name := range slices.Sorted(maps.Keys(p.Tiers)) {
			tier := p.Tiers[name]
			if descriptions[tier.Description] > 1 {
				tier.Description = ""
			}
			out.Tiers = append(out.Tiers, machineModelTier{Name: name, ModelTier: tier})
		}
	}
	return out
}

// machineSilentAfter: a node samples every proto.MetricEvery; with a link that looks up but nothing reported for this
// long (18 samples), it is not answering (a half-open connection), whatever the link says.
const machineSilentAfter = 3 * time.Minute

// silentNode reports a machine whose link is up but whose node has sent no sample for machineSilentAfter, counted from
// the later of its last sample and its current connection (a fresh reconnect is not silent yet), and for how long.
// A machine that never sampled is not judged: there is nothing to compare with.
func (s *Service) silentNode(d Device, sample *proto.MetricSample, now time.Time) (bool, time.Duration) {
	if !d.Reachable || sample == nil {
		return false, 0
	}
	last := time.Unix(sample.T, 0)
	if s.devs != nil {
		if c := s.devs.ConnectedAt(d.ID); c.After(last) {
			last = c
		}
	}
	silent := now.Sub(last)
	return silent > machineSilentAfter, silent
}

func (s *Service) toolMachinesList(ctx context.Context, args json.RawMessage) (string, error) {
	return s.toolMachinesListFor(ctx, args, false)
}

func (s *Service) toolMachinesListFor(ctx context.Context, args json.RawMessage, supervisor bool) (string, error) {
	var a struct {
		IncludeModels bool `json:"include_models"`
	}
	if err := json.Unmarshal(args, &a); len(args) > 0 && err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	rows, complete, excluded, err := s.collectToolMachines(ctx, supervisor)
	if err != nil {
		return "", err
	}
	profile := s.machineModelProfile(ctx)
	if !a.IncludeModels { // each tier's launcher, model and guidance is a static table: on request only
		for _, tier := range profile.Tiers {
			profile.TierNames = append(profile.TierNames, tier.Name)
		}
		profile.Tiers = nil
	}
	cfg := s.settings(ctx)
	res := map[string]any{
		"machines": rows, "complete": complete, "excluded_count": excluded,
		"model_profile": profile, "timezone": cfg.Timezone,
	}
	if def := cfg.LaunchPolicy.Active(time.Now()); def != nil {
		res["launch_policy_default"] = def
	}
	out, err := json.Marshal(res)
	return string(out), err
}

func (s *Service) listToolMachinesSummary(ctx context.Context) (string, error) {
	rows, complete, excluded, err := s.collectToolMachines(ctx, false)
	if err != nil {
		return "", err
	}
	return fleettext.FormatMachineFactsSummary(rows, complete, excluded, func(v any) []string {
		list, _ := v.([]LauncherHealth)
		names := make([]string, 0, len(list))
		for _, fh := range list {
			name := fh.Launcher
			if limited := fh.ModelLimits(); limited != nil { // its other models work
				name += "(" + strings.Join(limited, " ") + " only)"
			}
			names = append(names, name)
		}
		return names
	}), nil
}

func (s *Service) collectToolMachines(ctx context.Context, supervisor bool) ([]machineFacts, bool, int, error) {
	ctx = new(probes.Batch).Context(ctx, probes.Scope{Readonly: supervisor})
	var listed struct {
		Devices  []Device `json:"devices"`
		Complete bool     `json:"complete"`
		Others   []string `json:"others"`
	}
	if err := s.call(ctx, DeviceAll, DeviceDevicesList, map[string]any{}, &listed); err != nil {
		return nil, false, 0, fmt.Errorf("machine list unavailable: %w", err)
	}
	if s.devs == nil {
		return nil, false, 0, fmt.Errorf("machine resource manager unavailable")
	}
	if supervisor {
		listed.Devices = slices.DeleteFunc(listed.Devices, func(d Device) bool {
			return s.isWorkMachine(d.ID)
		})
		listed.Others = nil
	}
	now, policy := time.Now(), s.settings(ctx).LaunchPolicy
	launchers := probes.Names(ctx, listed.Devices, s.launchersHere, launcherNamesOn)
	controls := s.machineControls()
	var android map[string]proto.AndroidStatus
	if !supervisor && s.mcpSources != nil {
		_, android, _ = s.mcpSources.AndroidStatuses(ctx, listed.Devices, "")
	}
	web := ""
	if len(controls) > 0 {
		web = s.webBase(ctx)
	}
	rows := make([]machineFacts, 0, len(listed.Devices))
	for _, d := range listed.Devices {
		m, sample, outdated := s.devs.MachineResources(d.ID)
		row := fleettext.NewMachineFacts(d.ID, d.Name)
		row.Android = fleettext.AndroidFact(android[d.ID])
		if c, ok := controls[d.ID]; ok && !supervisor {
			row.Controls = fleettext.ControlsFacts(c, d.ID, d.Reachable, web, screenNotAllowed(c))
		}
		row.MachinePolicy = policy.MachinePolicy(d.ID, d.Home, s.isWorkMachine(d.ID))
		names, hasLaunchers := launchers[d.ID]
		stale, silent := s.silentNode(d, sample, now)
		fleettext.ApplyConnectionState(&row, d.Online, d.Reachable, stale, silent, m, names, hasLaunchers)
		fleettext.ApplyMachineSystem(&row, m)
		fleettext.ApplyMetricSample(&row, sample, d.Reachable, s.devs.ConnectedAt(d.ID), now)
		var list []proto.Session
		var listErr error
		if d.Reachable {
			list, listErr = s.sessions(ctx, d.ID)
		}
		fleettext.ApplyNodeState(&row, d.Reachable, m != nil, outdated, list, listErr, fleettext.RunnerSkewOf(s.physicalDevices(), d.ID))
		recs := s.healthRecords(ctx, "", d.ID)
		if s.catalog.HealthLoaded() {
			failed := make([]LauncherHealth, 0)
			for _, r := range recs {
				if r.Unusable(time.Now()) {
					failed = append(failed, r)
				}
			}
			row.FailingLaunchers = known(failed)
		}
		rows = append(rows, row)
	}
	return rows, listed.Complete, len(listed.Others), nil
}
