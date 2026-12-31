package managerstore

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strconv"
	"strings"
	"time"
)

// External A2A (assistant/peera2a): the owner's registry of external collaborating Agents, the tasks Persona delegated
// to them under persona.a2a.v1 and the state each callback reported. Rows are written by assistant/peera2a, which owns
// every state transition; this file only reads and writes them. inbox_triage is the owner's Inbox view's
// (assistant/inboxview) record of how an item was dealt with.

// A2APeer is one external collaborating Agent. AuthTokenSealed is sealed with the manager's secret key.
type A2APeer struct {
	ConfigVersion      int64
	IdentityGeneration int64
	ID                 string
	Name               string
	Description        string
	EndpointURL        string
	CardURL            string
	Capabilities       json.RawMessage
	AuthTokenSealed    string
	Enabled            bool
	MaxPerHour         int
	CardCheckedAt      *time.Time
	CardError          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	// The A2A v1.0 entry (migration a2a_v1): the binding that reaches the peer, its trust zone and egress policy,
	// the card last read (raw JSON) with its hash, the hash and card the owner approved, whether a security-critical
	// change waits for the owner's review, the card signature policy, and V1, the rest of the entry as JSON.
	Binding          string
	TrustZone        string
	EgressPolicy     string
	CardJSON         json.RawMessage
	CardSHA256       string
	ApprovedSHA256   string
	ApprovedCardJSON json.RawMessage
	ReviewState      string
	JWSMode          string
	PinnedThumbprint string
	V1               json.RawMessage
}

// PeerTask is one row of external_a2a_tasks.
type PeerTask struct {
	IdentityGeneration int64
	ID                 string
	IdempotencyKey     string
	Epoch              int64
	PeerID             string
	Intent             string
	Instruction        string
	Input              json.RawMessage
	Constraints        json.RawMessage
	RequestSHA256      string
	CallbackKind       string
	CallbackID         string
	OriginKind         string
	MachineID          string
	SessionID          string
	State              string
	ExternalTaskID     string
	Summary            string
	Output             json.RawMessage
	Error              string
	PolicyRule         string
	Attempt            int64
	NextAttemptAt      *time.Time
	RoutedEpoch        int64
	RouteTarget        string
	RoutedAt           *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
	FinishedAt         *time.Time
	// The A2A v1.0 columns (migration a2a_v1): the binding the task went by, the peer's own state name
	// (TASK_STATE_…), the peer's context, the skill the sender aimed at, the messages Persona sent (A2A Message JSON,
	// oldest first), the reverse pull-lease that holds it and whether the owner asked to cancel it.
	Binding         string
	A2AState        string
	ContextID       string
	SkillHint       string
	Messages        json.RawMessage
	LeaseID         string
	LeaseExpiresAt  *time.Time
	CancelRequested bool
}

// PeerTaskEvent is one recorded change of a task: its dispatch answer, a callback, or the owner's or Persona's own.
type PeerTaskEvent struct {
	TaskID         string
	Seq            int64
	Source         string
	IdempotencyKey string
	State          string
	Summary        string
	Error          string
	HTTPStatus     int
	At             time.Time
}

// PeerTaskFilter narrows PeerTasks. Empty fields match everything; Limit defaults to 100.
type PeerTaskFilter struct {
	States []string
	PeerID string
	Before time.Time
	Limit  int
}

// InboxTriage is how one Inbox item was dealt with.
type InboxTriage struct {
	ExpectedLast    *string // an assigned worker may only settle the delivered version
	ItemID          string
	State           string
	TriageNote      string
	HandledBy       string
	HandledAt       *time.Time
	LinkedA2ATaskID string
	LinkedTodoID    string
	UpdatedAt       time.Time
}

const peerColumns = `id, name, description, endpoint_url, card_url, capabilities_json, auth_token_sealed, enabled,
	max_per_hour, card_checked_at, card_error, created_at, updated_at, binding, trust_zone, egress_policy, card_json,
	card_sha256, approved_sha256, approved_card_json, review_state, jws_mode, pinned_thumbprint, v1_json, config_version, identity_generation`

const peerTaskColumns = `id, idempotency_key, epoch, peer_id, intent, instruction, input_json, constraints_json,
	request_sha256, callback_kind, callback_id, origin_kind, machine_id, session_id, state, external_task_id, summary,
	output_json, error, policy_rule, attempt, next_attempt_at, routed_epoch, route_target, routed_at, created_at,
	updated_at, finished_at, binding, a2a_state, context_id, skill_hint, messages_json, lease_id, lease_expires_at,
	cancel_requested, identity_generation`

func scanPeer(row db.Row) (A2APeer, bool, error) {
	var p A2APeer
	var caps, card, approved, v1 string
	var enabled int
	err := row.Scan(&p.ID, &p.Name, &p.Description, &p.EndpointURL, &p.CardURL, &caps, &p.AuthTokenSealed, &enabled,
		&p.MaxPerHour, &p.CardCheckedAt, &p.CardError, &p.CreatedAt, &p.UpdatedAt, &p.Binding, &p.TrustZone,
		&p.EgressPolicy, &card, &p.CardSHA256, &p.ApprovedSHA256, &approved, &p.ReviewState, &p.JWSMode,
		&p.PinnedThumbprint, &v1, &p.ConfigVersion, &p.IdentityGeneration)
	if errors.Is(err, db.ErrNoRows) {
		return A2APeer{}, false, nil
	}
	if err != nil {
		return A2APeer{}, false, err
	}
	p.Capabilities, p.Enabled = json.RawMessage(caps), enabled != 0
	p.CardJSON, p.ApprovedCardJSON, p.V1 = json.RawMessage(card), json.RawMessage(approved), json.RawMessage(v1)
	return p, true, nil
}

func scanPeerTask(row db.Row) (PeerTask, bool, error) {
	var t PeerTask
	var input, constraints, output, messages string
	var cancel int
	err := row.Scan(&t.ID, &t.IdempotencyKey, &t.Epoch, &t.PeerID, &t.Intent, &t.Instruction, &input, &constraints,
		&t.RequestSHA256, &t.CallbackKind, &t.CallbackID, &t.OriginKind, &t.MachineID, &t.SessionID, &t.State,
		&t.ExternalTaskID, &t.Summary, &output, &t.Error, &t.PolicyRule, &t.Attempt, &t.NextAttemptAt, &t.RoutedEpoch,
		&t.RouteTarget, &t.RoutedAt, &t.CreatedAt, &t.UpdatedAt, &t.FinishedAt, &t.Binding, &t.A2AState, &t.ContextID,
		&t.SkillHint, &messages, &t.LeaseID, &t.LeaseExpiresAt, &cancel, &t.IdentityGeneration)
	if errors.Is(err, db.ErrNoRows) {
		return PeerTask{}, false, nil
	}
	if err != nil {
		return PeerTask{}, false, err
	}
	t.Input, t.Constraints, t.Output = json.RawMessage(input), json.RawMessage(constraints), json.RawMessage(output)
	t.Messages, t.CancelRequested = json.RawMessage(messages), cancel != 0
	return t, true, nil
}

func scanPeerTasks(rows db.Rows, err error) ([]PeerTask, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerTask{}
	for rows.Next() {
		t, _, err := scanPeerTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func peerTaskArgs(t PeerTask) []any {
	return []any{t.ID, t.IdempotencyKey, t.Epoch, t.PeerID, t.Intent, t.Instruction, jsonText(t.Input, "{}"),
		jsonText(t.Constraints, "{}"), t.RequestSHA256, t.CallbackKind, t.CallbackID, t.OriginKind, t.MachineID,
		t.SessionID, t.State, t.ExternalTaskID, t.Summary, jsonText(t.Output, "{}"), t.Error, t.PolicyRule, t.Attempt,
		t.NextAttemptAt, t.RoutedEpoch, t.RouteTarget, t.RoutedAt, t.CreatedAt, t.UpdatedAt, t.FinishedAt,
		cmp.Or(t.Binding, "persona-push-v1"), t.A2AState, t.ContextID, t.SkillHint, jsonText(t.Messages, "[]"), t.LeaseID,
		t.LeaseExpiresAt, boolInt(t.CancelRequested), t.IdentityGeneration}
}

// A2APeers lists the registered peers by id.
func (d *Store) A2APeers(ctx context.Context) ([]A2APeer, error) {
	rows, err := d.Query(ctx, `SELECT `+peerColumns+` FROM a2a_peers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []A2APeer{}
	for rows.Next() {
		p, _, err := scanPeer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// A2APeer reads one peer.
func (d *Store) A2APeer(ctx context.Context, id string) (A2APeer, bool, error) {
	return scanPeer(d.QueryRow(ctx, `SELECT `+peerColumns+` FROM a2a_peers WHERE id = $1`, id))
}

func peerArgs(p A2APeer) []any {
	return []any{p.ID, p.Name, p.Description, p.EndpointURL, p.CardURL, jsonText(p.Capabilities, "[]"), p.AuthTokenSealed,
		boolInt(p.Enabled), p.MaxPerHour, p.CardCheckedAt, p.CardError, p.CreatedAt, p.UpdatedAt,
		cmp.Or(p.Binding, "persona-push-v1"), cmp.Or(p.TrustZone, "external"), cmp.Or(p.EgressPolicy, "public_only"),
		jsonText(p.CardJSON, "{}"), p.CardSHA256, p.ApprovedSHA256, jsonText(p.ApprovedCardJSON, "{}"), p.ReviewState,
		cmp.Or(p.JWSMode, "verify_if_present"), p.PinnedThumbprint, jsonText(p.V1, "{}"), p.ConfigVersion, p.IdentityGeneration}
}

func (t *PeerA2ATx) InsertPeer(p A2APeer) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO a2a_peers (`+peerColumns+`) VALUES ($1, $2,$3, $4,$5, $6,$7, $8,$9, $10,
		$11, $12,$13, $14,$15, $16,$17, $18,$19, $20,$21, $22,$23, $24,$25, $26)`, peerArgs(p)...)
	return err
}

// ReplacePeer never inserts. Pull observations belong to the lease writer even when a card was read concurrently.
func (t *PeerA2ATx) ReplacePeer(p A2APeer) (bool, error) {
	res, err := t.tx.Exec(t.ctx, `UPDATE a2a_peers SET name = $2, description = $3, endpoint_url = $4, card_url = $5,
		capabilities_json = $6, auth_token_sealed = $7, enabled = $8, max_per_hour = $9, card_checked_at = $10, card_error = $11,
		updated_at = $13, trust_zone = $15, egress_policy = $16, card_json = $17, card_sha256=$18, approved_sha256=$19,
		approved_card_json = $20, review_state = $21, jws_mode = $22, pinned_thumbprint = $23,
		v1_json=CASE WHEN binding='reverse-pull-lease' THEN v1_json ELSE $24 END,config_version=config_version+1
		WHERE id = $1 AND created_at = $12 AND binding = $14 AND config_version = $25 AND identity_generation = $26`, peerArgs(p)...)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() == 1, nil
}

func (t *PeerA2ATx) DeletePeer(p A2APeer) (bool, error) {
	res, err := t.tx.Exec(t.ctx, `DELETE FROM a2a_peers WHERE id = $1 AND config_version = $2 AND identity_generation = $3`, p.ID, p.ConfigVersion, p.IdentityGeneration)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() == 1, nil
}

// PeerA2ATx reads and writes the external A2A tasks inside one immediate write transaction.
type PeerA2ATx struct {
	ctx context.Context
	tx  *db.Tx
}

// PeerA2ATransaction runs fn in one immediate write transaction: every read in it sees the rows fn writes.
func (d *Store) PeerA2ATransaction(ctx context.Context, fn func(*PeerA2ATx) error) error {
	return d.Transaction(ctx, func(tx *db.Tx) error { return fn(&PeerA2ATx{ctx: ctx, tx: tx}) })
}

// Peer reads one peer inside the transaction.
func (t *PeerA2ATx) Peer(id string) (A2APeer, bool, error) {
	return scanPeer(t.tx.QueryRow(t.ctx, `SELECT `+peerColumns+` FROM a2a_peers WHERE id = $1`, id))
}

// Task reads one task.
func (t *PeerA2ATx) Task(id string) (PeerTask, bool, error) {
	return scanPeerTask(t.tx.QueryRow(t.ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks WHERE id = $1`, id))
}

// TaskByIdempotencyKey reads the task created with key, if any.
func (t *PeerA2ATx) TaskByIdempotencyKey(key string) (PeerTask, bool, error) {
	return scanPeerTask(t.tx.QueryRow(t.ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE idempotency_key = $1`, key))
}

// InsertTask stores a new task; its id and idempotency key must be unused.
func (t *PeerA2ATx) InsertTask(p PeerTask) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO external_a2a_tasks (`+peerTaskColumns+`) VALUES ($1, $2, $3, $4, $5, $6,
		$7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28,
		$29, $30, $31, $32, $33, $34, $35, $36, $37)`,
		peerTaskArgs(p)...)
	return err
}

// UpdateTask replaces every mutable column of the task with id p.ID.
func (t *PeerA2ATx) UpdateTask(p PeerTask) error {
	res, err := t.tx.Exec(t.ctx, `UPDATE external_a2a_tasks SET epoch = $3, peer_id = $4, intent = $5,
		instruction = $6, input_json = $7, constraints_json = $8, request_sha256 = $9, callback_kind = $10,
		callback_id = $11, origin_kind = $12, machine_id = $13, session_id = $14, state = $15, external_task_id = $16,
		summary = $17, output_json = $18, error = $19, policy_rule = $20, attempt = $21, next_attempt_at = $22,
		routed_epoch = $23, route_target = $24, routed_at = $25, updated_at = $27, finished_at = $28, binding = $29,
		a2a_state = $30, context_id = $31, skill_hint = $32, messages_json = $33, lease_id = $34, lease_expires_at = $35,
		cancel_requested = $36
		WHERE id = $1 AND idempotency_key = $2 AND identity_generation = $37`, peerTaskArgs(p)...)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return db.ErrNoRows
	}
	return nil
}

// CountPeerTasksSince counts the tasks delegated to a peer since a moment (its sliding-window budget); tasks the
// outbound red lines blocked never left and do not count.
func (t *PeerA2ATx) CountPeerTasksSince(peerID string, since time.Time) (int, error) {
	var n int
	err := t.tx.QueryRow(t.ctx, `SELECT count(*) FROM external_a2a_tasks
		WHERE peer_id = $1 AND created_at >= $2 AND state <> 'blocked_dlp'`, peerID, since).Scan(&n)
	return n, err
}

// EventByKey reads the event a callback recorded under its idempotency key, if any.
func (t *PeerA2ATx) EventByKey(taskID, key string) (PeerTaskEvent, bool, error) {
	var e PeerTaskEvent
	err := t.tx.QueryRow(t.ctx, `SELECT task_id, seq, source, idempotency_key, state, summary, error, http_status, at
		FROM external_a2a_events WHERE task_id = $1 AND idempotency_key = $2`, taskID, key).Scan(&e.TaskID, &e.Seq,
		&e.Source, &e.IdempotencyKey, &e.State, &e.Summary, &e.Error, &e.HTTPStatus, &e.At)
	if errors.Is(err, db.ErrNoRows) {
		return PeerTaskEvent{}, false, nil
	}
	return e, err == nil, err
}

// AddEvent appends an event to its task's history (Seq is the next one).
func (t *PeerA2ATx) AddEvent(e PeerTaskEvent) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO external_a2a_events (task_id, seq, source, idempotency_key, state, summary,
		error, http_status, at) VALUES ($1, (SELECT coalesce(max(seq), 0) + 1 FROM external_a2a_events WHERE task_id = $1),
		$2, $3, $4, $5, $6, $7, $8)`, e.TaskID, e.Source, e.IdempotencyKey, e.State, e.Summary, e.Error, e.HTTPStatus, e.At)
	return err
}

// PeerTask reads one task outside a transaction.
func (d *Store) PeerTask(ctx context.Context, id string) (PeerTask, bool, error) {
	return scanPeerTask(d.QueryRow(ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks WHERE id = $1`, id))
}

// PeerTasks lists tasks, most recently changed first.
func (d *Store) PeerTasks(ctx context.Context, f PeerTaskFilter) ([]PeerTask, error) {
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if len(f.States) > 0 {
		var marks []string
		for _, s := range f.States {
			marks = append(marks, arg(s))
		}
		where = append(where, "state IN ("+strings.Join(marks, ", ")+")")
	}
	if f.PeerID != "" {
		where = append(where, "peer_id = "+arg(f.PeerID))
	}
	if !f.Before.IsZero() {
		where = append(where, "updated_at < "+arg(f.Before))
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT ` + peerTaskColumns + ` FROM external_a2a_tasks`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY updated_at DESC, id DESC LIMIT " + arg(limit)
	return scanPeerTasks(d.Query(ctx, query, args...))
}

// PeerTasksDue lists the pending tasks whose next dispatch attempt is due, oldest first.
func (d *Store) PeerTasksDue(ctx context.Context, now time.Time, limit int) ([]PeerTask, error) {
	return scanPeerTasks(d.Query(ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE state = 'pending' AND next_attempt_at IS NOT NULL AND next_attempt_at <= $1
		ORDER BY next_attempt_at, id LIMIT $2`, now, limit))
}

// PeerTasksUnrouted lists the tasks whose latest reported state has not reached its callback target yet.
func (d *Store) PeerTasksUnrouted(ctx context.Context, limit int) ([]PeerTask, error) {
	return scanPeerTasks(d.Query(ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE routed_epoch < epoch AND state IN ('needs_input', 'completed', 'failed', 'cancelled')
		ORDER BY updated_at, id LIMIT $1`, limit))
}

// PeerTaskEvents lists a task's events, oldest first.
func (d *Store) PeerTaskEvents(ctx context.Context, taskID string) ([]PeerTaskEvent, error) {
	rows, err := d.Query(ctx, `SELECT task_id, seq, source, idempotency_key, state, summary, error, http_status, at
		FROM external_a2a_events WHERE task_id = $1 ORDER BY seq`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerTaskEvent{}
	for rows.Next() {
		var e PeerTaskEvent
		if err := rows.Scan(&e.TaskID, &e.Seq, &e.Source, &e.IdempotencyKey, &e.State, &e.Summary, &e.Error,
			&e.HTTPStatus, &e.At); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// InboxTriages reads the triage records of the given items, by item id; items without one are absent.
func (d *Store) InboxTriages(ctx context.Context, ids []string) (map[string]InboxTriage, error) {
	out := map[string]InboxTriage{}
	for start := 0; start < len(ids); start += 400 {
		chunk := ids[start:min(start+400, len(ids))]
		marks := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			marks[i], args[i] = "$"+strconv.Itoa(i+1), id
		}
		rows, err := d.Query(ctx, `SELECT item_id, state, triage_note, handled_by, handled_at, linked_a2a_task_id,
			linked_todo_id, updated_at FROM inbox_triage WHERE item_id IN (`+strings.Join(marks, ", ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var t InboxTriage
			if err := rows.Scan(&t.ItemID, &t.State, &t.TriageNote, &t.HandledBy, &t.HandledAt, &t.LinkedA2ATaskID,
				&t.LinkedTodoID, &t.UpdatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			out[t.ItemID] = t
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PutInboxTriage inserts or replaces one item's triage record.
func (d *Store) PutInboxTriage(ctx context.Context, t InboxTriage) error {
	tag, err := d.Exec(ctx, `INSERT INTO inbox_triage (item_id, state, triage_note, handled_by, handled_at,
		linked_a2a_task_id, linked_todo_id, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8
		WHERE $9 IS NULL OR EXISTS (SELECT 1 FROM inbox_items WHERE id=$1
			AND coalesce(data->>'last','')=$9)
		ON CONFLICT (item_id) DO UPDATE SET state = excluded.state, triage_note = excluded.triage_note,
			handled_by = excluded.handled_by, handled_at = excluded.handled_at,
			linked_a2a_task_id = excluded.linked_a2a_task_id, linked_todo_id = excluded.linked_todo_id,
			updated_at = excluded.updated_at`,
		t.ItemID, t.State, t.TriageNote, t.HandledBy, t.HandledAt, t.LinkedA2ATaskID, t.LinkedTodoID, t.UpdatedAt, t.ExpectedLast)
	if err == nil && tag.RowsAffected() == 0 {
		return db.ErrNoRows
	}
	return err
}

// A2AIdentity contains only the provenance of an inbound grant. No device token crosses this boundary.
type A2AIdentity struct {
	Issuer, ManagerID, CredentialID string
	VerifiedAt, RevokedAt           *time.Time
}

func (t *PeerA2ATx) Identity(id string, generation int64) (A2AIdentity, error) {
	var a A2AIdentity
	err := t.tx.QueryRow(t.ctx, `SELECT issuer, manager_id, credential_id, verified_at, revoked_at
		FROM a2a_connection_identities WHERE peer_id = $1 AND generation = $2`, id, generation).
		Scan(&a.Issuer, &a.ManagerID, &a.CredentialID, &a.VerifiedAt, &a.RevokedAt)
	if errors.Is(err, db.ErrNoRows) && generation == 1 {
		return A2AIdentity{}, nil
	} // pre-migration registration
	return a, err
}

func (t *PeerA2ATx) NextGeneration(id string) (int64, error) {
	var next int64
	err := t.tx.QueryRow(t.ctx, `SELECT coalesce(max(generation),0)+1 FROM a2a_connection_identities WHERE peer_id = $1`, id).Scan(&next)
	return next, err
}

func (t *PeerA2ATx) BindIdentity(p A2APeer, a A2AIdentity) (bool, error) {
	res, err := t.tx.Exec(t.ctx, `INSERT INTO a2a_connection_identities(peer_id, generation, issuer, manager_id, credential_id)
		VALUES ($1, $2,$3, $4,$5) ON CONFLICT DO NOTHING`, p.ID, p.IdentityGeneration, a.Issuer, a.ManagerID, a.CredentialID)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() == 1, nil
}

// RetireIdentity writes a tombstone even for an unbound, pre-migration peer.
func (t *PeerA2ATx) RetireIdentity(p A2APeer, now time.Time) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO a2a_connection_identities(peer_id, generation, revoked_at)
		VALUES($1, $2,$3) ON CONFLICT(peer_id, generation) DO UPDATE SET revoked_at=excluded.revoked_at`, p.ID, p.IdentityGeneration, now)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(t.ctx, `UPDATE a2a_connection_operations SET state='revoked',updated_at = $3
		WHERE peer_id = $1 AND generation = $2 AND state IN ('registered','verified')`, p.ID, p.IdentityGeneration, now)
	return err
}

func (t *PeerA2ATx) OpenTasks(p A2APeer) ([]PeerTask, error) {
	return scanPeerTasks(t.tx.Query(t.ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE peer_id = $1 AND identity_generation = $2 AND state IN ('pending','accepted','needs_input')`, p.ID, p.IdentityGeneration))
}

// A lease observation and the work it grants commit together. It never changes configuration.
func (t *PeerA2ATx) RecordPull(p A2APeer, now time.Time, first bool) error {
	res, err := t.tx.Exec(t.ctx, `UPDATE a2a_peers SET v1_json=json_set(v1_json,'$.last_pull_at',$3)
		WHERE id = $1 AND identity_generation = $2 AND config_version = $4 AND enabled=1`, p.ID, p.IdentityGeneration, now.UTC().Format(time.RFC3339Nano), p.ConfigVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return db.ErrNoRows
	}
	if !first {
		return nil
	}
	res, err = t.tx.Exec(t.ctx, `UPDATE a2a_connection_identities SET verified_at = $3
		WHERE peer_id = $1 AND generation = $2 AND revoked_at IS NULL AND verified_at IS NULL AND credential_id<>''`, p.ID, p.IdentityGeneration, now)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return db.ErrNoRows
	}
	_, err = t.tx.Exec(t.ctx, `UPDATE a2a_connection_operations SET state='verified',updated_at = $3
		WHERE peer_id = $1 AND generation = $2 AND state='registered'`, p.ID, p.IdentityGeneration, now)
	return err
}

// A2AOperation is the immutable request identity and the current result of a single decision.
type A2AOperation struct {
	ID, Digest, PeerID, State string
	Generation, ConfigVersion int64
	ExpiresAt, UpdatedAt      time.Time
}

func (t *PeerA2ATx) Operation(id string) (A2AOperation, bool, error) {
	var op A2AOperation
	err := t.tx.QueryRow(t.ctx, `SELECT operation_id, digest, peer_id, state, generation, config_version, expires_at, updated_at
		FROM a2a_connection_operations WHERE operation_id = $1`, id).Scan(&op.ID, &op.Digest, &op.PeerID, &op.State, &op.Generation, &op.ConfigVersion, &op.ExpiresAt, &op.UpdatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return op, false, nil
	}
	return op, err == nil, err
}

func (t *PeerA2ATx) PrepareOperation(op A2AOperation) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO a2a_connection_operations
 (operation_id, digest, peer_id, state, generation, config_version, expires_at, updated_at)
		VALUES ($1, $2,$3,'pending',$4, $5,$6, $7)`, op.ID, op.Digest, op.PeerID, op.Generation, op.ConfigVersion, op.ExpiresAt, op.UpdatedAt)
	return err
}

func (t *PeerA2ATx) ResolveOperation(op A2AOperation) error {
	res, err := t.tx.Exec(t.ctx, `UPDATE a2a_connection_operations SET state = $3, updated_at = $4, generation=$5
 WHERE operation_id = $1 AND digest = $2 AND state='pending'`, op.ID, op.Digest, op.State, op.UpdatedAt, op.Generation)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return db.ErrNoRows
	}
	return nil
}
