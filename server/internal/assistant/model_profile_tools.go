package assistant

import (
	"context"
	"fmt"
	"slices"
)

func (s *Service) applyStartTier(ctx context.Context, params map[string]any) error {
	if _, err := validateStartSpeed(params); err != nil {
		return err
	}
	tier, _ := params["tier"].(string)
	delete(params, "tier") // node runtimes need only the resolved fields
	if tier == "" {
		return nil
	}
	t, err := s.tierModel(ctx, tier)
	if err != nil {
		return err
	}
	launcher, _ := params["launcher"].(string)
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	speed, _ := params["speed"].(string)
	mode, _ := params["permission_mode"].(string)
	if t.Apply(&launcher, &model, &effort) {
		if t.ContextPolicy != nil {
			params["context_tier"] = t
		}
		if speed == "" && (model == "" || model == t.Model) {
			speed = t.Speed
		}
		if mode == "" && t.PermissionMode != "" {
			mode = t.PermissionMode
		}
	} else if s.supervisionTiers(ctx).Paired(tier) != "" {
		return fmt.Errorf("tier %q requires launcher %q", tier, t.Launcher)
	}
	params["launcher"], params["model"], params["effort"], params["speed"] = launcher, model, effort, speed
	if mode != "" {
		params["permission_mode"] = mode
	}
	return nil
}

func (s *Service) applyTaskTier(ctx context.Context, t *PlanTask) error {
	p := map[string]any{"tier": t.Tier, "launcher": t.Launcher, "model": t.Model, "effort": t.Effort, "speed": t.Speed, "permission_mode": t.Permission}
	if err := s.applyStartTier(ctx, p); err != nil {
		return err
	}
	t.Launcher, _ = p["launcher"].(string)
	t.Model, _ = p["model"].(string)
	t.Effort, _ = p["effort"].(string)
	t.Speed, _ = p["speed"].(string)
	if mode, _ := p["permission_mode"].(string); mode != "" {
		t.Permission = mode
	}
	return nil
}

// activeModelProfile is the profile in use and its id, read without making the templates: nil with "" when none is,
// nil with its id when it is gone (a rollback to a profile deleted since).
func (s *Service) activeModelProfile(ctx context.Context) (*ModelProfile, string, error) {
	ps, _, err := s.readModelProfiles(ctx)
	if err != nil {
		return nil, "", err
	}
	st, err := s.readModelProfileState(ctx)
	if err != nil {
		return nil, "", err
	}
	i := slices.IndexFunc(ps.Profiles, func(p ModelProfile) bool { return p.ID == st.Active })
	if st.Active == "" || i < 0 {
		return nil, st.Active, nil
	}
	return &ps.Profiles[i], st.Active, nil
}
