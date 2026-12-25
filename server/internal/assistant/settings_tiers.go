package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/tiersync"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// tierLauncherCheck says whether launcher can start an Agent somewhere: plain claude, a provider added in Persona that
// runs as a launcher, or one a computer lists (as last seen, and asked again before saying no: one just added to an
// rc file is not refused).
func (s *Service) tierLauncherCheck(ctx context.Context, name string) error {
	if proto.IsExternalLauncher(name) {
		return i18n.Err("external-adapter.purpose_unsupported")
	}
	if name == "" || name == "claude" {
		return nil // "" is checkModelTiers' to refuse
	}
	known := []string{"claude"}
	for _, l := range s.storedLaunchers(ctx) {
		if l.Name == name {
			if l.Kind == "api" && !messagesAPI(l.API) {
				return i18n.Err("assistant-models.err_api_as_launcher")
			}
			return nil
		}
		if l.Kind != "api" || messagesAPI(l.API) {
			known = append(known, l.Name)
		}
	}
	for _, refresh := range []bool{false, true} {
		for _, m := range s.zshrcLaunchers(ctx, refresh) {
			for _, l := range m.Launchers {
				if l.Name == name {
					return nil
				}
				known = append(known, l.Name)
			}
		}
	}
	slices.Sort(known)
	return fmt.Errorf("no computer has a launcher %q (launchers: %s)", name, strings.Join(slices.Compact(known), ", "))
}

func (s *Service) setModelTiers(ctx context.Context, value json.RawMessage) (*ownChange, error) {
	edit, err := settings.ParseTierEdit(value)
	if err != nil {
		return nil, err
	}
	if edit.Launcher != nil {
		// A computer may be asked, so validate the launcher before taking the models lock.
		if err := s.tierLauncherCheck(ctx, strings.TrimSpace(*edit.Launcher)); err != nil {
			return nil, err
		}
	}
	s.models.mu.Lock()
	ps, _, err := s.modelProfilesLocked(ctx)
	s.models.mu.Unlock()
	if err != nil {
		return nil, err
	}
	proposal, err := s.settingsTool.ProposeTierEdit(tierProfiles(ps.Profiles), ps.Revision, edit)
	if err != nil {
		return nil, err
	}
	if err := proposal.CheckLaunchers(func(launcher, effort string) bool {
		return s.acceptsEffort(ctx, "", launcher, effort)
	}, func(launcher string) []string {
		return s.permissionModesForLauncher(ctx, "", launcher, nil)
	}); err != nil {
		return nil, err
	}
	if proposal.Unchanged() {
		return &ownChange{summary: "Nothing to change: tier " + edit.Tier + " is already like that in every profile named."}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	return &ownChange{applyChecksProposal: true, cardText: proposal.Card, apply: func(ctx context.Context) (string, error) {
		var bindings []tiersync.Binding // read before the save, while the old tier still names them
		if edit.ApplyToIdleSessions {
			bindings = s.tierBindings(ctx, s.supervisionTiers(ctx), edit.Tier)
		}
		out, err := s.saveTierEdit(ctx, proposal)
		if err != nil || !edit.ApplyToIdleSessions {
			return out, err
		}
		sync := tiersync.New(tiersync.Dependencies{Sessions: tierSessions{s}})
		return out + "\n" + sync.Apply(ctx, edit.Tier, s.supervisionTiers(ctx)[edit.Tier], bindings).Line(), nil
	}}, nil
}

// tierBindings are the worker and supervisor sessions of the open tasks that run on tier name under tiers.
func (s *Service) tierBindings(ctx context.Context, tiers supervision.Tiers, name string) []tiersync.Binding {
	var out []tiersync.Binding
	workerTier := s.todoWorkerTier(ctx)
	for _, t := range s.todosWhere(ctx, "*", func(t *Todo) bool { return t.DoneAt == nil }) {
		tier := workerTier(tiers, t)
		if w, ok := workerAgent(t); ok && tier == name {
			out = append(out, tiersync.Binding{TodoID: t.ID, Role: tiersync.RoleWorker, Machine: w.MachineID, Session: w.SessionID, Tier: name})
		}
		if l, ok := t.SupervisorAgent(); ok && supervision.SupervisorPreset(tiers, tier) == name {
			out = append(out, tiersync.Binding{TodoID: t.ID, Role: tiersync.RoleSupervisor, Machine: l.MachineID, Session: l.SessionID, Tier: name})
		}
	}
	return out
}

// tierSessions is tiersync's view of the sessions: the listed row, and agent_send's live switch of model and effort.
type tierSessions struct{ s *Service }

func (a tierSessions) Session(ctx context.Context, machine, session string) (proto.Session, bool) {
	return a.s.session(ctx, machine, session)
}

func (a tierSessions) ApplyModel(ctx context.Context, machine, session, model, effort string) error {
	return a.s.call(ctx, machine, DeviceSessionModes, agentguard.SettingsModeParams(session, model, effort), nil)
}

func tierProfiles(profiles []ModelProfile) []settings.TierProfile {
	tiers := make([]settings.TierProfile, len(profiles))
	for i, p := range profiles {
		tiers[i] = settings.TierProfile{ID: p.ID, Name: p.Name, Tiers: p.Tiers, UpdatedAt: p.UpdatedAt}
	}
	return tiers
}

func (s *Service) saveTierEdit(ctx context.Context, proposal settings.TierProposal) (string, error) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	ps, seeded, err := s.modelProfilesLocked(ctx)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	tiers := tierProfiles(ps.Profiles)
	changed, err := proposal.Apply(tiers, ps.Revision, now)
	if err != nil {
		return "", err
	}
	for i, p := range tiers {
		ps.Profiles[i].Tiers, ps.Profiles[i].UpdatedAt = p.Tiers, p.UpdatedAt
	}
	state, err := s.readModelProfileState(ctx)
	if err != nil {
		return "", err
	}
	if seeded {
		s.catalog.SeedProfile(&state)
	}
	state.Record(ModelProfileEvent{At: now, Action: "save", By: ProfileActor{Kind: "assistant"}, Changed: changed})
	ps.Revision++
	if err := s.putModelProfileSettings(ctx, map[string]any{models.ProfilesKey: ps, models.ProfileStateKey: state}); err != nil {
		return "", err
	}
	s.ProfileChanged(ctx)
	return proposal.Result(tiers, state.Active), nil
}

// getModelTiers lists the tiers of every profile, storing the templates on the first read: a tier runs only once its
// profile is in use.
func (s *Service) getModelTiers(ctx context.Context) (string, error) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	ps, seeded, err := s.modelProfilesLocked(ctx)
	if err != nil {
		return "", err
	}
	state, err := s.readModelProfileState(ctx)
	if err != nil {
		return "", err
	}
	if seeded {
		s.catalog.SeedProfile(&state)
		if err := s.putModelProfileSettings(ctx, map[string]any{models.ProfilesKey: ps, models.ProfileStateKey: state}); err != nil {
			return "", err
		}
	}
	tiers := tierProfiles(ps.Profiles)
	for i := range tiers {
		tiers[i].Active = tiers[i].ID == state.Active
	}
	return settings.FormatTiers(tiers, state.Active), nil
}
