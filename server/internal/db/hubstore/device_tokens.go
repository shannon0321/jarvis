package hubstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// ---- device tokens ----

// DeviceToken is one device's credential; the token itself is never stored, only its hash.
type DeviceToken struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Role      string     `json:"role"`
	Scopes    []string   `json:"scopes,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	// MachineID binds a persona-link credential (kind link) to its machine in hub.json; empty for every other kind.
	MachineID string `json:"machine_id,omitempty"`
}

func (d *Store) CreateDeviceToken(ctx context.Context, t DeviceToken, hash string) error {
	_, err := d.Exec(ctx, `INSERT INTO device_tokens (id, name, kind, role, token_hash, machine_id, scopes)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7)`, t.ID, t.Name, t.Kind, t.Role, hash, t.MachineID, t.Scopes)
	return err
}

// DeviceTokenByHash finds a token that is not revoked; nil when there is none.
func (d *Store) DeviceTokenByHash(ctx context.Context, hash string) (*DeviceToken, error) {
	var t DeviceToken
	err := d.QueryRow(ctx, `SELECT id, name, kind, role, created_at, last_seen, COALESCE(machine_id, ''), scopes FROM device_tokens
		WHERE token_hash = $1 AND revoked_at IS NULL`, hash).Scan(&t.ID, &t.Name, &t.Kind, &t.Role, &t.CreatedAt, &t.LastSeen, &t.MachineID, &t.Scopes)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (d *Store) DeviceTokens(ctx context.Context) ([]DeviceToken, error) {
	rows, err := d.Query(ctx, `SELECT id, name, kind, role, created_at, last_seen, revoked_at, COALESCE(machine_id, ''), scopes
		FROM device_tokens WHERE kind <> $1 ORDER BY revoked_at IS NOT NULL, created_at DESC`, tombstoneKind)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (DeviceToken, error) {
		var t DeviceToken
		err := r.Scan(&t.ID, &t.Name, &t.Kind, &t.Role, &t.CreatedAt, &t.LastSeen, &t.RevokedAt, &t.MachineID, &t.Scopes)
		return t, err
	})
}

// RevokeDeviceToken reports whether a live token was revoked.
func (d *Store) RevokeDeviceToken(ctx context.Context, id string) (bool, error) {
	var revoked bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE device_tokens SET revoked_at = persona_now() WHERE id = $1 AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		revoked = tag.RowsAffected() > 0
		if revoked {
			err = dropDeviceRows(ctx, tx, id)
		}
		return err
	})
	return revoked, err
}

// dropDeviceRows invalidates its pairing credentials and removes what a revoked credential registered.
func dropDeviceRows(ctx context.Context, tx *db.Tx, id string) error {
	if _, err := tx.Exec(ctx, `UPDATE pair_tokens SET expires_at = `+endedNow+` WHERE device_id = $1`, id, time.Now()); err != nil {
		return err
	}
	return dropDeviceRegistrations(ctx, tx, id)
}

// dropDeviceRegistrations removes registrations owned by a revoked credential.
func dropDeviceRegistrations(ctx context.Context, tx *db.Tx, id string) error {
	rows, err := devicesIn(ctx, tx)
	if err != nil {
		return err
	}
	for _, device := range rows {
		if device.CredentialID == id || device.Credential == id || device.DeviceID == id {
			if err := retireDevice(ctx, tx, device); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Store) TouchDeviceToken(ctx context.Context, id string) error {
	_, err := d.Exec(ctx, `UPDATE device_tokens SET last_seen = persona_now() WHERE id = $1`, id)
	return err
}
