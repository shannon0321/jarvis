package assistant

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/ai"
	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type launcherInput = models.LauncherInput

var errNoPreset = i18n.Err("assistant-models_launchers.err_no_preset")

// checkVia: only a direct API connection sends through a computer, and only through one of this manager's: another
// manager's machines are not its to call (hub ownership.go).
func (s *Service) checkVia(in launcherInput) error {
	id := ""
	if in.ViaMachine != nil {
		id = strings.TrimSpace(*in.ViaMachine)
	}
	if id == "" {
		return nil
	}
	if in.Kind != "api" {
		return i18n.Err("assistant-models_launchers.err_via_kind")
	}
	if s.devs == nil || !s.devs.Has(id) {
		return errViaMachine(id)
	}
	return nil
}

func errViaMachine(id string) error {
	return i18n.Err("assistant-models_launchers.err_via_machine", i18n.Args{"machine": strconv.Quote(id)})
}

// saveLauncher stores in (over old on an update) and tells the nodes.
func (s *Service) saveLauncher(ctx context.Context, in launcherInput, old *storedLauncher) (storedLauncher, error) {
	if proto.IsExternalLauncher(in.Name) {
		return storedLauncher{}, i18n.Err("external-adapter.purpose_unsupported")
	}
	in = in.Normalized()
	if in.EndpointID != "" && in.BaseEndpoint == nil && (old == nil || in.EndpointID != cmp.Or(old.EndpointID, models.DefaultEndpointID(old.Name))) {
		ep, err := s.catalog.ReadEndpoint(ctx, in.EndpointID)
		if err != nil {
			return storedLauncher{}, err
		}
		if ep == nil {
			return storedLauncher{}, &proto.ValidationError{
				Code: "validation_failed",
				Issues: []proto.ValidationIssue{{
					Field:   "endpoint_id",
					Code:    "endpoint_not_found",
					Message: "Provider endpoint " + strconv.Quote(in.EndpointID) + " does not exist.",
				}},
			}
		}
		in.BaseEndpoint = ep
	}
	var l storedLauncher
	if in.EditsContext() {
		// The Node can pull the saved provider while it reads the catalog. Resolve the proposal before locking writes.
		list, err := s.readStoredLaunchers(ctx)
		if err != nil {
			return storedLauncher{}, err
		}
		old, err = in.Previous(list, old != nil)
		if err != nil {
			return storedLauncher{}, err
		}
		l, err = s.catalog.PrepareLauncher(in, old, s.sealKey)
		if err != nil {
			return l, err
		}
		if err := s.checkLauncherContext(ctx, in, old, l); err != nil {
			return storedLauncher{}, err
		}
		if old != nil {
			in.ExpectedRevision = old.Revision()
		}
	}
	s.models.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.models.mu.Unlock()
		}
	}()
	list, err := s.readStoredLaunchers(ctx)
	if err != nil {
		return storedLauncher{}, err
	}
	old, err = in.Previous(list, old != nil)
	if err != nil {
		return storedLauncher{}, err
	}
	if !in.EditsContext() {
		l, err = s.catalog.PrepareLauncher(in, old, s.sealKey)
		if err != nil {
			return l, err
		}
	}
	keys, err := s.readMachineKeys(ctx)
	if err != nil {
		return storedLauncher{}, err
	}
	newKeys, _, err := models.UpdateMachineKeys(s.sealKey, keys, l.Name, in.MachineKeys, in.MachineKeyReferences, in.MachineRefsSealed)
	if err != nil {
		return storedLauncher{}, err
	}
	var migrated map[string]any
	if old != nil && l.Kind == "api" && proto.NormalizeProtocolID(l.API) == proto.ProtocolOpenAIChat {
		// This save can change the fallback provider. Clone so old still points at the pre-save list.
		candidate := slices.Clone(list)
		i := slices.IndexFunc(candidate, func(x storedLauncher) bool { return x.Name == old.Name })
		candidate[i] = l
		migrated, err = s.migrateTierAliases(withManagedSnapshot(ctx, candidate), *old, &l)
		if err != nil {
			return storedLauncher{}, err
		}
	}
	if i := slices.IndexFunc(list, func(x storedLauncher) bool { return x.Name == l.Name }); i >= 0 {
		list[i] = l
	} else {
		list = append(list, l)
	}
	if err := s.storeManagedWithKeys(ctx, list, keys, newKeys, migrated); err != nil {
		return l, err
	}
	ai.ResetGatesForBase(l.API, l.BaseURL)
	ai.ResetGatesForLauncher(l.Name)
	if old != nil && old.BaseURL != l.BaseURL {
		ai.ResetGatesForBase(old.API, old.BaseURL)
	}
	s.models.mu.Unlock()
	locked = false
	if old != nil && launcherSetupChanged(*old, l) {
		s.forgetLauncherFailures(ctx, l.Name)
	}
	return l, nil
}

// storeManagedLaunchers commits the complete raw snapshot under models.mu and publishes it when its
// node credentials can be opened. An unrelated corrupt credential defers publication without discarding
// readable records or preventing repair. A post-commit read failure cannot clear the nodes' providers.
func (s *Service) storeManagedLaunchers(ctx context.Context, list []storedLauncher) error {
	return s.storeManagedAnd(ctx, list, nil)
}

// errNoSettingsBatch: the store writes one setting at a time, so storeManagedAnd wrote nothing.
var errNoSettingsBatch = errors.New("the store cannot write several settings in one transaction")

func putLauncherSettings(ctx context.Context, store Store, writes map[string]any) error {
	batch, ok := store.(interface {
		PutSettings(context.Context, map[string]any) error
	})
	if !ok {
		return errNoSettingsBatch
	}
	return batch.PutSettings(ctx, writes)
}

// storeManagedAnd is storeManagedLaunchers that also writes more (other settings) in the same transaction: all of it
// or nothing. A store that cannot is errNoSettingsBatch, nothing written.
func (s *Service) storeManagedAnd(ctx context.Context, list []storedLauncher, more map[string]any) error {
	keys, err := s.readMachineKeys(ctx)
	if err != nil {
		return err
	}
	return s.storeManagedWithKeys(ctx, list, keys, models.KeepLauncherKeys(list, keys), more)
}

// storeManagedWithKeys coordinates atomic writes that also change profiles or hidden aliases.
func (s *Service) storeManagedWithKeys(ctx context.Context, list []storedLauncher, old, keys []machineKey, more map[string]any) error {
	var combined func(context.Context, models.LauncherWrites) error
	if len(more) > 0 {
		combined = func(ctx context.Context, changes models.LauncherWrites) error {
			writes := maps.Clone(more)
			writes[launchersManagedKey] = changes.Launchers
			if changes.KeysChanged {
				writes[launchersMachineKeysKey] = changes.Keys
			}
			return putLauncherSettings(ctx, s.store(), writes)
		}
	}
	return s.catalog.CommitLaunchersWithSettings(ctx, list, old, keys, more, combined)
}

type launcherPublication struct{ s *Service }

func (p launcherPublication) ValidateLaunchers(list []models.StoredLauncher, keys []models.MachineKey) error {
	if _, err := p.s.nodeLaunchers(list); err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := p.s.openKey(k.KeySealed); err != nil {
			return i18n.Err("assistant-models.err_key_decrypt")
		}
	}
	return nil
}

func (p launcherPublication) PublishLaunchers(ctx context.Context, list []models.StoredLauncher, keys []models.MachineKey) {
	p.s.pushNodeLaunchers(ctx, "", list, keys)
}

// deleteLauncher checks references and commits under the same lock as saves.
// Only the Web route (no expected revision) can hide an unmanaged launcher.
func (s *Service) deleteLauncher(ctx context.Context, name, revision string) (bool, int, error) {
	s.models.mu.Lock()
	list, err := s.readStoredLaunchers(ctx)
	if err != nil {
		s.models.mu.Unlock()
		return false, 500, err
	}
	i := slices.IndexFunc(list, func(l storedLauncher) bool { return l.Name == name })
	if revision != "" && (i < 0 || list[i].Revision() != revision) {
		s.models.mu.Unlock()
		return false, 409, approvalops.ErrStale
	}
	if i < 0 {
		err := s.catalog.HideLauncher(ctx, name)
		s.models.mu.Unlock()
		return false, 500, err
	}
	uses, err := s.providerModelUses(withManagedSnapshot(ctx, list), launcherProvider(name))
	if err == nil && len(uses) == 0 {
		err = s.storeManagedLaunchers(ctx, slices.Delete(list, i, i+1))
	}
	s.models.mu.Unlock()
	if err != nil {
		return false, 500, err
	}
	if len(uses) > 0 {
		return false, 409, i18n.Err("assistant-models_launchers.err_in_use", i18n.Args{"uses": strings.Join(uses, i18n.T(s.requestCtxLang(ctx), "assistant-models_launchers.list_sep"))})
	}
	s.forgetLauncherSecrets(name)
	return true, 200, nil
}

func (s *Service) validateLauncher(ctx context.Context, in launcherInput) error {
	if err := in.Check(); err != nil {
		return err
	}
	if err := s.checkScope(ctx, in.ScopeInput); err != nil {
		return err
	}
	return s.checkVia(in)
}

func (s *Service) checkLauncherContext(ctx context.Context, in launcherInput, old *storedLauncher, proposed storedLauncher) error {
	return in.CheckContext(proposed, func() proto.LauncherModels {
		if old == nil || !proposed.SameContextCatalog(*old) || len(in.MachineKeys)+len(in.MachineKeyReferences) != 0 {
			return proto.LauncherModels{}
		}
		ctx, cancel := context.WithTimeout(ctx, modelcatalog.ManagerReadTimeout)
		defer cancel()
		var usable []string
		for _, d := range s.devices(ctx) {
			if d.Online && s.nodeContextPolicy(d.ID) && s.usableOnAsking(ctx, *old, d.ID, false) && s.usableOnAsking(ctx, proposed, d.ID, false) {
				usable = append(usable, d.ID)
			}
		}
		machine, ok := s.pickMachine(ctx, usable, "")
		if !ok {
			return proto.LauncherModels{}
		}
		// This existing Node read supplies the current catalog fingerprint without the picker's last-seen fallback.
		catalog, err := s.launcherModelRows(ctx, machine, proposed.Name, false)
		if err != nil || catalog.Agent != proposed.AgentType() {
			return proto.LauncherModels{}
		}
		return catalog
	})
}
