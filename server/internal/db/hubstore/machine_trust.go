package hubstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// Machine trust (migrations/0413_machine_trust.sql): no row is a confirmed computer.

const (
	TrustPending   = "pending"
	TrustConfirmed = "confirmed"
)

// PendingMachine is a computer waiting for the user to say it is theirs.
type PendingMachine struct {
	ID        string
	AddedBy   string
	CreatedAt time.Time
}

// PendingMachines are the computers not confirmed yet, oldest first.
func (d *Store) PendingMachines(ctx context.Context) ([]PendingMachine, error) {
	rows, err := d.Query(ctx, `SELECT machine_id, added_by, created_at FROM machine_trust
		WHERE state = $1 ORDER BY created_at, machine_id`, TrustPending)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (PendingMachine, error) {
		var p PendingMachine
		err := r.Scan(&p.ID, &p.AddedBy, &p.CreatedAt)
		return p, err
	})
}

// SetMachinePending marks a computer pending (added by a device: actor), starting its day again.
func (d *Store) SetMachinePending(ctx context.Context, id, actor string) error {
	_, err := d.Exec(ctx, `INSERT INTO machine_trust (machine_id, state, added_by) VALUES ($1, $2, $3)
		ON CONFLICT (machine_id) DO UPDATE SET state = $2, added_by = $3, created_at = persona_now(), confirmed_at = NULL`,
		id, TrustPending, actor)
	return err
}

// ConfirmMachine makes a pending computer confirmed; false when it was not pending.
func (d *Store) ConfirmMachine(ctx context.Context, id string) (bool, error) {
	tag, err := d.Exec(ctx, `UPDATE machine_trust SET state = $2, confirmed_at = persona_now() WHERE machine_id = $1 AND state = $3`,
		id, TrustConfirmed, TrustPending)
	return tag.RowsAffected() > 0, err
}

// ForgetMachineTrust drops a computer's row (it was rejected or removed).
func (d *Store) ForgetMachineTrust(ctx context.Context, id string) error {
	_, err := d.Exec(ctx, `DELETE FROM machine_trust WHERE machine_id = $1`, id)
	return err
}

// RevokeMachineCredentials revokes every live Persona Link credential bound to the machine and expires its unused
// pairing codes; the ids revoked. Role link only: a peer hub's credential binds that hub's id in the same column.
func (d *Store) RevokeMachineCredentials(ctx context.Context, machine string) ([]string, error) {
	var ids []string
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE pair_tokens SET expires_at = `+endedNow+`
			WHERE machine_id = $1 AND used_at IS NULL AND expires_at > min(persona_now(), $2)`, machine, time.Now()); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE device_tokens SET revoked_at = persona_now() WHERE machine_id = $1 AND role = 'link' AND revoked_at IS NULL RETURNING id`, machine)
		if err != nil {
			return err
		}
		ids, err = db.CollectRows(rows, db.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := dropDeviceRows(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return ids, err
}

// MachineLinkInUse: the machine has a live Persona Link credential, or a pairing code for one not used yet and not
// over by either clock (the hub's or the database's: the codes RevokeMachineCredentials expires). Role link only, as
// there.
func (d *Store) MachineLinkInUse(ctx context.Context, machine string) (bool, error) {
	if machine == "" {
		return false, errors.New("machine is required")
	}
	var inUse bool
	err := d.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_tokens WHERE machine_id = $1 AND role = 'link' AND revoked_at IS NULL)
		OR EXISTS (SELECT 1 FROM pair_tokens WHERE machine_id = $1 AND used_at IS NULL AND expires_at > min(persona_now(), $2))`,
		machine, time.Now()).Scan(&inUse)
	return inUse, err
}

// LinkSwitchRow is one row of a computer's audit about switching it to Persona Link (action link_switch): the
// manager's operation id, its step (begin, begun, succeeded, rolled_back, begin_failed), the hash of the switch's
// pairing code once it has one (not a secret), who wrote it (manager:<id>) and when.
type LinkSwitchRow struct {
	Operation string
	Step      string
	PairHash  string
	Actor     string
	At        time.Time
}

const linkSwitchRows = `SELECT COALESCE(detail->>'operation', ''), COALESCE(detail->>'step', ''), COALESCE(detail->>'pair_hash', ''),
	actor, at FROM machine_audit WHERE machine_id = $1 AND action = 'link_switch'`

func scanLinkSwitchRow(r db.CollectableRow) (LinkSwitchRow, error) {
	var l LinkSwitchRow
	err := r.Scan(&l.Operation, &l.Step, &l.PairHash, &l.Actor, &l.At)
	return l, err
}

// LinkSwitchLatest is the machine's latest link_switch row (nil: it never switched): the switch that counts now.
func (d *Store) LinkSwitchLatest(ctx context.Context, machine string) (*LinkSwitchRow, error) {
	if machine == "" {
		return nil, errors.New("machine is required")
	}
	rows, err := d.Query(ctx, linkSwitchRows+` ORDER BY id DESC LIMIT 1`, machine)
	if err != nil {
		return nil, err
	}
	list, err := db.CollectRows(rows, scanLinkSwitchRow)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// LinkSwitchHistory is operation's link_switch rows of the machine, oldest first (none: it never began there).
func (d *Store) LinkSwitchHistory(ctx context.Context, machine, operation string) ([]LinkSwitchRow, error) {
	if machine == "" || operation == "" {
		return nil, errors.New("machine and operation are required")
	}
	rows, err := d.Query(ctx, linkSwitchRows+` AND detail->>'operation' = $2 ORDER BY id`, machine, operation)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, scanLinkSwitchRow)
}

// MachineAudit is one row of a computer's audit.
type MachineAudit struct {
	MachineID string          `json:"machine_id"`
	Action    string          `json:"action"`
	Actor     string          `json:"actor"`
	Detail    json.RawMessage `json:"detail"`
	At        time.Time       `json:"at"`
}

// AddMachineAudit records what happened to a computer's trust. Never a credential.
func (d *Store) AddMachineAudit(ctx context.Context, machine, action, actor string, detail json.RawMessage) error {
	if len(detail) == 0 {
		detail = json.RawMessage(`{}`)
	}
	_, err := d.Exec(ctx, `INSERT INTO machine_audit (machine_id, action, actor, detail) VALUES ($1, $2, $3, $4)`,
		machine, action, actor, detail)
	return err
}

// MachineAudits is a computer's audit, oldest first.
func (d *Store) MachineAudits(ctx context.Context, machine string) ([]MachineAudit, error) {
	rows, err := d.Query(ctx, `SELECT machine_id, action, actor, detail, at FROM machine_audit WHERE machine_id = $1 ORDER BY at, id`, machine)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (MachineAudit, error) {
		var a MachineAudit
		var detail []byte
		err := r.Scan(&a.MachineID, &a.Action, &a.Actor, &detail, &a.At)
		a.Detail = detail
		return a, err
	})
}
