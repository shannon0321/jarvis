package managerstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
)

const assistantViewBytes = 64 << 10

var (
	ErrAssistantViewNotFound = errors.New("assistant view not found")
	ErrAssistantViewVersion  = errors.New("assistant view version changed")
)

type AssistantViewRow struct {
	ID           string          `json:"id"`
	Conversation string          `json:"conversation"`
	MachineID    string          `json:"machine_id"`
	View         json.RawMessage `json:"view"`
	Version      int64           `json:"version"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

func checkAssistantViewJSON(view json.RawMessage) error {
	if len(view) > assistantViewBytes {
		return fmt.Errorf("assistant view has at most %d bytes", assistantViewBytes)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(view, &object); err != nil || object == nil {
		return errors.New("assistant view must be a JSON object")
	}
	return nil
}

const assistantViewColumns = `id, conversation, machine_id, view, version, created_at, updated_at`

func scanAssistantView(row db.Row) (*AssistantViewRow, error) {
	var v AssistantViewRow
	err := row.Scan(&v.ID, &v.Conversation, &v.MachineID, &v.View, &v.Version, &v.CreatedAt, &v.UpdatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return nil, ErrAssistantViewNotFound
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// AssistantView requires its conversation, so an id from another conversation never grants access.
func (d *Store) AssistantView(ctx context.Context, conversation, id string) (*AssistantViewRow, error) {
	return scanAssistantView(d.QueryRow(ctx, `SELECT `+assistantViewColumns+` FROM assistant_views WHERE conversation = $1 AND id = $2`, conversation, id))
}

func (d *Store) AssistantViews(ctx context.Context, conversation string) ([]AssistantViewRow, error) {
	rows, err := d.Query(ctx, `SELECT `+assistantViewColumns+` FROM assistant_views WHERE conversation = $1 ORDER BY created_at, id`, conversation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssistantViewRow{}
	for rows.Next() {
		v, err := scanAssistantView(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// AssistantViewKey names one stored state of a card without its contents.
type AssistantViewKey struct {
	ID      string
	Version int64
	// Xmin is the storage revision of the row. Any rewrite changes it, including one that keeps
	// Version (a migration, a manual repair), so a cached copy is checked against both.
	Xmin uint32
}

// AssistantViewKeyed is a card together with the key of the row version it was read from.
type AssistantViewKeyed struct {
	AssistantViewRow
	Xmin uint32
}

// AssistantViewKeys lists the conversation's cards without loading each card's contents.
func (d *Store) AssistantViewKeys(ctx context.Context, conversation string) ([]AssistantViewKey, error) {
	rows, err := d.Query(ctx, `SELECT id, version, row_revision FROM assistant_views WHERE conversation = $1`, conversation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssistantViewKey{}
	for rows.Next() {
		var k AssistantViewKey
		if err := rows.Scan(&k.ID, &k.Version, &k.Xmin); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// AssistantViewsByID reads the named cards of one conversation; an id of another conversation reads nothing.
// Ids that no longer exist are left out.
func (d *Store) AssistantViewsByID(ctx context.Context, conversation string, ids []string) ([]AssistantViewKeyed, error) {
	out := []AssistantViewKeyed{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := d.Query(ctx, `SELECT `+assistantViewColumns+`, row_revision FROM assistant_views WHERE conversation = $1 AND id  IN (SELECT value FROM json_each($2))`, conversation, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var v AssistantViewKeyed
		if err := rows.Scan(&v.ID, &v.Conversation, &v.MachineID, &v.View, &v.Version, &v.CreatedAt, &v.UpdatedAt, &v.Xmin); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type AssistantViewBlockRow struct {
	Conversation string
	Key          string
	MachineID    string
	ItemID       string
	Index        int
	View         json.RawMessage
	CreatedAt    time.Time
}

// RegisterAssistantViewBlock is called only after a trusted node item was checked by the assistant.
// Replays do not change the original definition or clear the user's selection.
func (d *Store) RegisterAssistantViewBlock(ctx context.Context, b AssistantViewBlockRow) (bool, error) {
	if b.Conversation == "" || b.MachineID == "" || b.ItemID == "" || b.Key != wire.AssistantBlockKey(b.ItemID, b.Index) || b.Index < 0 || b.Index >= 3 || b.CreatedAt.IsZero() {
		return false, errors.New("assistant block needs trusted provenance and a stable key")
	}
	if err := checkAssistantViewJSON(b.View); err != nil {
		return false, err
	}
	tag, err := d.Exec(ctx, `INSERT INTO assistant_view_blocks (conversation,key,machine_id,item_id,block_index,view,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(conversation,key) DO NOTHING`, b.Conversation, b.Key, b.MachineID, b.ItemID, b.Index, b.View, b.CreatedAt)
	return tag.RowsAffected() == 1, err
}

// AssistantCard reads either a live card or an immutable transcript card from this conversation.
func (d *Store) AssistantCard(ctx context.Context, conversation, key string) (*AssistantViewRow, error) {
	v, err := d.AssistantView(ctx, conversation, key)
	if !errors.Is(err, ErrAssistantViewNotFound) {
		return v, err
	}
	var row AssistantViewRow
	err = d.QueryRow(ctx, `SELECT key,conversation,machine_id,view,created_at FROM assistant_view_blocks
		WHERE conversation=$1 AND key=$2`, conversation, key).Scan(&row.ID, &row.Conversation, &row.MachineID, &row.View, &row.CreatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return nil, ErrAssistantViewNotFound
	}
	if err != nil {
		return nil, err
	}
	row.Version = 1
	row.UpdatedAt = row.CreatedAt
	return &row, nil
}

func (d *Store) AssistantViewBlockKeys(ctx context.Context, conversation string) ([]string, error) {
	rows, err := d.Query(ctx, `SELECT key FROM assistant_view_blocks WHERE conversation=$1 ORDER BY created_at,key`, conversation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// RecordAssistantViewErrors keeps the problems of one assistant reply's views until the conversation is told
// (PeekAssistantViewErrors, AckAssistantViewErrors). The same problems replayed are not reported again; changed ones
// are. An empty list means the reply drew valid views only: that clears its own problems and, with a time, those of
// replies written before at, now and when they are recorded later (the conversation's pass mark). A zero at clears only
// its own.
func (d *Store) RecordAssistantViewErrors(ctx context.Context, conversation, machine, item string, problems []string, at time.Time) error {
	if conversation == "" || machine == "" || item == "" {
		return nil
	}
	tx, err := d.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if len(problems) == 0 {
		if at.IsZero() { // a replay without a time: only its own, the mark stays
			if _, err := tx.Exec(ctx, `UPDATE assistant_view_errors SET reported=true
				WHERE conversation=$1 AND machine_id=$2 AND item_id=$3 AND NOT reported`, conversation, machine, item); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		// Advance the pass mark and retire the preceding errors in one write transaction.
		if _, err := tx.Exec(ctx, `INSERT INTO assistant_view_error_marks (conversation,machine_id,passed_at) VALUES($1,$2,$3)
			ON CONFLICT(conversation,machine_id) DO UPDATE SET passed_at=max(assistant_view_error_marks.passed_at,excluded.passed_at)`,
			conversation, machine, at); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE assistant_view_errors SET reported=true
			WHERE conversation=$1 AND machine_id=$2 AND NOT reported AND (item_id=$3 OR created_at<$4)`, conversation, machine, item, at); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	bounded := make([]string, min(len(problems), 20))
	for i := range bounded {
		text := []rune(problems[i])
		bounded[i] = string(text[:min(len(text), 2000)])
	}
	raw, err := json.Marshal(bounded)
	if err != nil {
		return err
	}
	var passed time.Time
	err = tx.QueryRow(ctx, `SELECT passed_at FROM assistant_view_error_marks WHERE conversation=$1 AND machine_id=$2`,
		conversation, machine).Scan(&passed)
	if err != nil && !errors.Is(err, db.ErrNoRows) {
		return err
	}
	redone := !at.IsZero() && !at.After(passed) // written no later than a reply that passed (or than itself, passing)
	if _, err := tx.Exec(ctx, `INSERT INTO assistant_view_errors (conversation,machine_id,item_id,errors,reported,created_at)
		VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(conversation,machine_id,item_id) DO UPDATE
		SET errors=excluded.errors,reported=excluded.reported WHERE NOT persona_json_equal(assistant_view_errors.errors,excluded.errors)`,
		conversation, machine, item, string(raw), redone, at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AssistantViewErrorRow is one reply's unreported view problems; Digest names them as read (AckAssistantViewErrors).
type AssistantViewErrorRow struct {
	ItemID    string
	Errors    []string
	Digest    string
	CreatedAt time.Time
}

// assistantViewErrorsKept is how long unreported problems wait for the conversation's next message.
const assistantViewErrorsKept = 7 * 24 * time.Hour

// PeekAssistantViewErrors reads the oldest unreported problems of a conversation on a machine, at most limit replies.
// It changes nothing: a read for a message that is never delivered must not count as told.
func (d *Store) PeekAssistantViewErrors(ctx context.Context, conversation, machine string, limit int) ([]AssistantViewErrorRow, error) {
	if conversation == "" || machine == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := d.Query(ctx, `SELECT item_id,errors,created_at FROM assistant_view_errors
		WHERE conversation=$1 AND machine_id=$2 AND NOT reported AND created_at>$3
		ORDER BY created_at,item_id LIMIT $4`, conversation, machine, time.Now().Add(-assistantViewErrorsKept), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AssistantViewErrorRow
	for rows.Next() {
		var r AssistantViewErrorRow
		var raw []byte
		if err := rows.Scan(&r.ItemID, &raw, &r.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &r.Errors); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		r.Digest = hex.EncodeToString(sum[:])
		out = append(out, r)
	}
	return out, rows.Err()
}

// AckAssistantViewErrors marks problems told once the message carrying them was delivered. Only those still as they
// were read (item and digest) are marked: problems recorded since stay for the next message.
func (d *Store) AckAssistantViewErrors(ctx context.Context, conversation, machine string, items, digests []string) (int64, error) {
	if conversation == "" || machine == "" || len(items) == 0 || len(items) != len(digests) {
		return 0, nil
	}
	tag, err := d.Exec(ctx, `UPDATE assistant_view_errors AS e SET reported=true
		FROM json_each($3) AS item JOIN json_each($4) AS digest ON digest.key=item.key
		WHERE e.conversation=$1 AND e.machine_id=$2 AND NOT e.reported AND e.item_id=item.value
		AND persona_sha256(e.errors)=digest.value`, conversation, machine, items, digests)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
