package hubstore

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// ---- what managers handed the hub (handed_over) ----

// HandOverFirst records manager's item id and reports whether it is new (not handed over within keep); older records
// go.
func (d *Store) HandOverFirst(ctx context.Context, manager, id string, keep time.Duration) (bool, error) {
	b := &db.Batch{}
	b.Queue(`DELETE FROM handed_over WHERE at < persona_shift(persona_now(), -$1)`, keep.Seconds())
	var first bool
	b.Queue(`INSERT INTO handed_over (manager, id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, manager, id).
		Exec(func(tag db.Result) error {
			first = tag.RowsAffected() == 1
			return nil
		})
	if err := d.Transaction(ctx, func(tx *db.Tx) error { return b.Run(ctx, tx) }); err != nil {
		return false, err
	}
	return first, nil
}

// HandOverForget drops the record of manager's item id (it was not delivered: it may come again).
func (d *Store) HandOverForget(ctx context.Context, manager, id string) error {
	_, err := d.Exec(ctx, `DELETE FROM handed_over WHERE manager = $1 AND id = $2`, manager, id)
	return err
}
