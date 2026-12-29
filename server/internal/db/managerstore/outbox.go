package managerstore

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// ---- the manager's outbox (manager_outbox) ----

// OutboxItem is one thing a manager hands the hub once it is back: a push or an apps' live update, in the order made.
type OutboxItem struct {
	Seq       int64
	ID        string
	Kind      string // push, broadcast
	Body      []byte // as the live call would have sent it
	CreatedAt time.Time
}

// OutboxAdd keeps it for the hub (made at it.CreatedAt; an id kept already is not kept twice). Live updates made
// before staleBefore go now (they would not be handed over), and of it.Kind only the newest keep are kept: the oldest
// go first, and one kind never crowds out the other.
func (d *Store) OutboxAdd(ctx context.Context, it OutboxItem, keep int, staleBefore time.Time) error {
	b := &db.Batch{}
	// The batch is one implicit transaction. Serialize add-and-prune so two
	// inserts cannot each prune without seeing the other's committed row.
	b.Queue(`INSERT INTO manager_outbox (id, kind, body, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO NOTHING`, it.ID, it.Kind, it.Body, it.CreatedAt)
	b.Queue(`DELETE FROM manager_outbox WHERE kind = 'broadcast' AND created_at < $1`, staleBefore)
	b.Queue(`DELETE FROM manager_outbox WHERE kind = $1 AND seq <= (SELECT seq FROM manager_outbox WHERE kind = $1
		ORDER BY seq DESC LIMIT 1 OFFSET $2)`, it.Kind, keep)
	return d.Transaction(ctx, func(tx *db.Tx) error { return b.Run(ctx, tx) })
}

// OutboxItems are the oldest limit items kept, in order.
func (d *Store) OutboxItems(ctx context.Context, limit int) ([]OutboxItem, error) {
	rows, err := d.Query(ctx, `SELECT seq, id, kind, body, created_at FROM manager_outbox ORDER BY seq LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		var it OutboxItem
		if err := rows.Scan(&it.Seq, &it.ID, &it.Kind, &it.Body, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// OutboxCount is how many are kept.
func (d *Store) OutboxCount(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRow(ctx, `SELECT count(*) FROM manager_outbox`).Scan(&n)
	return n, err
}

// OutboxDone removes the items the hub took (or that are no use any more).
func (d *Store) OutboxDone(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := d.Exec(ctx, `DELETE FROM manager_outbox WHERE id  IN (SELECT value FROM json_each($1))`, ids)
	return err
}
