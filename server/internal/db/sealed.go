package db

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/dbpath"
)

// The manager's secrets sealed with its secret.key (internal/secretkey), where they are in its database: the built-in
// manager's key rotation (internal/assistant keyrotate.go) re-seals every one of them. TestSealedColumnsAreListed
// fails for a column of the manager set that looks sealed and is not listed here; the packages that keep sealed values
// in settings check their keys and fields against sealedSettings.

// sealedTable is a table with sealed columns: its primary key, and the columns.
type sealedTable struct {
	table string
	key   []string
	cols  []string
}

var sealedTables = []sealedTable{
	{"mail_accounts", []string{"id"}, []string{"password_enc", "oauth_enc"}},                              // internal/mail
	{"connector_secrets", []string{"connector"}, []string{"sealed"}},                                      // internal/extmgr connectors
	{"plugin_secrets", []string{"plugin", "name"}, []string{"sealed"}},                                    // internal/extension registry
	{"plugin_markets", []string{"id"}, []string{"token_sealed"}},                                          // internal/extmgr extension markets
	{"a2a_peers", []string{"id"}, []string{"auth_token_sealed"}},                                          // internal/assistant/peera2a
	{"a2a_peer_credentials", []string{"peer_id", "scheme_id"}, []string{"secret_sealed", "token_sealed"}}, // internal/assistant/peera2a
	{"extension_bricks", []string{"kind", "id"}, []string{"sealed_env", "sealed_headers"}},                // internal/assistant/bricks
	{"room_people", []string{"room_id", "side_id"}, []string{"link_sealed"}},                              // internal/assistant/rooms
	{"provider_endpoints", []string{"id"}, []string{"key_sealed", "headers_sealed", "env_sealed"}},        // internal/assistant/models
}

// SealedSetting is a settings value (jsonb) with sealed strings in it: a list of objects (List) or one object, and the
// fields of each object that are sealed.
type SealedSetting struct {
	Key    string
	List   bool
	Fields []string
}

var sealedSettings = []SealedSetting{
	{Key: "launchers.managed", List: true, Fields: []string{"key_sealed", "headers_sealed", "env_sealed"}},     // internal/assistant storedLauncher
	{Key: "launchers.machine_keys", List: true, Fields: []string{"key_sealed"}},                                // internal/assistant machineKey
	{Key: "bots.feishu", Fields: []string{"secret_enc", "registration_device_enc", "registration_secret_enc"}}, // retired Feishu bot settings
	{Key: "mail.microsoft_client", Fields: []string{"enc"}},                                                    // retired Outlook onboarding settings
}

// SealedSettings are the settings values that hold sealed strings (the packages that write them check theirs is here).
func SealedSettings() []SealedSetting { return sealedSettings }

// ResealOutcome is what a re-seal did with one value.
type ResealOutcome int

const (
	// ResealKept: already sealed with the key the re-seal is for; left as it is.
	ResealKept ResealOutcome = iota
	// ResealDone: opened with an old key and sealed again with the new one.
	ResealDone
	// ResealUnreadable: no key it has opens it; left as it is.
	ResealUnreadable
)

// ResealReport counts a re-seal's values; Unreadable names where the unreadable ones are (table.column or
// settings key.field, never a value).
type ResealReport struct {
	Kept, Resealed int
	Unreadable     []string
}

// SealingKey is the record of which key the manager's secrets in this database are sealed with (sealing_key).
type SealingKey struct {
	Fingerprint string
	// Previous is the fingerprint of the key it replaced.
	Previous  string
	RotatedAt time.Time
	// Age is how long ago it was rotated, by the database's clock.
	Age time.Duration
	// PreviousDropped is when the old key was deleted; zero while it is kept.
	PreviousDropped time.Time
}

// ErrHubTables refuses a re-seal in a database that has the hub's tables too: one the hub shares, whose manager rows
// an older build switched back opens with the hub's key.
var ErrHubTables = errors.New("this database has the hub's tables too")

// ErrResealRefused: a value of a shape the re-seal does not know (refused before anything was committed).
var ErrResealRefused = errors.New("a sealed value of an unexpected shape")

// ErrCommitUnknown: the re-seal's COMMIT failed on the way (a connection cut): it may have been committed or not.
// SealingKeySettled tells which.
var ErrCommitUnknown = errors.New("the re-seal's commit did not answer")

// ErrSealingKeyChanged refuses a re-seal whose record of the key is no longer what the rotation read: another process
// rotated meanwhile (its advisory lock lost), and sealing over its values would leave them sealed with a key it drops.
var ErrSealingKeyChanged = errors.New("another process changed the key the secrets are sealed with")

// SealingKey is the record of the key the secrets are sealed with; nil before the first rotation.
func (d *DB) SealingKey(ctx context.Context) (*SealingKey, error) {
	return readSealingKey(ctx, d.pool)
}

func readSealingKey(ctx context.Context, q queryRower) (*SealingKey, error) {
	var k SealingKey
	var dropped *time.Time
	err := q.QueryRow(ctx, `SELECT fingerprint, previous, rotated_at, previous_dropped_at FROM sealing_key`).
		Scan(&k.Fingerprint, &k.Previous, &k.RotatedAt, &dropped)
	if errors.Is(err, ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if dropped != nil {
		k.PreviousDropped = *dropped
	}
	k.Age = time.Since(k.RotatedAt)
	return &k, nil
}

// MarkPreviousDropped records that the old key was deleted.
func (d *DB) MarkPreviousDropped(ctx context.Context) error {
	_, err := d.pool.Exec(ctx, `UPDATE sealing_key SET previous_dropped_at = persona_now()`)
	return err
}

// HasHubTables is whether this database has any of the tables only the hub's set makes.
func (d *DB) HasHubTables(ctx context.Context) (bool, error) {
	return hasAny(ctx, d.pool, hubOnlyTables())
}

// hubOnlyTables are the hub set's tables the manager set does not make too (sent_messages is in both).
func hubOnlyTables() []string {
	mine := ManagerTables()
	var out []string
	for _, t := range HubTables() {
		if !slices.Contains(mine, t) {
			out = append(out, t)
		}
	}
	return out
}

func hasAny(ctx context.Context, q queryRower, tables []string) (bool, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN (SELECT value FROM json_each($1))`, tables).Scan(&n)
	return n > 0, err
}

// ResealSecrets passes every sealed value of the manager's in this database through fn and writes back what it
// changed, in one transaction; with rec, the same transaction records it as the key they are sealed with now
// (sealing_key), so the values and the record go together. expect is the fingerprint the record must have when it
// starts ("" for none yet), checked under a lock of the record's table held to the end: ErrSealingKeyChanged when
// another process changed it. A value is "" when unset: those are skipped. ErrHubTables in a database the hub shares.
// A settings value of an unexpected shape is an error, not skipped: a re-seal that cannot see all of them must not let
// the old key go.
func (d *DB) ResealSecrets(ctx context.Context, fn func(sealed string) (string, ResealOutcome, error), expect string, rec *SealingKey) (ResealReport, error) {
	var rep ResealReport
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback(context.Background())
	if hub, err := hasAny(ctx, tx, hubOnlyTables()); err != nil {
		return rep, err
	} else if hub {
		return rep, ErrHubTables
	}
	var now string
	if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT fingerprint FROM sealing_key), '')`).Scan(&now); err != nil {
		return rep, err
	}
	if now != expect {
		return rep, ErrSealingKeyChanged
	}
	count := func(where string, o ResealOutcome) {
		switch o {
		case ResealKept:
			rep.Kept++
		case ResealDone:
			rep.Resealed++
		case ResealUnreadable:
			rep.Unreadable = append(rep.Unreadable, where)
		}
	}
	for _, t := range sealedTables {
		if err := resealTable(ctx, tx, t, fn, count); err != nil {
			return rep, fmt.Errorf("%s: %w", t.table, err)
		}
	}
	for _, s := range sealedSettings {
		if err := resealSetting(ctx, tx, s, fn, count); err != nil {
			return rep, fmt.Errorf("settings %s: %w", s.Key, err)
		}
	}
	if rec != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO sealing_key (one, fingerprint, previous, rotated_at) VALUES (true, $1, $2, persona_now())
			ON CONFLICT (one) DO UPDATE SET fingerprint = $1, previous = $2, rotated_at = persona_now(), previous_dropped_at = NULL`,
			rec.Fingerprint, rec.Previous); err != nil {
			return rep, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		// Every error before this one left nothing committed; this one may have.
		return rep, fmt.Errorf("%w: %w", ErrCommitUnknown, err)
	}
	return rep, nil
}

// SealingKeySettled is SealingKey once no re-seal is open: it waits (up to wait) for one that holds the record's
// table, which commits or ends meanwhile. After ErrCommitUnknown it tells whether that re-seal went through; an error
// when it cannot be told.
func (d *DB) SealingKeySettled(ctx context.Context, wait time.Duration) (*SealingKey, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var key *SealingKey
	err := d.Transaction(ctx, func(tx *Tx) error {
		var err error
		key, err = readSealingKey(ctx, tx)
		return err
	})
	return key, err
}

func resealTable(ctx context.Context, tx *Tx, t sealedTable, fn func(string) (string, ResealOutcome, error), count func(string, ResealOutcome)) error {
	cols := append(append([]string{}, t.key...), t.cols...)
	rows, err := tx.Query(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM `+t.table)
	if err != nil {
		return err
	}
	var all [][]string
	for rows.Next() {
		vals := make([]string, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return err
		}
		all = append(all, vals)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	set := make([]string, len(t.cols))
	for i, c := range t.cols {
		set[i] = fmt.Sprintf("%s = $%d", c, i+1)
	}
	where := make([]string, len(t.key))
	for i, k := range t.key {
		where[i] = fmt.Sprintf("%s = $%d", k, len(t.cols)+i+1)
	}
	update := `UPDATE ` + t.table + ` SET ` + strings.Join(set, ", ") + ` WHERE ` + strings.Join(where, " AND ")
	for _, vals := range all {
		keys, sealed := vals[:len(t.key)], vals[len(t.key):]
		changed := false
		for i, v := range sealed {
			if v == "" {
				continue
			}
			nv, o, err := fn(v)
			if err != nil {
				return err
			}
			count(t.table+"."+t.cols[i], o)
			if nv != v {
				sealed[i], changed = nv, true
			}
		}
		if !changed {
			continue
		}
		args := make([]any, 0, len(vals))
		for _, v := range sealed {
			args = append(args, v)
		}
		for _, k := range keys {
			args = append(args, k)
		}
		if _, err := tx.Exec(ctx, update, args...); err != nil {
			return err
		}
	}
	return nil
}

func resealSetting(ctx context.Context, tx *Tx, s SealedSetting, fn func(string) (string, ResealOutcome, error), count func(string, ResealOutcome)) error {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, s.Key).Scan(&raw)
	if errors.Is(err, ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var objs []map[string]json.RawMessage
	if s.List {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil
		}
		if err := json.Unmarshal(raw, &objs); err != nil {
			return fmt.Errorf("%w: not a list of objects: %v", ErrResealRefused, err)
		}
	} else {
		var o map[string]json.RawMessage
		if err := json.Unmarshal(raw, &o); err != nil {
			return fmt.Errorf("%w: not an object: %v", ErrResealRefused, err)
		}
		objs = []map[string]json.RawMessage{o}
	}
	changed := false
	for _, o := range objs {
		for _, f := range s.Fields {
			fv, ok := o[f]
			if !ok || bytes.Equal(bytes.TrimSpace(fv), []byte("null")) {
				continue
			}
			var v string
			if err := json.Unmarshal(fv, &v); err != nil {
				return fmt.Errorf("%w: %s is not a string: %v", ErrResealRefused, f, err)
			}
			if v == "" {
				continue
			}
			nv, out, err := fn(v)
			if err != nil {
				return err
			}
			count("settings "+s.Key+"."+f, out)
			if nv != v {
				b, err := json.Marshal(nv)
				if err != nil {
					return err
				}
				o[f], changed = b, true
			}
		}
	}
	if !changed {
		return nil
	}
	var v any = objs
	if !s.List {
		v = objs[0]
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	// updated_at stays: the value means the same as before.
	_, err = tx.Exec(ctx, `UPDATE settings SET value = $2 WHERE key = $1`, s.Key, string(bytes.TrimSpace(buf.Bytes())))
	return err
}

// SealedValues are every sealed value of the manager's in this database ("" ones aside), read without locking anything:
// a running manager's check whether any still needs sealing again (keyrotate.go) before it takes the rows' locks.
func (d *DB) SealedValues(ctx context.Context) ([]string, error) {
	var out []string
	for _, t := range sealedTables {
		rows, err := d.pool.Query(ctx, `SELECT `+strings.Join(t.cols, ", ")+` FROM `+t.table)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			vals := make([]string, len(t.cols))
			ptrs := make([]any, len(vals))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			for _, v := range vals {
				if v != "" {
					out = append(out, v)
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for _, s := range sealedSettings {
		for _, f := range s.Fields {
			q := `SELECT coalesce(value->>$2, '') FROM settings WHERE key = $1 AND json_type(value) = 'object'`
			if s.List {
				q = `SELECT coalesce(e.value->>$2, '') FROM settings s, json_each(s.value) AS e
					WHERE s.key = $1 AND json_type(s.value) = 'array' AND json_type(e.value) = 'object'`
			}
			rows, err := d.pool.Query(ctx, q, s.Key, f)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var v string
				if err := rows.Scan(&v); err != nil {
					rows.Close()
					return nil, err
				}
				if v != "" {
					out = append(out, v)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// ErrKeyRotationBusy indicates another process holds the rotation lock.
var ErrKeyRotationBusy = errors.New("another process is rotating the manager's secret.key")

type KeyRotationLock struct{ release func() }

func (d *DB) LockKeyRotation(ctx context.Context, wait time.Duration) (*KeyRotationLock, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		release, err := dbpath.LockWriter(d.path + ".key-rotation")
		if err == nil {
			return &KeyRotationLock{release}, nil
		}
		if !errors.Is(err, dbpath.ErrWriterBusy) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", ErrKeyRotationBusy, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (l *KeyRotationLock) Release() { l.release() }
