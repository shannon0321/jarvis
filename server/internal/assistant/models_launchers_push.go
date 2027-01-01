package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"sync"
	"time"

	pickercatalog "github.com/shannon0321/jarvis/server/internal/assistant/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- the nodes ----

// managedNodeCalls is the new-connection configuration callback: the providers in the machine's scope
// (launchers.catalog), or for a node from before the catalog the same with their secrets (launchers.managed). A failed
// read sends nothing.
func (s *Service) managedNodeCalls(ctx context.Context, machine string) []devicewire.NodeCall {
	if s.machinePending(ctx, machine) {
		return nil
	}
	s.models.mu.Lock()
	stored, err := s.readStoredLaunchers(ctx)
	var keys []machineKey
	if err == nil {
		keys, err = s.readMachineKeys(ctx)
	}
	s.models.mu.Unlock()
	if err != nil {
		s.logf("launchers: prepare node configuration: %v", err)
		return nil
	}
	if _, err := s.nodeLaunchers(stored); err != nil {
		s.logf("launchers: prepare node configuration: %v", err)
		return nil
	}
	catalog, legacy, err := s.nodeLaunchersFor(ctx, stored, keys, machine)
	if err != nil {
		s.logf("launchers: prepare node configuration: %v", err)
		return nil
	}
	c, err := json.Marshal(map[string]any{"launchers": catalog})
	if err != nil {
		return nil
	}
	l, err := json.Marshal(map[string]any{"launchers": legacy})
	if err != nil {
		return nil
	}
	return []devicewire.NodeCall{{MachineID: machine, Method: DeviceLaunchersCatalog, Params: c,
		Fallback: &devicewire.NodeCall{MachineID: machine, Method: DeviceLaunchersManaged, Params: l}}}
}

// nodeLaunchers opens every provider a node can run (only Messages direct API connections besides launchers): one that
// does not open holds every publication back (storeManagedLaunchers), as before scopes.
func (s *Service) nodeLaunchers(stored []storedLauncher) ([]proto.ManagedLauncher, error) {
	out := []proto.ManagedLauncher{}
	for _, l := range stored {
		if l.Kind == "api" && !messagesAPI(l.API) {
			continue
		}
		m, err := s.openStoredLauncher(l)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *Service) openStoredLauncher(l storedLauncher) (proto.ManagedLauncher, error) {
	m := l.ManagedLauncher
	m.BaseURL = m.LaunchBaseURL() // a node from before it normalized one stored with a trailing /v1 itself (#4886)
	var err error
	if m.APIKey, err = s.openKey(l.KeySealed); err != nil {
		return m, i18n.Err("assistant-models.err_key_decrypt")
	}
	if _, ok := extension.ReferenceOf(m.APIKey); ok {
		m.APIKey = "" // a reference: only openFor resolves it, for the computer that pulls it (launcher_secrets.go)
	}
	if m.Headers, err = s.openKey(l.HeadersSealed); err != nil {
		return m, i18n.Err("assistant-models.err_key_decrypt")
	}
	if m.Env, err = s.openKey(l.EnvSealed); err != nil {
		return m, i18n.Err("assistant-models.err_key_decrypt")
	}
	m.HasHeaders, m.HasEnv = m.Headers != "", m.Env != ""
	return m, nil
}

// pushManaged tells the online nodes (one machine when machine is not "") the providers in their scope; a node's
// new connection gets them right after it is configured (main.go's devices NodeCalls). Only this manager's own
// machines: the hub's devices.list has no other, and a new connection the hub says is another
// manager's gets no NodeCalls (internal/devices hubConnected). A computer waiting to be confirmed gets none
// (machine_trust.go; the hub does not list it either).
func (s *Service) pushManaged(ctx context.Context, machine string) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	stored, err := s.readStoredLaunchers(ctx)
	if err != nil {
		s.logf("launchers: read managed launchers: %v", err)
		return
	}
	keys, err := s.readMachineKeys(ctx)
	if err != nil {
		s.logf("launchers: read the computers' keys: %v", err)
		return
	}
	if _, err := s.nodeLaunchers(stored); err != nil {
		s.logf("launchers: prepare managed launchers: %v", err)
		return
	}
	s.pushNodeLaunchers(ctx, machine, stored, keys)
}

// pushNodeLaunchers publishes a confirmed snapshot while the caller holds models.mu.
func (s *Service) pushNodeLaunchers(ctx context.Context, machine string, stored []storedLauncher, keys []machineKey) {
	for _, d := range s.devices(ctx) {
		if !d.Online || (machine != "" && d.ID != machine) || s.machinePending(ctx, d.ID) {
			continue
		}
		s.giveNodeLaunchers(ctx, d.ID, stored, keys)
	}
}

// zshrcLaunchers is one machine's rc-file launchers, and how they came in (Sync.State "" before any ask).
type zshrcLaunchers struct {
	MachineID string
	Launchers launcherList
	Sync      LauncherSync
	// ClaudeVersion: Claude Code's version there, as the hub knows it ("" when it has none or never said).
	ClaudeVersion string
}

// launcherSyncMetadata is the last persisted answer's shell, rc file and time, before a new answer's state is known.
func launcherSyncMetadata(m launcherMeta) LauncherSync {
	state := LauncherSync{Shell: m.Shell, RCFile: cmp.Or(m.RCFile, defaultRCFile)}
	if m.Excluded {
		state.scope = launcherExcluded
	}
	if at := m.SyncedAt; !at.IsZero() {
		state.SyncedAt = &at
	}
	return state
}

func launcherMetadata(states map[string]LauncherSync) map[string]launcherMeta {
	meta := make(map[string]launcherMeta, len(states))
	for id, state := range states {
		m := launcherMeta{Shell: state.Shell, RCFile: state.RCFile, Excluded: state.scope != launcherIncluded}
		if state.SyncedAt != nil {
			m.SyncedAt = *state.SyncedAt
		} else if !m.Excluded {
			continue
		}
		meta[id] = m
	}
	return meta
}

func (st *modelsState) cachedLaunchers() (map[string]launcherList, map[string]LauncherSync) {
	st.zshrcMu.Lock()
	defer st.zshrcMu.Unlock()
	return st.zshrc, st.zshrcSync
}

// Restore both halves under the same writer lock used to commit refreshes.
func (s *Service) restoreLauncherSnapshot(ctx context.Context) error {
	st := &s.models
	st.zshrcWrite.Lock()
	defer st.zshrcWrite.Unlock()
	if seen, states := st.cachedLaunchers(); seen != nil || states != nil {
		return nil
	}
	store := s.store()
	if store == nil {
		return nil
	}
	seen := map[string]launcherList{}
	found, err := store.Setting(ctx, launchersZshrcKey, &seen)
	if err != nil {
		return err
	}
	var meta map[string]launcherMeta
	foundMeta, err := store.Setting(ctx, launchersMetaKey, &meta)
	if err != nil || !found && !foundMeta {
		return err
	}
	states := make(map[string]LauncherSync, len(meta))
	for id, m := range meta {
		states[id] = launcherSyncMetadata(m)
	}
	st.zshrcMu.Lock()
	st.zshrc, st.zshrcSync = seen, states
	st.zshrcMu.Unlock()
	return nil
}

// A routing ID in hello may be an absorbed alias. Only a positive inventory entry
// can reverse an explicit exclusion or absence from a complete inventory.
func (s *Service) launcherDevices(ctx context.Context) []Device {
	var listed struct {
		Devices  []Device `json:"devices"`
		Complete bool     `json:"complete"`
		Others   []string `json:"others"`
	}
	if err := s.call(ctx, DeviceAll, DeviceDevicesList, map[string]any{}, &listed); err != nil {
		s.logf("assistant: devices: %v", err)
	}
	seen, states := s.models.cachedLaunchers()
	// Record membership before the first scan leaves. A complete inventory also
	// covers in-flight machines and older lists saved without sync metadata.
	members := make(map[string]launcherScope, len(listed.Devices)+len(listed.Others))
	if listed.Complete {
		for id := range states {
			members[id] = launcherExcluded
		}
		for id := range seen {
			members[id] = launcherExcluded
		}
	}
	for _, d := range listed.Devices {
		members[d.ID] = launcherIncluded
	}
	for _, id := range listed.Others {
		members[id] = launcherExcluded
	}
	changes := map[string]launcherScope{}
	for id, scope := range members {
		state, known := states[id]
		if !known && scope == launcherExcluded && seen[id] == nil {
			continue // No local scan or cached list belongs to this ID.
		}
		if !known || state.scope != scope {
			changes[id] = scope
		}
	}
	if len(changes) > 0 {
		s.recordLauncherScope(ctx, changes)
	}
	if listed.Complete || len(seen) == 0 {
		return listed.Devices
	}
	for _, id := range s.hello(ctx).Assistant.Machines {
		if _, reported := members[id]; !reported && seen[id] != nil {
			listed.Devices = append(listed.Devices, Device{ID: id, Name: id})
		}
	}
	return listed.Devices
}

func (s *Service) recordLauncherScope(ctx context.Context, changes map[string]launcherScope) {
	st := &s.models
	st.zshrcWrite.Lock()
	defer st.zshrcWrite.Unlock()
	_, current := st.cachedLaunchers()
	states := make(map[string]LauncherSync, len(current))
	maps.Copy(states, current)
	persist := false
	for id, scope := range changes {
		state := states[id]
		persist = persist || state.scope != scope
		state.scope = scope
		states[id] = state
	}
	if store := s.store(); persist && store != nil {
		if err := store.PutSetting(ctx, launchersMetaKey, launcherMetadata(states)); err != nil {
			s.logf("launchers: save inventory exclusions: %v", err)
			// Keep denials effective but unacknowledged. An identical inventory
			// must retry, and a failed re-entry cannot grant access.
			for id, scope := range changes {
				state := current[id]
				if scope == launcherExcluded {
					state.scope = launcherExclusionPending
				}
				states[id] = state
			}
		}
	}
	st.zshrcMu.Lock()
	st.zshrcSync = states
	st.zshrcMu.Unlock()
}

func zshrcLauncherSnapshot(devices []Device, seen map[string]launcherList, states map[string]LauncherSync) []zshrcLaunchers {
	out := make([]zshrcLaunchers, 0, len(devices))
	for _, d := range devices {
		state := states[d.ID]
		if state.scope != launcherIncluded {
			continue
		}
		state.Machine, state.Name = d.ID, d.Name
		if !d.Online {
			state.State, state.Error = "offline", ""
		}
		out = append(out, zshrcLaunchers{MachineID: d.ID, Launchers: seen[d.ID], Sync: state, ClaudeVersion: d.ClaudeVersion})
	}
	return out
}

// zshrcLaunchersLastSeen answers the persisted snapshot without asking a node, and whether one existed.
// The current roster supplies connectivity independently of the last successful scan.
func (s *Service) zshrcLaunchersLastSeen(ctx context.Context) ([]zshrcLaunchers, bool) {
	if seen, _ := s.models.cachedLaunchers(); seen == nil {
		if err := s.restoreLauncherSnapshot(ctx); err != nil {
			s.logf("launchers: restore snapshot: %v", err)
			return nil, false
		}
	}
	devices := s.launcherDevices(ctx)
	seen, states := s.models.cachedLaunchers()
	return zshrcLauncherSnapshot(devices, seen, states), seen != nil
}

// refreshZshrcLaunchers runs one bounded refresh behind the request; its result is visible to a later read.
func (s *Service) refreshZshrcLaunchers(ctx context.Context, only ...string) {
	st := &s.models
	st.zshrcMu.Lock()
	if st.zshrcRefreshing {
		st.zshrcMu.Unlock()
		return
	}
	st.zshrcRefreshing = true
	st.zshrcMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), launcherSyncTimeout+5*time.Second)
		defer cancel()
		defer func() {
			st.zshrcMu.Lock()
			again := st.zshrcRefreshAgain
			st.zshrcRefreshing, st.zshrcRefreshAgain = false, false
			st.zshrcMu.Unlock()
			if again {
				s.refreshZshrcLaunchers(ctx)
			}
		}()
		s.zshrcLaunchers(ctx, true, only...)
	}()
}

// zshrcLaunchers is every machine's rc-file launchers (~/.zshrc, ~/.bashrc) in the machines' order: as last seen (an
// offline one's from the last time, kept in settings launchers.zshrc), or asked of the online nodes again first
// (refresh, or nothing seen since the assistant started; the node caches a minute). Each machine gets
// launcherSyncTimeout, and its Sync says whether its list came in now.
func (s *Service) zshrcLaunchers(ctx context.Context, refresh bool, only ...string) []zshrcLaunchers {
	if seen, _ := s.models.cachedLaunchers(); seen == nil {
		if err := s.restoreLauncherSnapshot(ctx); err != nil {
			s.logf("launchers: restore snapshot: %v", err)
			return nil
		}
		refresh = true
	}
	devices := s.launcherDevices(ctx)
	if !refresh {
		seen, states := s.models.cachedLaunchers()
		return zshrcLauncherSnapshot(devices, seen, states)
	}

	var wg sync.WaitGroup
	scans := make([]launcherScan, len(devices))
	for i, d := range devices {
		if len(only) > 0 && only[0] != "" && d.ID != only[0] {
			continue
		}
		s.refreshExternalDirectory(ctx, d, false) // enabled sources do not queue behind a slow login shell
		wg.Go(func() {
			res, err := s.listLaunchers(ctx, d)
			scans[i] = launcherScan{d.ID, res, time.Now(), err}
		})
	}
	wg.Wait()
	seen, states := s.commitLauncherScans(ctx, scans)
	return zshrcLauncherSnapshot(devices, seen, states)
}

type launcherScan struct {
	machine string
	list    launcherListing
	at      time.Time
	err     error
}

// A scan owns only its machine's ordinary launchers. Merge after the node calls so
// concurrent machines and external sources keep their latest committed answers.
func (s *Service) commitLauncherScans(ctx context.Context, scans []launcherScan) (map[string]launcherList, map[string]LauncherSync) {
	st := &s.models
	st.zshrcWrite.Lock()
	defer st.zshrcWrite.Unlock()

	current, previous := st.cachedLaunchers()
	seen := make(map[string]launcherList, len(current))
	states := make(map[string]LauncherSync, len(previous))
	maps.Copy(seen, current)
	maps.Copy(states, previous)
	changed := false
	for _, scan := range scans {
		id := scan.machine
		if id == "" {
			continue
		}
		state := states[id]
		if state.scope != launcherIncluded {
			continue // The inventory excluded this machine while its scan was in flight.
		}
		if scan.err != nil {
			state.State, state.Error = pickercatalog.LauncherSyncState(ctx, scan.err)
		} else {
			seen[id] = mergeLauncherSource(seen[id], scan.list.Launchers, false)
			state = launcherSyncMetadata(launcherMeta{Shell: scan.list.Shell, RCFile: scan.list.RCFile, SyncedAt: scan.at})
			state.State = "ok"
			changed = true
		}
		states[id] = state
	}
	if store := s.store(); changed && store != nil {
		if err := putLauncherSettings(ctx, store, map[string]any{launchersZshrcKey: seen, launchersMetaKey: launcherMetadata(states)}); err != nil {
			s.logf("launchers: save snapshot: %v", err)
			// The caller can use the node replies, but the shared cache stays at the last commit.
			return seen, states
		}
	}
	st.zshrcMu.Lock()
	st.zshrc, st.zshrcSync = seen, states
	st.zshrcMu.Unlock()
	return seen, states
}
