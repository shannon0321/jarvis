package assistant

import (
	"context"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// validateStartSpeed checks and normalizes a start's optional speed without
// collapsing explicit standard: that still overrides a preset's faster speed.
func validateStartSpeed(params map[string]any) (string, error) {
	raw, ok := params["speed"]
	if !ok || raw == nil {
		return "", nil
	}
	speed, ok := raw.(string)
	if !ok {
		return "", i18n.ErrEnglish("assistant-tasks.speed_type")
	}
	speed = strings.TrimSpace(speed)
	if !proto.ValidSpeed(speed) {
		return "", i18n.ErrEnglish("assistant-tasks.speed_invalid", i18n.Args{"speed": i18n.Verbatim(strconv.Quote(speed))})
	}
	params["speed"] = speed
	return speed, nil
}

// Inherited settings apply only where the selected model advertises them.
// Explicit session and tier choices go to the node for strict admission.
func (s *Service) applySpeedDefaults(ctx context.Context, machine string, params map[string]any, b ModelBinding) error {
	launcher, _ := params["launcher"].(string)
	if b.Provider != launcherProvider(launcher) {
		b.Speed = ""
	}
	var fallback string
	if managed, ok := s.managedNamed(ctx, launcher); ok {
		fallback = managed.Speed
	} else {
		fallback = s.catalog.LocalSpeed(ctx, launcher)
	}
	if b.Speed == "" && fallback == "" {
		return nil
	}
	catalog, err := s.askLauncherModels(ctx, machine, launcher, false)
	if err != nil {
		return err
	}
	model, _ := params["model"].(string)
	if speed := models.InheritedSpeed(catalog.Models, model, b, fallback); speed != "" {
		params["speed"] = speed
	}
	return nil
}

func (s *Service) wireStartSpeed(ctx context.Context, machine string, params map[string]any) error {
	speed, _ := params["speed"].(string)
	if speed == "" {
		delete(params, "speed")
		b, err := s.resolveModel(ctx, "agent.new")
		if err != nil {
			return err
		}
		return s.applySpeedDefaults(ctx, machine, params, b)
	}
	// Older nodes interpret standard as inheritance. Preserve their original payload.
	if speed == "standard" {
		nodes, _ := s.physicalDevices().(nodeAnnouncer)
		if nodes == nil || !nodes.NodeAnnounced(machine, nodeproto.SpeedOverrides) {
			delete(params, "speed")
		}
	}
	return nil
}

// checkStartSpeed refuses unsupported faster choices before an approval card or
// start. An unknown agent is checked again by the node rather than guessed here.
func checkStartSpeed(params map[string]any, agent startAgent, resume string) error {
	speed, err := validateStartSpeed(params)
	if err != nil {
		return err
	}
	if !proto.FasterSpeed(speed) {
		return nil
	}
	if resume != "" {
		return i18n.ErrEnglish("assistant-tasks.speed_resume", i18n.Args{"speed": i18n.Verbatim(strconv.Quote(speed))})
	}
	source := compat.Source(agent.source)
	terminal := source == "" || source == "zshrc" || source == "path" || source == "persona" || source == "builtin"
	if !terminal || agent.agent != "" && !proto.SpeedSupported(agent.agent, speed) {
		launcher, _ := params["launcher"].(string)
		kind := agent.agent
		if kind == "" {
			kind = source
		}
		return i18n.ErrEnglish("assistant-tasks.speed_unsupported", i18n.Args{
			"launcher": i18n.Verbatim(strconv.Quote(launcher)), "kind": i18n.Verbatim(kind), "speed": i18n.Verbatim(strconv.Quote(speed)),
		})
	}
	return nil
}

// resolveFitPlanTask is the read-only resolve -> machine-fit half of fitPlanTaskSpeed. The boolean is false only
// when the machine disappeared, preserving that path's existing early return before speed validation; the resolved
// params are still returned then so callers can read the configured permission mode.
func (s *Service) resolveFitPlanTask(ctx context.Context, t *PlanTask) (startAgent, map[string]any, bool, error) {
	params := map[string]any{"launcher": t.Launcher, "model": t.Model, "effort": t.Effort, "speed": t.Speed, "tier": t.Tier, "context_policy": t.ContextPolicy}
	own, err := s.resolveStart(ctx, params)
	if err != nil {
		return startAgent{}, nil, false, err
	}
	m, ok := s.machineByName(ctx, t.Machine)
	if !ok {
		return startAgent{}, params, false, nil // the ordinary machine check reports this
	}
	fit, err := s.fitTaskLauncher(ctx, t, m, own, params)
	if err != nil {
		return startAgent{}, nil, false, err
	}
	if err := s.validateTaskSelection(ctx, m.ID, own, params); err != nil {
		return startAgent{}, nil, false, err
	}
	return fit, params, true, nil
}

// fitPlanTaskSpeed resolves a plan task's current tier and launcher before its
// card or Start edit is accepted, and validates the resulting speed.
func (s *Service) fitPlanTaskSpeed(ctx context.Context, t *PlanTask) (startAgent, error) {
	fit, _, err := s.fitPlanTask(ctx, t)
	return fit, err
}

// fitPlanTask resolves a plan task's tier, launcher and configured permission mode (from tier or agent.new)
// and validates its resulting speed.
func (s *Service) fitPlanTask(ctx context.Context, t *PlanTask) (startAgent, string, error) {
	fit, params, ok, err := s.resolveFitPlanTask(ctx, t)
	if err != nil {
		return startAgent{}, "", err
	}
	if !ok {
		configuredMode, _ := params["permission_mode"].(string)
		return startAgent{}, configuredMode, nil // the ordinary machine check reports this
	}
	configuredMode, _ := params["permission_mode"].(string)
	launcher, _ := params["launcher"].(string)
	t.runs = startPick{launcher: s.startLauncher(ctx, launcher)}
	t.runs.model, _ = params["model"].(string)
	return fit, configuredMode, checkStartSpeed(params, fit, "")
}

func (s *Service) validateTaskSelection(ctx context.Context, machine string, own startPick, params map[string]any) error {
	launcher, _ := params["launcher"].(string)
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	err := s.resolveLaunchSelection(ctx, machine, models.SelectionRequest{
		Launcher: s.startLauncher(ctx, launcher), Model: model, Effort: effort,
		ExplicitLauncher: own.launcher != "", ExplicitModel: own.model != "" || own.tier != "",
	}, params)
	if err != nil {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments, err)
	}
	return nil
}
