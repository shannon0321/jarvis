package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ---- extension bricks: the definitions the owner's Agents assemble (table extension_bricks) ----

// The kinds of brick.
const (
	BrickPolicy = "policy"
	BrickSource = "source"
	BrickHook   = "hook"
)

// MaxBrickBody bounds a brick's definition, active or pending.
const MaxBrickBody = 64 << 10

// brickLimits bound how many bricks of each kind there are.
var brickLimits = map[string]int{BrickPolicy: 32, BrickSource: 64, BrickHook: 256}

var (
	// ErrBrickChanged: the brick is not what the write was made against (another write, or another card).
	ErrBrickChanged  = errors.New("the definition changed meanwhile")
	ErrBrickLimit    = errors.New("no room for another definition of this kind")
	ErrBrickTooLarge = fmt.Errorf("a definition is at most %d KiB", MaxBrickBody>>10)
)

// ExtensionBrick is one row of extension_bricks: the active definition (Body) with its revision, and a candidate
// waiting on the owner's card (Pending…) beside it.
type ExtensionBrick struct {
	Kind, ID                                  string
	Body, Digest, ApprovedDigest              string
	Revision                                  int64
	SealedEnv, SealedHeaders                  string
	PendingBody, PendingDigest, PendingCardID string
	Paused                                    bool
	PausedBy, PausedReason                    string
	UpdatedAt                                 time.Time
}

// BrickDigest is the digest a definition is pinned by.
func BrickDigest(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// Approved: the active body is the one the owner let in force.
func (b ExtensionBrick) Approved() bool {
	return b.Body != "" && b.Digest == b.ApprovedDigest && b.Digest == BrickDigest(b.Body)
}

// The activation states of a brick (State). Whether it is paused is apart from them.
const (
	BrickActive            = "active"
	BrickInactive          = "inactive"
	BrickAwaitingApproval  = "awaiting_approval"
	BrickDefinitionChanged = "definition_changed"
)

// State says where the brick's definitions stand: a candidate first, awaiting_approval while its card can still be
// answered (cardLive) and definition_changed once it cannot, then the active body, which stays in force beside a
// candidate when it is approved.
func (b ExtensionBrick) State(cardLive bool) string {
	switch {
	case b.PendingDigest != "" && b.PendingCardID != "" && cardLive:
		return BrickAwaitingApproval
	case b.PendingDigest != "" || b.Body != "" && !b.Approved():
		return BrickDefinitionChanged
	case b.Body != "":
		return BrickActive
	}
	return BrickInactive
}

const brickColumns = `kind, id, body, digest, approved_digest, revision, sealed_env, sealed_headers, pending_body,
	pending_digest, pending_card_id, paused, paused_by, paused_reason, updated_at`

func scanBrick(row Row) (ExtensionBrick, error) {
	var b ExtensionBrick
	err := row.Scan(&b.Kind, &b.ID, &b.Body, &b.Digest, &b.ApprovedDigest, &b.Revision, &b.SealedEnv, &b.SealedHeaders,
		&b.PendingBody, &b.PendingDigest, &b.PendingCardID, &b.Paused, &b.PausedBy, &b.PausedReason, &b.UpdatedAt)
	return b, err
}

// ExtensionBrick is the brick kind/id; false when there is none.
func (d *DB) ExtensionBrick(ctx context.Context, kind, id string) (ExtensionBrick, bool, error) {
	b, err := scanBrick(d.pool.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
		kind, id))
	if errors.Is(err, ErrNoRows) {
		return ExtensionBrick{}, false, nil
	}
	return b, err == nil, err
}

// CommitExtensionBrick makes body the active, approved definition of the brick and drops any candidate beside it.
// revision is the active one the change was made against (0: none yet).
func (d *DB) CommitExtensionBrick(ctx context.Context, kind, id, body string, revision int64) (ExtensionBrick, error) {
	return d.writeBrick(ctx, kind, id, body, revision, func(tx *Tx, _ ExtensionBrick) error {
		digest := BrickDigest(body)
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET body = $3, digest = $4, approved_digest = $4,
			revision = revision + 1, pending_body = '', pending_digest = '', pending_card_id = '', updated_at = persona_now()
			WHERE kind = $1 AND id = $2`, kind, id, body, digest)
		return err
	})
}

// StageExtensionBrick keeps body as the candidate that waits on card cardID, in place of an earlier candidate; the
// active definition (revision) stays.
func (d *DB) StageExtensionBrick(ctx context.Context, kind, id, body, cardID string, revision int64) (ExtensionBrick, error) {
	return d.writeBrick(ctx, kind, id, body, revision, func(tx *Tx, _ ExtensionBrick) error {
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = $3, pending_digest = $4, pending_card_id = $5,
			updated_at = persona_now() WHERE kind = $1 AND id = $2`, kind, id, body, BrickDigest(body), cardID)
		return err
	})
}

// PromoteExtensionBrick makes the candidate of card cardID the active definition: only the very one the card showed
// (digest), over the active revision it was compared with.
func (d *DB) PromoteExtensionBrick(ctx context.Context, kind, id, cardID, digest string, revision int64) (ExtensionBrick, error) {
	var out ExtensionBrick
	err := d.Transaction(ctx, func(tx *Tx) error {
		cur, err := scanBrick(tx.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
			kind, id))
		if errors.Is(err, ErrNoRows) {
			return ErrBrickChanged
		}
		if err != nil {
			return err
		}
		if cardID == "" || cur.PendingCardID != cardID || cur.PendingDigest != digest || cur.Revision != revision ||
			BrickDigest(cur.PendingBody) != digest {
			return ErrBrickChanged
		}
		out, err = scanBrick(tx.QueryRow(ctx, `UPDATE extension_bricks SET body = pending_body, digest = pending_digest,
			approved_digest = pending_digest, revision = revision + 1, pending_body = '', pending_digest = '',
			pending_card_id = '', updated_at = persona_now() WHERE kind = $1 AND id = $2 RETURNING `+brickColumns, kind, id))
		return err
	})
	return out, err
}

// DiscardExtensionBrick drops the candidate that waits on card cardID ("": whichever waits). A brick that never had an
// active definition goes with it.
func (d *DB) DiscardExtensionBrick(ctx context.Context, kind, id, cardID string) error {
	return d.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM extension_bricks WHERE kind = $1 AND id = $2 AND revision = 0
			AND ($3 = '' OR pending_card_id = $3)`, kind, id, cardID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = '', pending_digest = '', pending_card_id = '',
			updated_at = persona_now() WHERE kind = $1 AND id = $2 AND ($3 = '' OR pending_card_id = $3)
			AND pending_digest <> ''`, kind, id, cardID)
		return err
	})
}

// writeBrick runs write on the brick kind/id, made first when there is none and there is room for one more, once body
// fits and the active revision is the one expected.
func (d *DB) writeBrick(ctx context.Context, kind, id, body string, revision int64,
	write func(*Tx, ExtensionBrick) error) (ExtensionBrick, error) {
	limit, ok := brickLimits[kind]
	if !ok || id == "" {
		return ExtensionBrick{}, fmt.Errorf("no such definition %s/%s", kind, id)
	}
	if len(body) > MaxBrickBody {
		return ExtensionBrick{}, ErrBrickTooLarge
	}
	var out ExtensionBrick
	err := d.Transaction(ctx, func(tx *Tx) error {
		cur, err := scanBrick(tx.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
			kind, id))
		if errors.Is(err, ErrNoRows) {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM extension_bricks WHERE kind = $1`, kind).Scan(&n); err != nil {
				return err
			}
			if n >= limit {
				return fmt.Errorf("%w (%d %s definitions)", ErrBrickLimit, limit, kind)
			}
			cur = ExtensionBrick{Kind: kind, ID: id}
			_, err = tx.Exec(ctx, `INSERT INTO extension_bricks (kind, id, updated_at) VALUES ($1, $2, persona_now())`, kind, id)
		}
		if err != nil {
			return err
		}
		if cur.Revision != revision {
			return ErrBrickChanged
		}
		if err := write(tx, cur); err != nil {
			return err
		}
		out, err = scanBrick(tx.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
			kind, id))
		return err
	})
	return out, err
}
