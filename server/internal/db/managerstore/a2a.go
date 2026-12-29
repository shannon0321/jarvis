package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A2ARow is one agent-to-agent message (a2a_send, or the first message of an Agent a2a_create starts): who sent it to
// which session, and its delivery as JSON. Messages to one session are independent: none waits for another.
type A2ARow struct {
	ID, Owner, Request           string
	TargetMachine, TargetSession string
	SourceMachine, SourceSession string
	State                        string
	Revision                     int64
	Body                         json.RawMessage
	Created                      time.Time
	Causal                       CausalLineage
	// AssignedRole is the derived role the Agent this message starts is born with, "" for none. It is set once, by
	// A2ACreate.
	AssignedRole string
	// ClaimFor reserves the initial attempt for the caller of A2ACreate.
	ClaimFor time.Duration
}

const a2aColumns = `id, owner_key, request_id, target_machine, target_session, source_machine, source_session, state, revision, body, created_at, causal_root_id, causal_gen, causal_trust, assigned_role`

func scanA2A(row db.Row) (*A2ARow, error) {
	r := new(A2ARow)
	err := row.Scan(&r.ID, &r.Owner, &r.Request, &r.TargetMachine, &r.TargetSession,
		&r.SourceMachine, &r.SourceSession, &r.State, &r.Revision, &r.Body, &r.Created, &r.Causal.RootID, &r.Causal.DispatchGen, &r.Causal.Trust,
		&r.AssignedRole)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// A2ACreate stores r with its initial claim, or returns the receipt for the same request key.
func (d *Store) A2ACreate(ctx context.Context, r A2ARow) (*A2ARow, error) {
	row, err := scanA2A(d.WriteRow(ctx, `INSERT INTO a2a_messages
		(id,owner_key,request_id,target_machine,target_session,source_machine,source_session,state,body,next_check,causal_root_id,causal_gen,causal_trust,assigned_role)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,persona_shift(persona_now(),$14),$10,$11,$12,$13)
		ON CONFLICT (owner_key,request_id) DO NOTHING RETURNING `+a2aColumns,
		r.ID, r.Owner, r.Request, r.TargetMachine, r.TargetSession, r.SourceMachine, r.SourceSession, r.State, r.Body,
		r.Causal.RootID, r.Causal.DispatchGen, r.Causal.Trust, r.AssignedRole, r.ClaimFor.Seconds()))
	if row != nil || err != nil {
		return row, err
	}
	return d.A2ARequest(ctx, r.Owner, r.Request)
}

func (d *Store) A2ARequest(ctx context.Context, owner, request string) (*A2ARow, error) {
	return scanA2A(d.QueryRow(ctx, `SELECT `+a2aColumns+` FROM a2a_messages WHERE owner_key=$1 AND request_id=$2`, owner, request))
}

func (d *Store) A2AGet(ctx context.Context, id string) (*A2ARow, error) {
	return scanA2A(d.QueryRow(ctx, `SELECT `+a2aColumns+` FROM a2a_messages WHERE id=$1`, id))
}

// A2AUpdate saves r if nobody changed it since it was read (its revision); next is when the delivery worker looks at
// it again, nil once nothing is left to do.
func (d *Store) A2AUpdate(ctx context.Context, r A2ARow, next *time.Time) (bool, error) {
	const update = `UPDATE a2a_messages SET state=$3, body=$4, revision=revision+1, next_check=$5, updated_at=persona_now(),
		target_session=$6, request_id=$7 WHERE id=$1 AND revision=$2`
	args := []any{r.ID, r.Revision, r.State, r.Body, next, r.TargetSession, r.Request}
	if next != nil {
		result, err := d.Exec(ctx, update, args...)
		return result.RowsAffected() == 1, err
	}
	var changed bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		result, err := tx.Exec(ctx, update, args...)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		changed = true
		_, err = tx.Exec(ctx, "DELETE FROM held_operations WHERE op_id = $1 AND kind = $2",
			proto.A2ADeliveryPrefix+r.ID, heldKindReceipt)
		return err
	})
	return changed, err
}

// A2AEarlier says whether owner has an earlier message to the session than one created at, still on its way and sent
// within the last ten minutes: the later one waits for it, so that one sender's messages arrive in order.
func (d *Store) A2AEarlier(ctx context.Context, owner, machine, session string, created time.Time) (bool, error) {
	var earlier bool
	err := d.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM a2a_messages
		WHERE owner_key=$1 AND target_machine=$2 AND target_session=$3 AND created_at < $4
		AND created_at > persona_shift(persona_now(), -600) AND coalesce(json_extract(body, '$.held'), 0) = 0 AND state IN ('queued','sending','uncertain'))`,
		owner, machine, session, created).Scan(&earlier)
	return earlier, err
}

// A2ANextCheck uses the due index without taking the writer when the queue is idle.
func (d *Store) A2ANextCheck(ctx context.Context) (time.Time, error) {
	var at time.Time
	err := d.QueryRow(ctx, "SELECT next_check FROM a2a_messages WHERE next_check IS NOT NULL ORDER BY next_check LIMIT 1").Scan(&at)
	if errors.Is(err, db.ErrNoRows) {
		return time.Time{}, nil
	}
	return at, err
}

// A2AClaim hands the delivery worker up to limit messages that are due, and holds them back from other claims for a
// few seconds.
func (d *Store) A2AClaim(ctx context.Context, limit int) ([]A2ARow, error) {
	rows, err := d.WriteRows(ctx, `UPDATE a2a_messages SET next_check=persona_shift(persona_now(), +8)
		WHERE id IN (SELECT id FROM a2a_messages WHERE next_check<=persona_now() ORDER BY next_check LIMIT $1)
		RETURNING `+a2aColumns, limit)
	if err != nil {
		return nil, err
	}
	return collectA2A(rows)
}

// A2AStarts lists the Agents owner started with a2a_create since then, newest first.
func (d *Store) A2AStarts(ctx context.Context, owner string, since time.Time) ([]A2ARow, error) {
	rows, err := d.Query(ctx, `SELECT `+a2aColumns+` FROM a2a_messages
		WHERE owner_key=$1 AND json_type(body, '$.start') IS NOT NULL AND created_at >= $2
		ORDER BY created_at DESC,id DESC`, owner, since)
	if err != nil {
		return nil, err
	}
	return collectA2A(rows)
}

// A2ATaskStarts includes attributed launches from any session and recent unattributed launches by the caller.
func (d *Store) A2ATaskStarts(ctx context.Context, owner, task string, since time.Time) ([]A2ARow, error) {
	rows, err := d.Query(ctx, `SELECT `+a2aColumns+` FROM a2a_messages
		WHERE state <> 'failed' AND json_type(body, '$.start') IS NOT NULL AND json_extract(body, '$.start.parent_task')=$2
		UNION ALL
		SELECT `+a2aColumns+` FROM a2a_messages WHERE state <> 'failed' AND json_type(body, '$.start') IS NOT NULL
		AND owner_key=$1 AND json_type(body, '$.start.parent_task') IS NULL AND created_at >= $3
		ORDER BY created_at DESC,id DESC`, owner, task, since)
	if err != nil {
		return nil, err
	}
	return collectA2A(rows)
}

type A2ASpawn struct {
	ID, ParentTask string
	Label, Words   string // the title its creator gave it; its scope, else its first message
}

// A2ASpawn finds the contract of a launch whose opening input was already handed off or reserved.
func (d *Store) A2ASpawn(ctx context.Context, machine, session string) (spawn A2ASpawn, err error) {
	err = d.QueryRow(ctx, `SELECT id, coalesce(json_extract(body, '$.start.parent_task'), ''),
		coalesce(json_extract(body, '$.start.label'), ''), coalesce(json_extract(body, '$.start.scope'), json_extract(body, '$.text'), '')
		FROM a2a_messages
		WHERE target_machine=$1 AND target_session=$2 AND json_type(body, '$.start') IS NOT NULL
		AND state IN ('sending','delivered','observed') AND owner_key='session:' || source_machine || '/' || source_session
		ORDER BY created_at DESC,id DESC LIMIT 1`, machine, session).Scan(&spawn.ID, &spawn.ParentTask, &spawn.Label, &spawn.Words)
	if errors.Is(err, db.ErrNoRows) {
		err = nil
	}
	return spawn, err
}

func collectA2A(rows db.Rows) ([]A2ARow, error) {
	defer rows.Close()
	var out []A2ARow
	for rows.Next() {
		r, err := scanA2A(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// A2ALaunchOrigin is the authenticated lineage of a session reserved by a2a_create.
type A2ALaunchOrigin struct {
	Machine, Session, ParentMachine, ParentSession string
	Created                                        time.Time
	Label, Words                                   string // the title its creator gave it; its scope, else its first message
}

// A2ALaunchOrigins resolves lineage for sessions the node has actually reported. A sending receipt already reserves
// the target before the node starts it, so an early session snapshot can be associated before the launch RPC returns.
func (d *Store) A2ALaunchOrigins(ctx context.Context, machine string, sessions []string) ([]A2ALaunchOrigin, error) {
	rows, err := d.Query(ctx, `WITH RECURSIVE lineage AS (
		SELECT id, target_machine, target_session, source_machine, source_session, created_at FROM a2a_messages
		WHERE target_machine=$1 AND target_session IN (SELECT value FROM json_each($2)) AND state IN ('sending','delivered','observed') AND json_type(body, '$.start') IS NOT NULL
		AND owner_key='session:' || source_machine || '/' || source_session
		UNION
		SELECT a.id, a.target_machine, a.target_session, a.source_machine, a.source_session, a.created_at FROM a2a_messages a
		JOIN lineage l ON a.target_machine=l.source_machine AND a.target_session=l.source_session AND a.created_at<=l.created_at
		WHERE a.state IN ('sending','delivered','observed') AND json_type(a.body, '$.start') IS NOT NULL
		AND a.owner_key='session:' || a.source_machine || '/' || a.source_session
	)
	SELECT l.target_machine, l.target_session, l.source_machine, l.source_session, l.created_at,
		coalesce(json_extract(a.body, '$.start.label'), ''), coalesce(json_extract(a.body, '$.start.scope'), json_extract(a.body, '$.text'), '')
	FROM lineage l JOIN a2a_messages a ON a.id=l.id ORDER BY l.created_at, l.id`, machine, sessions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []A2ALaunchOrigin
	for rows.Next() {
		var origin A2ALaunchOrigin
		if err := rows.Scan(&origin.Machine, &origin.Session, &origin.ParentMachine, &origin.ParentSession, &origin.Created, &origin.Label, &origin.Words); err != nil {
			return nil, err
		}
		out = append(out, origin)
	}
	return out, rows.Err()
}

// CausalLineage holds the persisted values shared by session and A2A records.
type CausalLineage struct {
	RootID      string
	DispatchGen int
	Trust       string
}

// CausalOpening records the prior lineage until the new turn can be bound or refused.
type CausalOpening struct {
	InputID       string
	Previous      CausalLineage
	PreviousEvent string
	OwnerRoots    map[string]string // input ID to owner root, pending native delivery
}

// CausalState is the Manager's durable lineage for one live conversation.
type CausalState struct {
	CausalLineage
	TurnID, SourceEvent string
	Active              bool
	Opening             *CausalOpening
}

const selectCausalState = `SELECT turn_id, root_id, dispatch_gen, trust, source_event, active, opening
	FROM session_causal_state WHERE machine_id=$1 AND session_id=$2`

func scanCausalState(row db.Row) (CausalState, error) {
	var s CausalState
	var opening []byte
	err := row.Scan(&s.TurnID, &s.RootID, &s.DispatchGen, &s.Trust, &s.SourceEvent, &s.Active, &opening)
	if errors.Is(err, db.ErrNoRows) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(opening, &s.Opening)
	}
	return s, err
}

func (d *Store) CausalState(ctx context.Context, machine, session string) (CausalState, error) {
	return scanCausalState(d.QueryRow(ctx, selectCausalState, machine, session))
}

// UpdateCausalState applies a pure transition under the SQLite writer. The
// transition cannot interleave with another input, boundary or Manager.
func (d *Store) UpdateCausalState(ctx context.Context, machine, session string, at time.Time, next func(CausalState) CausalState) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		cur, err := scanCausalState(tx.QueryRow(ctx, selectCausalState, machine, session))
		if err != nil {
			return err
		}
		s := next(cur)
		if s == cur {
			return nil
		}
		if s == (CausalState{}) {
			_, err = tx.Exec(ctx, `DELETE FROM session_causal_state WHERE machine_id=$1 AND session_id=$2`, machine, session)
			return err
		}
		opening, err := json.Marshal(s.Opening)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO session_causal_state
			(machine_id, session_id, turn_id, root_id, dispatch_gen, trust, source_event, active, updated_at, opening)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT(machine_id,session_id) DO UPDATE SET turn_id=excluded.turn_id, root_id=excluded.root_id,
			dispatch_gen=excluded.dispatch_gen, trust=excluded.trust, source_event=excluded.source_event,
			active=excluded.active, updated_at=excluded.updated_at, opening=excluded.opening`,
			machine, session, s.TurnID, s.RootID, s.DispatchGen, s.Trust, s.SourceEvent, s.Active, at, string(opening))
		return err
	})
}

type causalKey struct{}

// WithCausal is the Manager's internal carrier for a lineage snapshot across
// the tool, queued delivery and node-call adapters.
func WithCausal(ctx context.Context, causal CausalLineage) context.Context {
	return context.WithValue(ctx, causalKey{}, causal)
}

func CausalFrom(ctx context.Context) CausalLineage {
	causal, _ := ctx.Value(causalKey{}).(CausalLineage)
	return causal
}

// A2AOpeningCausal resolves the reserved launch by its durable message ID and
// actual target before the opening prompt can reach the node.
func (d *Store) A2AOpeningCausal(ctx context.Context, id, machine, session string) (*CausalLineage, error) {
	var c CausalLineage
	err := d.QueryRow(ctx, `SELECT causal_root_id, causal_gen, causal_trust FROM a2a_messages
		WHERE id=$1 AND target_machine=$2 AND target_session=$3 AND state='sending' AND json_type(body,'$.start')='object'`,
		id, machine, session).Scan(&c.RootID, &c.DispatchGen, &c.Trust)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	return &c, err
}
