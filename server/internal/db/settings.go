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

// IsHubKey reports whether key is one of the hub's settings keys from before hub_settings.
func IsHubKey(key string) bool {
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

// SettingsTable is the table Setting and the rest use: hub_settings for the hub's database, settings otherwise.
func (d *DB) SettingsTable() string {
	if d.sets == HubSet {
		return "hub_settings"
	}
	return "settings"
}

// Setting decodes the value stored under key into out; it reports false when the key is unset.
func (d *DB) Setting(ctx context.Context, key string, out any) (bool, error) {
	var raw []byte
	err := d.pool.QueryRow(ctx, `SELECT value FROM `+d.SettingsTable()+` WHERE key = $1`, key).Scan(&raw)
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
	table := d.SettingsTable()
	var (
		rows Rows
		err  error
	)
	switch upper, ok := prefixUpperBound(prefix); {
	case prefix == "":
		rows, err = d.pool.Query(ctx, `SELECT key, value FROM `+table+` LIMIT $1`, limit+1)
	case ok:
		rows, err = d.pool.Query(ctx, `SELECT key, value FROM `+table+` WHERE key >= $1 AND key < $2 LIMIT $3`, prefix, upper, limit+1)
	default:
		rows, err = d.pool.Query(ctx, `SELECT key, value FROM `+table+` WHERE key >= $1 LIMIT $2`, prefix, limit+1)
	}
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

// prefixUpperBound returns the smallest string strictly greater than every string starting with prefix
// under SQLite's BINARY collation, or false if no upper bound exists (empty prefix or all 0xff bytes).
func prefixUpperBound(prefix string) (string, bool) {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] < 0xff {
			b := make([]byte, i+1)
			copy(b, prefix[:i])
			b[i] = prefix[i] + 1
			return string(b), true
		}
	}
	return "", false
}

// MarshalSetting encodes the value of setting key; jsonb refuses a NUL character anywhere in a document, and the error
// names the key instead of the database's "unsupported Unicode escape sequence" (see pgjson).
func MarshalSetting(key string, v any) (json.RawMessage, error) {
	raw, err := pgjson.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("setting %q: %w", key, err)
	}
	return raw, nil
}

func (d *DB) PutSetting(ctx context.Context, key string, v any) error {
	raw, err := MarshalSetting(key, v)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `INSERT INTO `+d.SettingsTable()+` (key, value, updated_at)
		VALUES ($1, $2, persona_now()) ON CONFLICT (key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, raw)
	return err
}

// PutSettings writes several settings in one transaction: all of them or none (a model profile's switch writes the
// categories it sets, the launchers and what it replaced together). Only keys of this
// database's own: a hub key, kept for an older hub too, goes through PutSetting.
func (d *DB) PutSettings(ctx context.Context, values map[string]any) error {
	keys, raws, err := EncodeSettings(values)
	if err != nil {
		return err
	}
	return d.Transaction(ctx, func(tx *Tx) error {
		return PutSettingsTx(ctx, tx, d.SettingsTable(), keys, raws)
	})
}

func EncodeSettings(values map[string]any) ([]string, []json.RawMessage, error) {
	keys := slices.Sorted(maps.Keys(values)) // one lock order
	raws := make([]json.RawMessage, len(keys))
	for i, key := range keys {
		if IsHubKey(key) {
			return nil, nil, fmt.Errorf("put settings: %s is a hub key", key)
		}
		raw, err := MarshalSetting(key, values[key])
		if err != nil {
			return nil, nil, err
		}
		raws[i] = raw
	}
	return keys, raws, nil
}

func PutSettingsTx(ctx context.Context, q Execer, table string, keys []string, raws []json.RawMessage) error {
	for i, key := range keys {
		if _, err := q.Exec(ctx, `INSERT INTO `+table+` (key, value, updated_at) VALUES ($1, $2, persona_now())
			ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = persona_now()`, key, raws[i]); err != nil {
			return err
		}
	}
	return nil
}

// Execer is a pool or a transaction.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (Result, error)
}

// TakeSetting is Setting that also removes the key, in one statement: a value meant to be read once (the event log a
// stopping hub hands to the next one) is never read twice.
func (d *DB) TakeSetting(ctx context.Context, key string, out any) (bool, error) {
	var raw []byte
	err := d.pool.writeRow(ctx, `DELETE FROM `+d.SettingsTable()+` WHERE key = $1 RETURNING value`, key).Scan(&raw)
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
	raw, err := MarshalSetting(key, value)
	if err != nil {
		return false, err
	}
	table := d.SettingsTable()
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
