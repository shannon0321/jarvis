package managerstore

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

type ConnectionWatch struct {
	Operation, Machine, Session, Instance, Device, Result string
	Deadline                                              time.Time
}

func (t *PeerA2ATx) WatchConnection(w ConnectionWatch) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO a2a_connection_watches(operation_id,machine,session,instance,device,deadline,result)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, w.Operation, w.Machine, w.Session, w.Instance, w.Device, w.Deadline, w.Result)
	return err
}

// A pull resolves only watches already committed on this same identity. A late pull still
// updates the identity, without changing the outcome of a closed observation window.
func (t *PeerA2ATx) Contact(p A2APeer, now time.Time) (bool, error) {
	res, err := t.tx.Exec(t.ctx, `UPDATE a2a_connection_watches SET result='contact'
 WHERE delivered=0 AND result='' AND deadline>$3 AND operation_id IN
 (SELECT operation_id FROM a2a_connection_operations WHERE peer_id=$1 AND generation=$2 AND state IN ('registered','verified'))`, p.ID, p.IdentityGeneration, now)
	return err == nil && res.RowsAffected() > 0, err
}

func (d *Store) DueConnections(ctx context.Context, now time.Time) ([]ConnectionWatch, error) {
	rows, err := d.Query(ctx, `SELECT w.operation_id,w.machine,w.session,w.instance,
 CASE WHEN o.state='revoked' THEN 'revoked' WHEN w.result='' THEN 'timed_out' ELSE w.result END
 FROM a2a_connection_watches w JOIN a2a_connection_operations o USING(operation_id)
 WHERE w.delivered=0 AND (w.result<>'' OR w.deadline<=$1 OR o.state='revoked')
 ORDER BY w.deadline LIMIT 100`, now)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (ConnectionWatch, error) {
		var w ConnectionWatch
		err := r.Scan(&w.Operation, &w.Machine, &w.Session, &w.Instance, &w.Result)
		return w, err
	})
}

func (d *Store) DeliveredConnection(ctx context.Context, id string) error {
	_, err := d.Exec(ctx, `UPDATE a2a_connection_watches SET delivered=1 WHERE operation_id=$1`, id)
	return err
}

// AttachGrant exchanges a single disabled reservation, on the approving device, once.
func (t *PeerA2ATx) AttachGrant(op A2AOperation, device, id string, now time.Time) (bool, error) {
	res, err := t.tx.Exec(t.ctx, `UPDATE a2a_connection_identities SET credential_id=$3 WHERE peer_id=$1 AND generation=$2
 AND credential_id=$4 AND revoked_at IS NULL AND EXISTS
 (SELECT 1 FROM a2a_connection_watches WHERE operation_id=$5 AND device=$6 AND deadline>$7 AND delivered=0)`,
		op.PeerID, op.Generation, id, "pending:"+op.ID, op.ID, device, now)
	return err == nil && res.RowsAffected() == 1, err
}
