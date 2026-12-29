// Package wiringstore is what Settings › Wiring holds back and reads at a glance in the manager's database, beside
// what db keeps for everyone.
package wiringstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Database is what the store needs of db.DB, or of a store that embeds it.
type Database interface {
	Transaction(context.Context, func(*db.Tx) error) error
	ReadTransaction(context.Context, func(*db.Tx) error) error
	Query(ctx context.Context, query string, args ...any) (db.Rows, error)
	ExtensionBrick(ctx context.Context, kind, id string) (managerstore.ExtensionBrick, bool, error)
	ExtensionBricks(ctx context.Context, kind string) ([]managerstore.ExtensionBrick, error)
}

// Store is the wiring's view of a manager's database.
type Store struct{ Database }

// Of is the wiring's store over v; false when v is no database.
func Of(v any) (Store, bool) {
	d, ok := v.(Database)
	return Store{d}, ok
}

// ErrNoBrick: there is no such definition to pause.
var ErrNoBrick = errors.New("no such definition")

// AllHooks is the hook definition that stands for every hook: paused, no user hook runs.
const AllHooks = "*"

// PausedHooks are the ids of the hooks held back, AllHooks among them; a hook event reads only these.
func (s Store) PausedHooks(ctx context.Context) ([]string, error) {
	rows, err := s.Query(ctx, `SELECT id FROM extension_bricks WHERE kind = $1 AND paused ORDER BY id`, managerstore.BrickHook)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(row db.CollectableRow) (string, error) {
		var id string
		return id, row.Scan(&id)
	})
}

// SetExtensionBrickPaused holds the brick kind/id back, by (who) and for reason, or lets it go: its definitions and
// what the owner approved stay as they are, so resuming never brings an unapproved one into force. A hook that has no
// definition here (an extension's rule, or AllHooks) gets a row that holds only the pause, gone again when it is let
// go; anything else must exist (ErrNoBrick).
func (s Store) SetExtensionBrickPaused(ctx context.Context, kind, id string, paused bool, by, reason string) (managerstore.ExtensionBrick, error) {
	limit := managerstore.BrickLimit(kind)
	if limit == 0 || id == "" {
		return managerstore.ExtensionBrick{}, fmt.Errorf("no such definition %s/%s", kind, id)
	}
	if !paused {
		by, reason = "", ""
	}
	err := s.Transaction(ctx, func(tx *db.Tx) error {
		var revision int64
		var body, pending string
		err := tx.QueryRow(ctx, `SELECT revision, body, pending_digest FROM extension_bricks WHERE kind = $1 AND id = $2`,
			kind, id).Scan(&revision, &body, &pending)
		switch {
		case errors.Is(err, db.ErrNoRows):
			if kind != managerstore.BrickHook {
				return ErrNoBrick
			}
			if !paused {
				return nil
			}
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM extension_bricks WHERE kind = $1`, kind).Scan(&n); err != nil {
				return err
			}
			if n >= limit && id != AllHooks { // the emergency brake always has room
				return fmt.Errorf("%w (%d %s definitions)", managerstore.ErrBrickLimit, limit, kind)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO extension_bricks (kind, id, updated_at) VALUES ($1, $2, persona_now())`,
				kind, id); err != nil {
				return err
			}
		case err != nil:
			return err
		case !paused && revision == 0 && body == "" && pending == "": // a row that held only the pause
			_, err := tx.Exec(ctx, `DELETE FROM extension_bricks WHERE kind = $1 AND id = $2`, kind, id)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE extension_bricks SET paused = $3, paused_by = $4, paused_reason = $5,
			updated_at = persona_now() WHERE kind = $1 AND id = $2`, kind, id, paused, by, reason)
		return err
	})
	if err != nil {
		return managerstore.ExtensionBrick{}, err
	}
	b, found, err := s.ExtensionBrick(ctx, kind, id)
	if err == nil && !found {
		b = managerstore.ExtensionBrick{Kind: kind, ID: id}
	}
	return b, err
}

// InboxRuleCount is how many deliveries of a rule, from one source, are in one state for one reason.
type InboxRuleCount struct {
	RuleID, Source, State, Reason string
	Count                         int
}

// InboxPausedRule is a rule held back (table inbox_rule_state).
type InboxPausedRule struct{ RuleID, By string }

// InboxFacts are the Inbox's ledger as Settings › Wiring reads it, from one snapshot.
type InboxFacts struct {
	Recent      []InboxRuleCount // made since: what each rule did
	Open        []InboxRuleCount // failed or uncertain, of any age: what still wants a look
	Paused      []InboxPausedRule
	NextFlushAt *time.Time // the earliest owed delivery
}

const (
	recentRulesSQL = `SELECT rule_id, source, state, reason, count(*) FROM inbox_deliveries
		INDEXED BY inbox_deliveries_created WHERE created_at >= $1 GROUP BY rule_id, source, state, reason`
	openRulesSQL = `SELECT rule_id, source, state, reason, count(*) FROM inbox_deliveries
		INDEXED BY inbox_deliveries_due WHERE state IN ('failed', 'uncertain') GROUP BY rule_id, source, state, reason`
	nextOwedSQL = `SELECT not_before FROM inbox_deliveries INDEXED BY inbox_deliveries_due
		WHERE state = 'pending' ORDER BY not_before LIMIT 1`
)

// InboxWiring reads the ledger's rules: the rows made since, by the creation index; the failed and uncertain ones and
// the next owed, by the state index; and the paused rules.
func (s Store) InboxWiring(ctx context.Context, since time.Time) (InboxFacts, error) {
	var out InboxFacts
	err := s.ReadTransaction(ctx, func(tx *db.Tx) error {
		counts := func(dst *[]InboxRuleCount, query string, args ...any) error {
			rows, err := tx.Query(ctx, query, args...)
			if err != nil {
				return err
			}
			*dst, err = db.CollectRows(rows, func(row db.CollectableRow) (InboxRuleCount, error) {
				var c InboxRuleCount
				err := row.Scan(&c.RuleID, &c.Source, &c.State, &c.Reason, &c.Count)
				return c, err
			})
			return err
		}
		if err := counts(&out.Recent, recentRulesSQL, since); err != nil {
			return err
		}
		if err := counts(&out.Open, openRulesSQL); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT rule_id, paused_by FROM inbox_rule_state WHERE paused_at IS NOT NULL ORDER BY rule_id`)
		if err != nil {
			return err
		}
		if out.Paused, err = db.CollectRows(rows, func(row db.CollectableRow) (InboxPausedRule, error) {
			var p InboxPausedRule
			err := row.Scan(&p.RuleID, &p.By)
			return p, err
		}); err != nil {
			return err
		}
		var next time.Time
		err = tx.QueryRow(ctx, nextOwedSQL).Scan(&next)
		if errors.Is(err, db.ErrNoRows) {
			return nil
		}
		if err == nil {
			out.NextFlushAt = &next
		}
		return err
	})
	return out, err
}
