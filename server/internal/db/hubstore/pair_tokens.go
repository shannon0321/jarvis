package hubstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

type PairToken struct {
	Hash      string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	DeviceID  string
	// MachineID: made for one machine's persona-link (`personad hub pair --machine`); it redeems only that credential.
	MachineID string
}

// endedNow is the expiry a revocation gives a code (a pairing code, a manager install code; $2: the hub's time.Now()),
// never later than the one it had. Redemption checks the expiry by the database's clock (RedeemPairToken), the hub by
// its own (#6543, #6553): the code is over by both, also when Postgres runs in a VM whose clock is ahead of the hub's.
const endedNow = `min(expires_at, persona_now(), $2)`

func (d *Store) CreatePairToken(ctx context.Context, hash string, expiresAt time.Time, machine string) error {
	_, err := d.Exec(ctx, `INSERT INTO pair_tokens (token_hash, expires_at, machine_id) VALUES ($1, $2, NULLIF($3, ''))`,
		hash, expiresAt, machine)
	return err
}

func (d *Store) PairTokenByHash(ctx context.Context, hash string) (*PairToken, error) {
	var p PairToken
	err := d.QueryRow(ctx, `SELECT token_hash, created_at, expires_at, used_at, COALESCE(device_id, ''), COALESCE(machine_id, '')
		FROM pair_tokens WHERE token_hash = $1`, hash).Scan(&p.Hash, &p.CreatedAt, &p.ExpiresAt, &p.UsedAt, &p.DeviceID, &p.MachineID)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// RevokeLinkPair expires one machine-bound pairing code and revokes the link credential it issued, if any.
// The pair row serializes this operation with redemption, including an unacknowledged redemption. The returned
// credential ID must also be invalidated in the hub's live credential cache and relays. A missing pair returns
// found=false; repeated calls return the same credential ID. Callers must retain the pair hash for recovery.
func (d *Store) RevokeLinkPair(ctx context.Context, hash, machine string) (credentialID string, found bool, err error) {
	if hash == "" || machine == "" {
		return "", false, errors.New("pair hash and machine are required")
	}
	err = d.Transaction(ctx, func(tx *db.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `UPDATE pair_tokens SET expires_at = `+endedNow+`
			WHERE token_hash = $1 AND machine_id = $3 RETURNING COALESCE(device_id, '')`, hash, time.Now(), machine).Scan(&id)
		if errors.Is(err, db.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if id == "" {
			return nil
		}
		// Do not touch a credential unless it is the link credential for this exact machine.
		tag, err := tx.Exec(ctx, `UPDATE device_tokens SET revoked_at = COALESCE(revoked_at, persona_now())
			WHERE id = $1 AND machine_id = $2 AND role = 'link'`, id, machine)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("pair credential does not match machine")
		}
		if err := dropDeviceRegistrations(ctx, tx, id); err != nil {
			return err
		}
		credentialID = id
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return credentialID, found, nil
}

// RedeemPairToken consumes the pairing credential and issues a device credential in the same transaction.
// A concurrent redemption, an expired credential or a failed insert cannot leave an extra device token.
func (d *Store) RedeemPairToken(ctx context.Context, pairHash string, device DeviceToken, tokenHash string) (bool, error) {
	var redeemed bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE pair_tokens SET used_at = persona_now(), device_id = $2
			WHERE token_hash = $1 AND used_at IS NULL AND expires_at > persona_now()`, pairHash, device.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO device_tokens (id, name, kind, role, token_hash, machine_id)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))`, device.ID, device.Name, device.Kind, device.Role, tokenHash, device.MachineID)
		redeemed = err == nil
		return err
	})
	return redeemed && err == nil, err
}
