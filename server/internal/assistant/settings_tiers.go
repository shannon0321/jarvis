package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/tiersync"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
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
	ps, seeded, err := s.modelProfilesLocked(ctx)
	s.models.mu.Unlock()
	if err != nil {
		return nil, err
	}
	proposal, err := s.settingsTool.ProposeTierEdit(tierProfiles(ps.Profiles), ps.Revision, edit)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, launcherCatalogMemoKey{}, launcherCatalogMemo{})
	if err := proposal.CheckLaunchers(func(launcher, effort string) bool {
		return s.acceptsEffort(ctx, "", launcher, effort)
	}, func(launcher string) []string {
		return s.permissionModesForLauncher(ctx, "", launcher, nil)
	}); err != nil {
		return nil, err
	}
	if err := s.checkTierContext(ctx, proposal); err != nil {
		return nil, err
	}
	if proposal.Unchanged() {
		summary := "Nothing to change in the selected tiers."
		if edit.Tier != "" {
			summary = "Nothing to change: tier " + edit.Tier + " is already like that in every profile named."
			if !seeded {
				return &ownChange{summary: summary}, nil
			}
		}
		return &ownChange{summary: summary, apply: func(ctx context.Context) (string, error) {
			// Initialize matching templates on a first set without recording a fictitious edit.
			if seeded {
				_, err := s.getModelTiers(ctx)
				return summary, err
			}
			return summary, nil
		}}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	return &ownChange{applyChecksProposal: true, cardText: proposal.Card, apply: func(ctx context.Context) (string, error) {
		ctx = context.WithValue(ctx, launcherCatalogMemoKey{}, launcherCatalogMemo{})
		if err := s.checkTierContext(ctx, proposal); err != nil {
			return "", err
		}
		var bindings []tiersync.Binding // read before the save, while the old tier still names them
		if edit.ApplyToIdleSessions {
			bindings = s.tierBindings(ctx, s.supervisionTiers(ctx))
		}
		out, active, err := s.saveTierEdit(ctx, proposal, ProfileActor{Kind: "assistant"})
		if err != nil || !edit.ApplyToIdleSessions {
			return out, err
		}
		sync := tiersync.New(tiersync.Dependencies{Sessions: tierSessions{s}})
		return out + "\n" + sync.Apply(ctx, proposal.Updates(active), bindings).Line(), nil
	}}, nil
}

func (s *Service) tierContext(ctx context.Context, tier ModelTier) (models.Selection, error) {
	req := models.SelectionRequest{Launcher: tier.Launcher, Model: tier.Model, Effort: tier.Effort,
		ExplicitLauncher: true, ExplicitModel: tier.Model != ""}
	var admission = contextpolicy.Refuse(contextpolicy.Unverified)
	for _, machine := range slices.Compact(slices.Sorted(slices.Values(s.launcherComputers(ctx, tier.Launcher)))) {
		if machine == "" || !s.nodeContextPolicy(machine) {
			continue
		}
		selected, err := s.selectLaunchContext(ctx, machine, req, nil, tier)
		if err == nil && selected.ContextCapability != nil {
			return selected, nil
		}
		if err != nil {
			// A later computer without evidence does not supersede a concrete policy refusal.
			prior, _ := contextpolicy.ErrorDetails(admission)
			code, _ := contextpolicy.ErrorDetails(err)
			if prior == "" || prior == contextpolicy.Unverified || code != "" && code != contextpolicy.Unverified {
				admission = err
			}
		}
	}
	return models.Selection{}, admission
}

func (s *Service) tierContextSettingsDetails(ctx context.Context) any {
	profiles, _, err := s.readModelProfiles(ctx)
	if err != nil {
		return nil
	}
	type target struct {
		profile, name string
		tier          ModelTier
	}
	groups := map[string][]target{}
	for _, profile := range profiles.Profiles {
		for name, tier := range profile.Tiers {
			groups[tier.Launcher] = append(groups[tier.Launcher], target{profile.ID, name, tier})
		}
	}
	// A single read budget covers the settings report, including cold catalogs.
	ctx, cancel := context.WithTimeout(ctx, modelcatalog.ManagerReadTimeout)
	defer cancel()
	out := map[string]map[string]contextpolicy.Report{}
	var mu sync.Mutex
	var reads errgroup.Group
	reads.SetLimit(4)
	for _, group := range groups {
		if ctx.Err() != nil {
			break
		}
		reads.Go(func() error {
			ctx := context.WithValue(ctx, launcherCatalogMemoKey{}, launcherCatalogMemo{})
			for _, target := range group {
				if ctx.Err() != nil {
					break
				}
				tier := target.tier
				selected, err := s.tierContext(ctx, tier)
				if contextpolicy.Empty(tier.ContextPolicy) && selected.ContextCapability == nil {
					managed, _ := s.managedNamed(ctx, tier.Launcher)
					if managed.Catalog == nil || len(managed.Catalog.ContextModels) == 0 {
						continue
					}
				}
				requested, _, _ := contextpolicy.Inherit(contextpolicy.Layer{Policy: tier.ContextPolicy})
				report := contextpolicy.Describe(contextpolicy.TierDefault, requested, selected.ContextBinding, nil, selected.ContextCapability)
				if code, _ := contextpolicy.ErrorDetails(err); code != "" {
					report.Reason = code
				}
				mu.Lock()
				if out[target.profile] == nil {
					out[target.profile] = map[string]contextpolicy.Report{}
				}
				out[target.profile][target.name] = report
				mu.Unlock()
			}
			return nil
		})
	}
	_ = reads.Wait()
	return map[string]any{"context": out}
}

// tierBindings are the worker and supervisor sessions of open tasks under the pre-edit tiers.
func (s *Service) tierBindings(ctx context.Context, tiers supervision.Tiers) []tiersync.Binding {
	var out []tiersync.Binding
	open := s.openTodos(ctx, func(t *Todo) bool { return true })
	routes := s.workerRoutes(ctx, tiers, open, nil)
	assigned := make(map[string][]supervision.Route)
	for i, t := range open {
		if ref := supervisorOf(t); ref != "" {
			assigned[ref] = append(assigned[ref], routes[i])
		}
	}
	for i, t := range open {
		if w, ok := workerAgent(t); ok {
			out = append(out, tiersync.Binding{TodoID: t.ID, Role: tiersync.RoleWorker, Machine: w.MachineID, Session: w.SessionID, Tier: routes[i].Tier})
		}
		if l, ok := t.SupervisorAgent(); ok {
			workers := assigned[leaderRef(l.MachineID, l.SessionID)]
			if len(workers) == 0 {
				workers = routes[i : i+1]
			}
			out = append(out, tiersync.Binding{TodoID: t.ID, Role: tiersync.RoleSupervisor, Machine: l.MachineID, Session: l.SessionID, Tier: tiers.Supervisor(workers).Tier})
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

// The web editor changes only the displayed profile and tier. The proposal checks
// the store revision again after catalog validation, without holding a lock over I/O.
func (s *Service) saveTierSettings(ctx context.Context, profile, tier string, version time.Time, policy *proto.ContextPolicy, speed *string, actor ProfileActor) (int, error) {
	ps, _, err := s.readModelProfiles(ctx)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	state, err := s.readModelProfileState(ctx)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	i := slices.IndexFunc(ps.Profiles, func(p ModelProfile) bool { return p.ID == profile })
	if i < 0 || state.Active != profile || !ps.Profiles[i].UpdatedAt.Equal(version) {
		return http.StatusConflict, approvalops.ErrStale
	}
	if row, ok := ps.Profiles[i].Tiers[tier]; !ok || proto.IsExternalLauncher(row.Launcher) {
		return http.StatusConflict, approvalops.ErrStale
	}
	edit := settings.TierEdit{Tier: tier, Profiles: []string{profile}, ContextPolicy: policy, Speed: speed}
	proposal, err := s.settingsTool.ProposeTierEdit(tierProfiles(ps.Profiles), ps.Revision, edit)
	if err != nil {
		return http.StatusBadRequest, err
	}
	if proposal.Unchanged() {
		return http.StatusOK, nil
	}
	if err := s.checkTierContext(ctx, proposal); err != nil {
		return http.StatusBadRequest, err
	}
	_, _, err = s.saveTierEdit(ctx, proposal, actor)
	if err == nil {
		return http.StatusOK, nil
	}
	if errors.Is(err, approvalops.ErrStale) {
		return http.StatusConflict, err
	}
	return http.StatusInternalServerError, err
}

func (s *Service) checkTierContext(ctx context.Context, proposal settings.TierProposal) error {
	return proposal.CheckContext(func(tier ModelTier) error {
		_, err := s.tierContext(ctx, tier)
		return err
	})
}

func (s *Service) saveTierEdit(ctx context.Context, proposal settings.TierProposal, actor ProfileActor) (result, active string, err error) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	ps, seeded, err := s.modelProfilesLocked(ctx)
	if err != nil {
		return "", "", err
	}
	now := time.Now().UTC()
	tiers := tierProfiles(ps.Profiles)
	changed, err := proposal.Apply(tiers, ps.Revision, now)
	if err != nil {
		return "", "", err
	}
	for i, p := range tiers {
		ps.Profiles[i].Tiers, ps.Profiles[i].UpdatedAt = p.Tiers, p.UpdatedAt
	}
	state, err := s.readModelProfileState(ctx)
	if err != nil {
		return "", "", err
	}
	if seeded {
		s.catalog.SeedProfile(&state)
	}
	state.Record(ModelProfileEvent{At: now, Action: "save", By: actor, Changed: changed})
	ps.Revision++
	if err := s.putModelProfileSettings(ctx, map[string]any{models.ProfilesKey: ps, models.ProfileStateKey: state}); err != nil {
		return "", "", err
	}
	s.ProfileChanged(ctx)
	return proposal.Result(tiers, state.Active), state.Active, nil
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
	return settings.FormatTiers(tierProfiles(ps.Profiles), state.Active), nil
}

// A receipt must not save template profiles during a dry run or before a failed edit.
func (s *Service) tierReceipt(ctx context.Context) (string, error) {
	ps, ok, err := s.readModelProfiles(ctx)
	if err != nil || !ok {
		return "", err
	}
	state, err := s.readModelProfileState(ctx)
	if err != nil {
		return "", err
	}
	return settings.FormatTiers(tierProfiles(ps.Profiles), state.Active), nil
}
