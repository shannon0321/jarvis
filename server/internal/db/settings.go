package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/pgjson"
)

// ---- settings ----

// Each side has its own settings: the hub's in hub_settings, a manager's in settings.
// A database opened for the hub alone reads and writes the hub's; one opened for a manager (or for both, in tests)
// the manager's. Neither side reads the other's keys: what one needs of the other comes over the bus.

// hubKeys are the hub's settings keys from before hub_settings (migrations/hub/0421_hub_settings.sql copies them
// once), and hubKeyPrefixes the families of them. On a database shared with the default manager they are kept in
// settings too, for a hub build from before: every write of one goes through PutSetting / TakeSetting (CompareSetting
// does not keep them there; the hub uses it for none).
var (
	hubKeys = []string{"hub_id", "user_locale", "look", "hub_update", "hub.event_log", "hub.assistant_profile",
		"hub.extensions_report", "managers.default", "managers.machines", "sessions.deleted", "persona_tiers", "pins",
		"mutes", "mesh.epoch", "mesh.records"}
	hubKeyPrefixes = []string{"codex_inventory/"}
)

// isHubKey: key is one of the hub's from before hub_settings.
func isHubKey(key string) bool {
	if slices.Contains(hubKeys, key) {
		return true
	}
	for _, p := range hubKeyPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// settingsTable is the table Setting and the rest use: hub_settings for the hub's database, settings otherwise.
func (d *DB) settingsTable() string {
	if d.sets == HubSet {
		return "hub_settings"
	}
	return "settings"
}

// Setting decodes the value stored under key into out; it reports false when the key is unset.
func (d *DB) Setting(ctx context.Context, key string, out any) (bool, error) {
	var raw []byte
	err := d.pool.QueryRow(ctx, `SELECT value FROM `+d.settingsTable()+` WHERE key = $1`, key).Scan(&raw)
	if errors.Is(err, ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

// SettingsPrefix returns the raw values of every key under prefix. Callers that migrate a whole family use this
// instead of a catalog, so dormant and unknown records are not skipped.
func (d *DB) SettingsPrefix(ctx context.Context, prefix string) (map[string]json.RawMessage, error) {
	const limit = 100000
	rows, err := d.pool.Query(ctx, `SELECT key, value FROM `+d.settingsTable()+` WHERE substr(key,1,length($1))=$1 LIMIT $2`, prefix, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]json.RawMessage{}
	for rows.Next() {
		if len(values) == limit {
			return nil, fmt.Errorf("settings prefix %q has more than %d keys", prefix, limit)
		}
		var key string
		var raw json.RawMessage
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		values[key] = raw
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// marshalSetting encodes the value of setting key; jsonb refuses a NUL character anywhere in a document, and the error
// names the key instead of the database's "unsupported Unicode escape sequence" (see pgjson).
func marshalSetting(key string, v any) (json.RawMessage, error) {
	raw, err := pgjson.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("setting %q: %w", key, err)
	}
	return raw, nil
}

func (d *DB) PutSetting(ctx context.Context, key string, v any) error {
	raw, err := marshalSetting(key, v)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `INSERT INTO `+d.settingsTable()+` (key, value, updated_at)
		VALUES ($1, $2, persona_now()) ON CONFLICT (key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, raw)
	return err
}

// PutSettings writes several settings in one transaction: all of them or none (a model profile's switch writes the
// categories it sets, the launchers and what it replaced together). Only keys of this
// database's own: a hub key, kept for an older hub too, goes through PutSetting.
func (d *DB) PutSettings(ctx context.Context, values map[string]any) error {
	keys, raws, err := encodeSettings(values)
	if err != nil {
		return err
	}
	return d.Transaction(ctx, func(tx *Tx) error {
		return putSettings(ctx, tx, d.settingsTable(), keys, raws)
	})
}

func encodeSettings(values map[string]any) ([]string, []json.RawMessage, error) {
	keys := slices.Sorted(maps.Keys(values)) // one lock order
	raws := make([]json.RawMessage, len(keys))
	for i, key := range keys {
		if isHubKey(key) {
			return nil, nil, fmt.Errorf("put settings: %s is a hub key", key)
		}
		raw, err := marshalSetting(key, values[key])
		if err != nil {
			return nil, nil, err
		}
		raws[i] = raw
	}
	return keys, raws, nil
}

func putSettings(ctx context.Context, q execer, table string, keys []string, raws []json.RawMessage) error {
	for i, key := range keys {
		if _, err := q.Exec(ctx, `INSERT INTO `+table+` (key, value, updated_at) VALUES ($1, $2, persona_now())
			ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = persona_now()`, key, raws[i]); err != nil {
			return err
		}
	}
	return nil
}

// execer is a pool or a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (Result, error)
}

// TakeSetting is Setting that also removes the key, in one statement: a value meant to be read once (the event log a
// stopping hub hands to the next one) is never read twice.
func (d *DB) TakeSetting(ctx context.Context, key string, out any) (bool, error) {
	var raw []byte
	err := d.pool.writeRow(ctx, `DELETE FROM `+d.settingsTable()+` WHERE key = $1 RETURNING value`, key).Scan(&raw)
	if errors.Is(err, ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

// CompareSetting atomically replaces a versioned setting without losing another writer's update.
// A cleared binding keeps its revision, so restoring defaults does not reset concurrency history.
func (d *DB) CompareSetting(ctx context.Context, key string, revision int64, value any) (bool, error) {
	raw, err := marshalSetting(key, value)
	if err != nil {
		return false, err
	}
	table := d.settingsTable()
	tag, err := d.pool.Exec(ctx, `INSERT INTO `+table+` AS s (key, value, updated_at)
		SELECT $1, $2, persona_now() WHERE $3 = 0
		ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = persona_now()
		WHERE COALESCE((s.value->>'revision'), 0) = $3`, key, raw, revision)
	if revision != 0 && err == nil && tag.RowsAffected() == 0 {
		tag, err = d.pool.Exec(ctx, `UPDATE `+table+` SET value = $2, updated_at = persona_now()
			WHERE key = $1 AND COALESCE((value->>'revision'), 0) = $3`, key, raw, revision)
	}
	return tag.RowsAffected() == 1, err
}

// PutSettingIfUnset migrates a legacy client preference without overwriting a
// concurrent explicit choice. The unique key arbitrates across manager processes.
func (d *DB) PutSettingIfUnset(ctx context.Context, key string, value any) error {
	raw, err := marshalSetting(key, value)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `INSERT INTO `+d.settingsTable()+` (key, value, updated_at)
 VALUES ($1, $2, persona_now()) ON CONFLICT (key) DO NOTHING`, key, raw)
	return err
}

func (d *DB) LoadConditions(ctx context.Context) (json.RawMessage, error) {
	var state string
	if err := d.QueryRow(ctx, "SELECT coalesce((SELECT state FROM assistant_conditions WHERE singleton = 1), '{}')").Scan(&state); err != nil {
		return nil, err
	}
	return json.RawMessage(state), nil
}

func (d *DB) SaveConditions(ctx context.Context, state json.RawMessage) error {
	_, err := d.Exec(ctx, "INSERT INTO assistant_conditions (singleton, state) VALUES (1, ?) ON CONFLICT (singleton) DO UPDATE SET state = excluded.state", string(state))
	return err
}
