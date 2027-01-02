package models

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	ManagedLaunchersKey = "launchers.managed"
	MachineKeysKey      = "launchers.machine_keys"
	HiddenLaunchersKey  = "launchers.hidden" // []string: rc-file and PATH launcher names hidden in Persona
)

type LauncherPublication interface {
	ValidateLaunchers([]StoredLauncher, []MachineKey) error
	PublishLaunchers(context.Context, []StoredLauncher, []MachineKey)
}

// LauncherWrites describes a checked snapshot and the machine-key setting when it changed.
type LauncherWrites struct {
	Launchers   []StoredLauncher
	Keys        []MachineKey
	KeysChanged bool
}

// CommitLaunchers saves the snapshot before publishing it. Unreadable credentials defer publication so an unrelated
// corrupt record cannot prevent repair. A combined write can include other settings in the same transaction.
func (d *Domain) CommitLaunchers(ctx context.Context, list []StoredLauncher, old, keys []MachineKey, combined func(context.Context, LauncherWrites) error) error {
	publicationErr := d.publication.ValidateLaunchers(list, keys)
	if keys == nil {
		keys = []MachineKey{}
	}
	writes := LauncherWrites{Launchers: list, Keys: keys, KeysChanged: !slices.Equal(old, keys)}
	if es := d.endpointStore(); es != nil {
		st := d.store()
		if err := d.ensureMigrated(ctx, st, es); err != nil {
			return err
		}
		if err := d.commitNormalizedLaunchers(ctx, es, writes, combined); err != nil {
			return err
		}
	} else if combined != nil {
		if err := combined(ctx, writes); err != nil {
			return err
		}
	} else {
		store := d.store()
		if store == nil {
			return errors.New("no database")
		}
		if writes.KeysChanged {
			if err := store.PutSetting(ctx, MachineKeysKey, keys); err != nil {
				return err
			}
		}
		if err := store.PutSetting(ctx, ManagedLaunchersKey, list); err != nil {
			return err
		}
	}
	if publicationErr != nil {
		d.logf("launchers: saved providers; node publication deferred: %v", publicationErr)
		return nil
	}
	d.publication.PublishLaunchers(ctx, list, keys)
	return nil
}

func (d *Domain) commitNormalizedLaunchers(ctx context.Context, es EndpointStore, writes LauncherWrites, combined func(context.Context, LauncherWrites) error) error {
	// Load existing endpoints so multi-protocol ProtocolRoutes and standalone endpoints are preserved across saves.
	existingRows, err := es.ListProviderEndpoints(ctx)
	if err != nil {
		return err
	}
	existingByID := make(map[string]StoredEndpoint, len(existingRows))
	for _, r := range existingRows {
		existingByID[r.ID] = storedEndpointFromRow(r)
	}
	epsByID := make(map[string]managerstore.ProviderEndpointRow, len(writes.Launchers))
	epOrder := make([]string, 0, len(writes.Launchers))
	bindings := make([]managerstore.HarnessBindingRow, 0, len(writes.Launchers))
	for _, l := range writes.Launchers {
		ep, b := SplitStoredLauncher(l)
		if prev, ok := existingByID[ep.ID]; ok {
			if len(prev.ProtocolRoutes) > 0 {
				ep.ProtocolRoutes = maps.Clone(prev.ProtocolRoutes)
			}
			// When a second binding shares an existing endpoint and carries a different protocol URL, keep the
			// endpoint's canonical BaseURL and record the protocol-specific route without clobbering sibling bindings.
			if prev.BaseURL != "" && ep.BaseURL != "" && prev.BaseURL != ep.BaseURL && prev.Protocol != "" && ep.Protocol != "" && prev.Protocol != ep.Protocol {
				if ep.ProtocolRoutes == nil {
					ep.ProtocolRoutes = map[proto.ProtocolID]string{}
				}
				ep.ProtocolRoutes[ep.Protocol] = ep.BaseURL
				ep.BaseURL = prev.BaseURL
				ep.Protocol = prev.Protocol
			}
		}
		if _, seen := epsByID[ep.ID]; !seen {
			epOrder = append(epOrder, ep.ID)
		}
		epsByID[ep.ID] = storedEndpointToRow(ep)
		bindings = append(bindings, storedBindingToRow(b))
	}
	eps := make([]managerstore.ProviderEndpointRow, 0, len(epOrder))
	for _, id := range epOrder {
		eps = append(eps, epsByID[id])
	}
	extra := map[string]any{EndpointMigrationKey: true}
	if writes.KeysChanged {
		extra[MachineKeysKey] = writes.Keys
	}
	if err := es.SyncProviderEndpointsAndBindings(ctx, eps, bindings, true, extra); err != nil {
		return err
	}
	if combined != nil {
		// Commit any companion settings (e.g. tier alias migration or hidden list) atomically via caller callback.
		return combined(ctx, writes)
	}
	return nil
}

func KeepLauncherKeys(list []StoredLauncher, keys []MachineKey) []MachineKey {
	return slices.DeleteFunc(slices.Clone(keys), func(k MachineKey) bool {
		return !slices.ContainsFunc(list, func(l StoredLauncher) bool { return l.Name == k.Launcher })
	})
}

var ErrManagedLaunchersRead = errors.New("managed provider configuration unavailable")

// readStoredLaunchers preserves every raw sealed record for mutation decisions. A missing setting is empty;
// storage and JSON failures abort the operation. Decryption belongs to consumers that need credentials,
// so an explicitly replaced or removed corrupt credential remains repairable.
func (d *Domain) ReadStoredLaunchers(ctx context.Context) (list []StoredLauncher, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrManagedLaunchersRead, err)
		}
	}()
	st := d.store()
	if st == nil {
		return nil, i18n.Err("assistant-models.err_no_database")
	}
	if es := d.endpointStore(); es != nil {
		if err := d.ensureMigrated(ctx, st, es); err != nil {
			return nil, err
		}
		epRows, err := es.ListProviderEndpoints(ctx)
		if err != nil {
			return nil, err
		}
		bRows, err := es.ListHarnessBindings(ctx)
		if err != nil {
			return nil, err
		}
		epByID := make(map[string]StoredEndpoint, len(epRows))
		for _, r := range epRows {
			epByID[r.ID] = storedEndpointFromRow(r)
		}
		out := make([]StoredLauncher, 0, len(bRows))
		for _, br := range bRows {
			b := storedBindingFromRow(br)
			ep := epByID[b.EndpointID]
			out = append(out, CompileStoredLauncher(ep, b))
		}
		return out, nil
	}
	if _, err := st.Setting(ctx, ManagedLaunchersKey, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// readMachineKeys is every provider's keys for single computers; a failed read fails the operation.
func (d *Domain) ReadMachineKeys(ctx context.Context) ([]MachineKey, error) {
	st := d.store()
	if st == nil {
		return nil, i18n.Err("assistant-models.err_no_database")
	}
	var list []MachineKey
	if _, err := st.Setting(ctx, MachineKeysKey, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// ReadHiddenLaunchers reads launchers.hidden from the store itself (never a request's memo) for a change to it, made
// under the models lock so no other hide or restore is lost; a failed read fails the change instead of emptying the list.
func (d *Domain) ReadHiddenLaunchers(ctx context.Context) ([]string, error) {
	st := d.store()
	if st == nil {
		return nil, i18n.Err("assistant-models.err_no_database")
	}
	var list []string
	_, err := st.Setting(ctx, HiddenLaunchersKey, &list)
	return list, err
}

// HideLauncher takes an rc-file or PATH launcher out of Persona's pickers (DELETE /api/v1/launchers/{name} of one
// Persona does not manage); the caller holds the models lock.
func (d *Domain) HideLauncher(ctx context.Context, name string) error {
	hidden, err := d.ReadHiddenLaunchers(ctx)
	if err != nil || slices.Contains(hidden, name) {
		return err
	}
	return d.store().PutSetting(ctx, HiddenLaunchersKey, append(hidden, name))
}

// RestoreLauncher shows a hidden rc-file or PATH launcher again (POST /api/v1/launchers/{name}/restore and the
// settings tool's restore); false when it was not hidden. lock is the models lock: launchers.hidden changes one at a
// time (the import, hiding, restoring).
func (d *Domain) RestoreLauncher(ctx context.Context, lock sync.Locker, name string) (bool, error) {
	lock.Lock()
	defer lock.Unlock()
	hidden, err := d.ReadHiddenLaunchers(ctx)
	if err != nil || !slices.Contains(hidden, name) {
		return false, err
	}
	return true, d.store().PutSetting(ctx, HiddenLaunchersKey, slices.DeleteFunc(hidden, func(n string) bool { return n == name }))
}

// A discovered command has no managed record. Its preference stays in Persona.
func (d *Domain) LocalSpeed(ctx context.Context, name string) string {
	var speed string
	if st := d.store(); st != nil {
		_, _ = st.Setting(ctx, "launchers.speed."+name, &speed)
	}
	return speed
}

func (d *Domain) SetLocalSpeed(ctx context.Context, c LauncherControl, name, machine, speed string) error {
	_, catalog, err := c.LocalModels(ctx, name, machine)
	if err != nil {
		return err
	}
	_, row := matchSelection(catalog.Models, "", false, false)
	if speed != "" && (!proto.ValidSpeed(speed) || !slices.Contains(row.Speeds, speed)) {
		return i18n.Err("assistant-models.err_speed")
	}
	st := d.store()
	if st == nil {
		return i18n.Err("assistant-models.err_no_database")
	}
	return st.PutSetting(ctx, "launchers.speed."+name, speed)
}
