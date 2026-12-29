package assistant

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Model profiles: named sets of tiers an Agent can be started on (startAgent, task_plan). They are the user's to edit:
// the two built-in ones start with tiers made from the configuration of that moment. The configuration itself is the
// model records' (models.go), never a profile's. A profile stored before the switch between profiles was removed also
// holds copies of it, which nothing reads and the next save drops.

// The Manager exports the domain's profile payloads through its existing routes and tools.
type ModelTier = assistantwire.ModelTier
type ModelProfile = models.Profile
type ProfileActor = models.ProfileActor
type ModelProfileEvent = models.ModelProfileEvent

// ---- what is stored ----

func (s *Service) readModelProfiles(ctx context.Context) (models.ProfileSet, bool, error) {
	return models.ReadProfiles(ctx, s.catalog)
}

func (s *Service) readModelProfileState(ctx context.Context) (models.ProfileState, error) {
	return s.catalog.ReadProfileState(ctx)
}

// putModelProfileSettings requires an atomic store: a failed write must leave every setting untouched.
func (s *Service) putModelProfileSettings(ctx context.Context, values map[string]any) error {
	for _, value := range values {
		if r, ok := value.(modelRecord); ok {
			if err := checkExternalPurpose(r.Binding); err != nil {
				return err
			}
		}
	}
	return s.catalog.PutProfileSettings(ctx, values)
}

// modelProfilesLocked reads profiles or builds two templates from the current configuration (models.mu held).
// The caller persists templates only after its operation has passed all checks, with the state seed() marks.
func (s *Service) modelProfilesLocked(ctx context.Context) (models.ProfileSet, bool, error) {
	ps, ok, err := s.readModelProfiles(ctx)
	if err != nil || ok {
		return ps, false, err
	}
	tiers, err := s.templateTiers(ctx)
	if err != nil {
		return ps, false, err
	}
	return models.ProfileTemplates(s.catalog, s.requestCtxLang(ctx), tiers), true, nil
}

// templateTiers are the starting profiles' tiers: strong runs what the main chat does, standard what the Agents do.
func (s *Service) templateTiers(ctx context.Context) (map[string]ModelTier, error) {
	stored, err := s.readStoredLaunchers(ctx)
	if err != nil {
		return nil, err
	}
	ctx = withManagedSnapshot(ctx, stored)
	tiers := map[string]ModelTier{}
	for id, tier := range map[string]string{"assistant": "strong", "agent.new": "standard"} {
		b, err := s.resolveModel(ctx, id)
		if err != nil {
			return nil, err
		}
		name, ok := strings.CutPrefix(b.Provider, "launcher.")
		if !ok {
			continue
		}
		if !proto.ValidModelID(b.Model) {
			b.Model = "" // configured before #1644 held models to the rule: the launcher's default, as applyModel runs it
		}
		tiers[tier] = ModelTier{Launcher: name, Model: b.Model, Effort: b.Effort, Speed: b.Speed,
			Description: i18n.T(s.requestCtxLang(ctx), "assistant-model_profiles.tier_"+tier)}
	}
	return tiers, nil
}

// ---- tiers ----

// tierModel is what an Agent started on tier runs on: the tier in the profile in use.
func (s *Service) tierModel(ctx context.Context, tier string) (ModelTier, error) {
	p, active, err := s.activeModelProfile(ctx)
	if err != nil {
		return ModelTier{}, err
	}
	if p == nil && active != "" {
		return ModelTier{}, i18n.ErrEnglish("assistant-model_profiles.err_active_profile_missing", i18n.Args{"profile": i18n.Verbatim(active)})
	}
	if p == nil {
		return ModelTier{}, i18n.ErrEnglish("assistant-model_profiles.err_no_active_profile")
	}
	t, ok := p.Tiers[tier]
	if !ok {
		return ModelTier{}, i18n.ErrEnglish("assistant-model_profiles.err_tier_not_found", i18n.Args{
			"profile": i18n.Verbatim(cmp.Or(p.Name, p.ID)), "tier": i18n.Verbatim(strings.TrimSpace(tier)),
			"tiers": i18n.Verbatim(strings.Join(slices.Sorted(maps.Keys(p.Tiers)), ", ")),
		})
	}
	if proto.IsExternalLauncher(t.Launcher) {
		return ModelTier{}, i18n.Err("external-adapter.purpose_unsupported")
	}
	return t, nil
}
