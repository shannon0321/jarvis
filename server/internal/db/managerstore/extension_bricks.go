package managerstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"strings"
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
	ToolCatalog                               string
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

// freshBreaker, in an update that makes a new definition active: the breaker's pause was of the old one.
const freshBreaker = `paused = CASE paused_by WHEN 'breaker' THEN 0 ELSE paused END,
	paused_reason = CASE paused_by WHEN 'breaker' THEN '' ELSE paused_reason END,
	paused_by = CASE paused_by WHEN 'breaker' THEN '' ELSE paused_by END`

const brickColumns = `kind, id, body, digest, approved_digest, revision, sealed_env, sealed_headers, pending_body,
	pending_digest, pending_card_id, paused, paused_by, paused_reason, updated_at, tool_catalog`

func scanBrick(row db.Row) (ExtensionBrick, error) {
	var b ExtensionBrick
	err := row.Scan(&b.Kind, &b.ID, &b.Body, &b.Digest, &b.ApprovedDigest, &b.Revision, &b.SealedEnv, &b.SealedHeaders,
		&b.PendingBody, &b.PendingDigest, &b.PendingCardID, &b.Paused, &b.PausedBy, &b.PausedReason, &b.UpdatedAt, &b.ToolCatalog)
	return b, err
}

// BrickLimit bounds how many bricks of kind there are; 0 for a kind there is not.
func BrickLimit(kind string) int { return brickLimits[kind] }

// ExtensionBrick is the brick kind/id; false when there is none.
func (d *Store) ExtensionBrick(ctx context.Context, kind, id string) (ExtensionBrick, bool, error) {
	b, err := scanBrick(d.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
		kind, id))
	if errors.Is(err, db.ErrNoRows) {
		return ExtensionBrick{}, false, nil
	}
	return b, err == nil, err
}

// CommitExtensionBrick makes body the active, approved definition of the brick and drops any candidate beside it.
// revision is the active one the change was made against (0: none yet).
func (d *Store) CommitExtensionBrick(ctx context.Context, kind, id, body string, revision int64) (ExtensionBrick, error) {
	return d.writeBrick(ctx, kind, id, body, revision, func(tx *db.Tx, _ ExtensionBrick) error {
		digest := BrickDigest(body)
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET body = $3, digest = $4, approved_digest = $4,
			revision = revision + 1, pending_body = '', pending_digest = '', pending_card_id = '', `+freshBreaker+`,
			updated_at = persona_now() WHERE kind = $1 AND id = $2`, kind, id, body, digest)
		return err
	})
}

// StageExtensionBrick keeps body as the candidate that waits on card cardID, in place of an earlier candidate; the
// active definition (revision) stays.
func (d *Store) StageExtensionBrick(ctx context.Context, kind, id, body, cardID string, revision int64) (ExtensionBrick, error) {
	return d.writeBrick(ctx, kind, id, body, revision, func(tx *db.Tx, _ ExtensionBrick) error {
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = $3, pending_digest = $4, pending_card_id = $5,
			updated_at = persona_now() WHERE kind = $1 AND id = $2`, kind, id, body, BrickDigest(body), cardID)
		return err
	})
}

// PromoteExtensionBrick makes the candidate of card cardID the active definition: only the very one the card showed
// (digest), over the active revision it was compared with.
func (d *Store) PromoteExtensionBrick(ctx context.Context, kind, id, cardID, digest string, revision int64) (ExtensionBrick, error) {
	var out ExtensionBrick
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		cur, err := scanBrick(tx.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
			kind, id))
		if errors.Is(err, db.ErrNoRows) {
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
			pending_card_id = '', `+freshBreaker+`, updated_at = persona_now() WHERE kind = $1 AND id = $2
			RETURNING `+brickColumns, kind, id))
		return err
	})
	return out, err
}

// DiscardExtensionBrick drops the candidate that waits on card cardID ("": whichever waits). A brick that never had an
// active definition goes with it.
func (d *Store) DiscardExtensionBrick(ctx context.Context, kind, id, cardID string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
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
func (d *Store) writeBrick(ctx context.Context, kind, id, body string, revision int64,
	write func(*db.Tx, ExtensionBrick) error) (ExtensionBrick, error) {
	var out ExtensionBrick
	err := d.Transaction(ctx, func(tx *db.Tx) (err error) {
		out, err = writeBrickIn(ctx, tx, kind, id, body, revision, write)
		return err
	})
	return out, err
}

func writeBrickIn(ctx context.Context, tx *db.Tx, kind, id, body string, revision int64,
	write func(*db.Tx, ExtensionBrick) error) (ExtensionBrick, error) {
	limit, ok := brickLimits[kind]
	if !ok || id == "" {
		return ExtensionBrick{}, fmt.Errorf("no such definition %s/%s", kind, id)
	}
	if len(body) > MaxBrickBody {
		return ExtensionBrick{}, ErrBrickTooLarge
	}
	cur, err := scanBrick(tx.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
		kind, id))
	missing := errors.Is(err, db.ErrNoRows)
	if err != nil && !missing {
		return ExtensionBrick{}, err
	}
	if cur.Revision != revision {
		return ExtensionBrick{}, ErrBrickChanged
	}
	if missing || (body != "" && cur.Body == "" && cur.PendingDigest == "") {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM extension_bricks
			WHERE kind = $1 AND (body <> '' OR pending_digest <> '')`, kind).Scan(&n); err != nil {
			return ExtensionBrick{}, err
		}
		if n >= limit {
			return ExtensionBrick{}, fmt.Errorf("%w (%d %s definitions)", ErrBrickLimit, limit, kind)
		}
	}
	if missing {
		cur = ExtensionBrick{Kind: kind, ID: id}
		if _, err := tx.Exec(ctx, `INSERT INTO extension_bricks (kind, id, updated_at) VALUES ($1, $2, persona_now())`, kind, id); err != nil {
			return ExtensionBrick{}, err
		}
	}
	if err := write(tx, cur); err != nil {
		return ExtensionBrick{}, err
	}
	return scanBrick(tx.QueryRow(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 AND id = $2`,
		kind, id))
}

// ExtensionBricks returns a complete inventory of one kind, including pending and paused definitions.
func (d *Store) ExtensionBricks(ctx context.Context, kind string) ([]ExtensionBrick, error) {
	rows, err := d.Query(ctx, `SELECT `+brickColumns+` FROM extension_bricks WHERE kind = $1 ORDER BY id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bricks []ExtensionBrick
	for rows.Next() {
		b, err := scanBrick(rows)
		if err != nil {
			return nil, err
		}
		bricks = append(bricks, b)
	}
	return bricks, rows.Err()
}

// PauseExtensionBrick pauses the observed revision without changing its definition or its catalog.
func (d *Store) PauseExtensionBrick(ctx context.Context, kind, id, by, reason string, revision int64) (bool, error) {
	tag, err := d.Exec(ctx, `UPDATE extension_bricks SET paused = 1, paused_by = $3, paused_reason = $4, updated_at = persona_now()
		WHERE kind = $1 AND id = $2 AND revision = $5 AND paused = 0`, kind, id, by, reason, revision)
	return err == nil && tag.RowsAffected() != 0, err
}

// SourceChange is one member of an atomic source edit. Empty Body deactivates the definition.
type SourceChange struct {
	ID, Body, Catalog, SealedEnv, SealedHeaders string
	Revision                                    int64
	// OwnerOnboarding is the Manager's authorization of passwordless personal-node onboarding.
	OwnerOnboarding bool
}

func (d *Store) StageExtensionSources(ctx context.Context, changes []SourceChange, card string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		for _, c := range changes {
			if _, err := writeBrickIn(ctx, tx, BrickSource, c.ID, c.Body, c.Revision, func(tx *db.Tx, _ ExtensionBrick) error {
				_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = $2, pending_digest = $3,
					pending_card_id = $4, updated_at = persona_now() WHERE kind = 'source' AND id = $1`,
					c.ID, c.Body, BrickDigest(c.Body), card)
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveExtensionSources applies an entire edit against the same revisions used for its diff. When a card
// was required, all staged members must still match that card and the exact proposed definitions.
func (d *Store) SaveExtensionSources(ctx context.Context, changes []SourceChange, card string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		for _, c := range changes {
			if _, err := writeBrickIn(ctx, tx, BrickSource, c.ID, c.Body, c.Revision, func(tx *db.Tx, cur ExtensionBrick) error {
				digest := BrickDigest(c.Body)
				if card != "" && (cur.PendingCardID != card || cur.PendingDigest != digest || cur.PendingBody != c.Body) {
					return ErrBrickChanged
				}
				if card == "" && c.Body != "" && !cur.Approved() && !c.OwnerOnboarding {
					return ErrBrickChanged
				}
				_, err := tx.Exec(ctx, `UPDATE extension_bricks SET body = $2, digest = $3, approved_digest = $3,
					tool_catalog = $4, sealed_env = $5, sealed_headers = $6, revision = revision + 1, pending_body = '',
					pending_digest = '', pending_card_id = '',
					paused = CASE WHEN paused_by = 'breaker' THEN 0 ELSE paused END,
					paused_reason = CASE WHEN paused_by = 'breaker' THEN '' ELSE paused_reason END,
					paused_by = CASE WHEN paused_by = 'breaker' THEN '' ELSE paused_by END, updated_at = persona_now()
					WHERE kind = 'source' AND id = $1`, c.ID, c.Body, digest, c.Catalog, c.SealedEnv, c.SealedHeaders)
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *Store) PublishExtensionSourceCatalog(ctx context.Context, id string, rev int64, catalog string) (bool, error) {
	tag, err := d.Exec(ctx, `UPDATE extension_bricks SET tool_catalog = $3
		WHERE kind = 'source' AND id = $1 AND revision = $2 AND paused = 0 AND tool_catalog <> $3`, id, rev, catalog)
	return err == nil && tag.RowsAffected() != 0, err
}

func (d *Store) DiscardExtensionSources(ctx context.Context, card string) error {
	if card == "" {
		return errors.New("an MCP source approval card ID is required")
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM extension_bricks WHERE kind = 'source' AND revision = 0 AND pending_card_id = $1`, card); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = '', pending_digest = '', pending_card_id = '', updated_at = persona_now()
			WHERE kind = 'source' AND pending_card_id = $1`, card)
		return err
	})
}

// BrickChange is one definition's change in a write that happens whole or not at all. Body becomes the active,
// approved definition; with Card it must still be the candidate that card showed. Remove deletes the brick instead.
// Revision is the active one the change was made against.
type BrickChange struct {
	ID, Body, Card string
	Revision       int64
	Remove         bool
}

// ApplyExtensionBricks makes every change of kind, or none: one made against a definition or a candidate that changed
// meanwhile fails them all with ErrBrickChanged.
func (d *Store) ApplyExtensionBricks(ctx context.Context, kind string, changes []BrickChange) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		for _, c := range changes {
			if err := applyBrick(ctx, tx, kind, c); err != nil {
				return fmt.Errorf("%s: %w", c.ID, err)
			}
		}
		return nil
	})
}

func applyBrick(ctx context.Context, tx *db.Tx, kind string, c BrickChange) error {
	if c.Remove {
		tag, err := tx.Exec(ctx, `DELETE FROM extension_bricks WHERE kind = $1 AND id = $2 AND revision = $3`,
			kind, c.ID, c.Revision)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrBrickChanged
		}
		return err
	}
	digest := BrickDigest(c.Body)
	_, err := writeBrickIn(ctx, tx, kind, c.ID, c.Body, c.Revision, func(tx *db.Tx, cur ExtensionBrick) error {
		if c.Card != "" && (cur.PendingCardID != c.Card || cur.PendingDigest != digest || BrickDigest(cur.PendingBody) != digest) {
			return ErrBrickChanged
		}
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET body = $3, digest = $4, approved_digest = $4,
			revision = revision + 1, pending_body = '', pending_digest = '', pending_card_id = '', `+freshBreaker+`,
			updated_at = persona_now() WHERE kind = $1 AND id = $2`, kind, c.ID, c.Body, digest)
		return err
	})
	return err
}

// BundleChange is one definition of a bundle: a write of several kinds that happens whole or not at all. Body becomes
// the active definition, an empty source body deactivating it, and Remove deletes the brick. Revision is the active one
// the change was made against. Staged waits on the card as a candidate first. A source's catalog and sealed values go
// with it.
type BundleChange struct {
	Kind, ID, Body                    string
	Revision                          int64
	Remove, Staged                    bool
	Catalog, SealedEnv, SealedHeaders string
	OwnerOnboarding                   bool
}

// BundleDigest pins what a bundle makes of every definition it touches.
func BundleDigest(changes []BundleChange) string {
	lines := make([]string, len(changes))
	for i, c := range changes {
		made := BrickDigest(c.Body)
		if c.Remove {
			made = "removed"
		}
		lines[i] = c.Kind + " " + c.ID + " " + made
	}
	slices.Sort(lines)
	return BrickDigest(strings.Join(lines, "\n"))
}

// StageExtensionBundle keeps each staged change as the candidate of card card, in place of an earlier one; the
// definitions in force stay.
func (d *Store) StageExtensionBundle(ctx context.Context, changes []BundleChange, card string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		for _, c := range changes {
			if !c.Staged {
				continue
			}
			if _, err := writeBrickIn(ctx, tx, c.Kind, c.ID, c.Body, c.Revision, func(tx *db.Tx, _ ExtensionBrick) error {
				_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = $3, pending_digest = $4, pending_card_id = $5,
					updated_at = persona_now() WHERE kind = $1 AND id = $2`, c.Kind, c.ID, c.Body, BrickDigest(c.Body), card)
				return err
			}); err != nil {
				return fmt.Errorf("%s: %w", c.ID, err)
			}
		}
		return nil
	})
}

// PromoteExtensionBundle makes every change, or none. With a card, digest must be that of exactly these changes, and
// the card's candidates exactly the staged ones: anything changed meanwhile fails the whole with ErrBrickChanged.
// Without one the changes need no approval.
func (d *Store) PromoteExtensionBundle(ctx context.Context, changes []BundleChange, card, digest string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if card != "" {
			staged, waiting := 0, 0
			for _, c := range changes {
				if c.Staged {
					staged++
				}
			}
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM extension_bricks WHERE pending_card_id = $1`, card).Scan(&waiting); err != nil {
				return err
			}
			if BundleDigest(changes) != digest || waiting != staged {
				return ErrBrickChanged
			}
		}
		for _, c := range changes {
			if err := promoteBundled(ctx, tx, c, card); err != nil {
				return fmt.Errorf("%s: %w", c.ID, err)
			}
		}
		return nil
	})
}

func promoteBundled(ctx context.Context, tx *db.Tx, c BundleChange, card string) error {
	if c.Remove {
		return applyBrick(ctx, tx, c.Kind, BrickChange{ID: c.ID, Revision: c.Revision, Remove: true})
	}
	digest := BrickDigest(c.Body)
	_, err := writeBrickIn(ctx, tx, c.Kind, c.ID, c.Body, c.Revision, func(tx *db.Tx, cur ExtensionBrick) error {
		if c.Staged && card != "" && (cur.PendingCardID != card || cur.PendingDigest != digest || cur.PendingBody != c.Body) {
			return ErrBrickChanged
		}
		// A cardless source must be in force already or authorized by the Manager for local onboarding.
		if !c.Staged && c.Kind == BrickSource && c.Body != "" && !cur.Approved() && !c.OwnerOnboarding {
			return ErrBrickChanged
		}
		if _, err := tx.Exec(ctx, `UPDATE extension_bricks SET body = $3, digest = $4, approved_digest = $4,
			revision = revision + 1, pending_body = '', pending_digest = '', pending_card_id = '', `+freshBreaker+`,
			updated_at = persona_now() WHERE kind = $1 AND id = $2`, c.Kind, c.ID, c.Body, digest); err != nil {
			return err
		}
		if c.Kind != BrickSource {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET tool_catalog = $3, sealed_env = $4, sealed_headers = $5
			WHERE kind = $1 AND id = $2`, c.Kind, c.ID, c.Catalog, c.SealedEnv, c.SealedHeaders)
		return err
	})
	return err
}

// DiscardExtensionBundle drops every candidate of card card, of every kind, and with it each brick that never had an
// active definition: nothing of the bundle stays.
func (d *Store) DiscardExtensionBundle(ctx context.Context, card string) error {
	if card == "" {
		return errors.New("a bundle's card ID is required")
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM extension_bricks WHERE revision = 0 AND pending_card_id = $1`, card); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE extension_bricks SET pending_body = '', pending_digest = '', pending_card_id = '',
			updated_at = persona_now() WHERE pending_card_id = $1`, card)
		return err
	})
}
