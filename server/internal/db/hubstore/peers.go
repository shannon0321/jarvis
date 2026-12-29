package hubstore

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// Peer is a hub this one is paired with (migration 0151, hub/peer_store.go).
type Peer struct {
	HubID     string
	Name      string
	FP        string   // the peer's TLS key pin
	Endpoints []string // its https candidates, and http:// ones with mesh.plaintext (hub/peer_plain.go)
	// Token is the credential the peer issued to this hub, sealed by the hub (never stored in the clear).
	Token string
	// CredentialID is the device token this hub issued to the peer.
	CredentialID string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (d *Store) Peers(ctx context.Context) ([]Peer, error) {
	rows, err := d.Query(ctx, `SELECT hub_id, name, fp, endpoints, token, credential_id, created_at, updated_at
		FROM peers ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (Peer, error) {
		var p Peer
		var eps []byte
		err := r.Scan(&p.HubID, &p.Name, &p.FP, &eps, &p.Token, &p.CredentialID, &p.CreatedAt, &p.UpdatedAt)
		if err == nil {
			err = json.Unmarshal(eps, &p.Endpoints)
		}
		return p, err
	})
}

// SavePeer adds or replaces a peer (pairing again replaces the credentials both ways).
func (d *Store) SavePeer(ctx context.Context, p Peer) error {
	eps, _ := json.Marshal(nonNil(p.Endpoints))
	_, err := d.Exec(ctx, `INSERT INTO peers (hub_id, name, fp, endpoints, token, credential_id) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (hub_id) DO UPDATE SET name = $2, fp = $3, endpoints = $4, token = $5, credential_id = $6, updated_at = persona_now()`,
		p.HubID, p.Name, p.FP, string(eps), p.Token, p.CredentialID)
	return err
}

// UpdatePeerSeen keeps what a live peer says about itself: its name and addresses.
func (d *Store) UpdatePeerSeen(ctx context.Context, hubID, name string, endpoints []string) error {
	eps, _ := json.Marshal(nonNil(endpoints))
	_, err := d.Exec(ctx, `UPDATE peers SET name = $2, endpoints = $3, updated_at = persona_now() WHERE hub_id = $1`, hubID, name, string(eps))
	return err
}

// DeletePeer forgets a peer; it reports whether there was one.
func (d *Store) DeletePeer(ctx context.Context, hubID string) (bool, error) {
	tag, err := d.Exec(ctx, `DELETE FROM peers WHERE hub_id = $1`, hubID)
	return err == nil && tag.RowsAffected() > 0, err
}

func (d *Store) CreatePeerCode(ctx context.Context, hash string, expiresAt time.Time) error {
	_, err := d.Exec(ctx, `INSERT INTO peer_codes (code_hash, expires_at) VALUES ($1, $2)`, hash, expiresAt)
	return err
}

// PeerCodeValid: the code exists, was not used and has not expired (a pairing request may go ahead).
func (d *Store) PeerCodeValid(ctx context.Context, hash string) (bool, error) {
	var ok bool
	err := d.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM peer_codes WHERE code_hash = $1 AND used_at IS NULL
		AND expires_at > persona_now())`, hash).Scan(&ok)
	return ok, err
}

// RedeemPeerCode pairs with the hub that brought a code, in one transaction: the code is used up, the credential
// issued to that hub created (its hash), any earlier one revoked, and the peer saved. False, and nothing changed,
// when the code is unknown, used or expired.
func (d *Store) RedeemPeerCode(ctx context.Context, codeHash string, p Peer, cred DeviceToken, credHash string) (bool, error) {
	var redeemed bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE peer_codes SET used_at = persona_now(), hub_id = $2
			WHERE code_hash = $1 AND used_at IS NULL AND expires_at > persona_now()`, codeHash, p.HubID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE device_tokens SET revoked_at = persona_now() WHERE kind = 'peer' AND machine_id = $1 AND revoked_at IS NULL`,
			p.HubID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_tokens (id, name, kind, role, token_hash, machine_id) VALUES ($1, $2, $3, $4, $5, $6)`,
			cred.ID, cred.Name, cred.Kind, cred.Role, credHash, cred.MachineID); err != nil {
			return err
		}
		eps, _ := json.Marshal(nonNil(p.Endpoints))
		if _, err := tx.Exec(ctx, `INSERT INTO peers (hub_id, name, fp, endpoints, token, credential_id) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (hub_id) DO UPDATE SET name = $2, fp = $3, endpoints = $4, token = $5, credential_id = $6, updated_at = persona_now()`,
			p.HubID, p.Name, p.FP, string(eps), p.Token, p.CredentialID); err != nil {
			return err
		}
		redeemed = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return redeemed, nil
}

// PrunePeerCodes drops codes long expired or used.
func (d *Store) PrunePeerCodes(ctx context.Context, before time.Time) error {
	_, err := d.Exec(ctx, `DELETE FROM peer_codes WHERE expires_at < $1`, before)
	return err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
