package models

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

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
	if combined != nil {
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
