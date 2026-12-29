package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"strings"
	"time"
)

// Plans and conversation feed items for tasks dispatched from an assistant conversation.

var ErrTaskPlanNotFound = errors.New("task plan not found")

// TaskPlanRow is a plan the assistant handed the user: Tasks is the JSON list the hub reads (hub.PlanTask).
type TaskPlanRow struct {
	ID           string          `json:"id"`
	Conversation string          `json:"conversation"`
	Tasks        json.RawMessage `json:"tasks"`
	State        string          `json:"state"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// FeedRow is one item the hub inserted into an assistant conversation.
type FeedRow struct {
	ID           string          `json:"id"`
	Conversation string          `json:"conversation"`
	AfterSeq     *int            `json:"after_seq,omitempty"`
	At           time.Time       `json:"at"`
	Kind         string          `json:"kind"`
	Ref          string          `json:"ref"`
	Body         json.RawMessage `json:"body"`
}

// TaskPlanTree contains every row and link change admitted with a grouped plan.
type TaskPlanTree struct {
	Rows  []TodoRow
	Moves []TaskPlanMove
}

// TaskPlanMove links an existing task from its checked parent to its place in the plan.
type TaskPlanMove struct {
	ID, From, PartOf string
	After            []string
}

func (d *Store) CreateTaskPlan(ctx context.Context, p TaskPlanRow) error {
	return d.CreateTaskPlanWithTodos(ctx, p, TaskPlanTree{})
}

// CreateTaskPlanWithTodos commits the plan and its complete initial tree before dispatch.
func (d *Store) CreateTaskPlanWithTodos(ctx context.Context, p TaskPlanRow, tree TaskPlanTree) error {
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO task_plans (id, conversation, tasks, state, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			p.ID, p.Conversation, p.Tasks, p.State, p.CreatedAt, p.UpdatedAt); err != nil {
			return err
		}
		for _, row := range tree.Rows {
			if err := CreateTodoTx(ctx, tx, row); err != nil {
				return err
			}
		}
		for _, move := range tree.Moves {
			result, err := tx.Exec(ctx, `UPDATE todos SET part_of = $2, after_ids = $3, updated_at = $4 WHERE id = $1 AND part_of = $5`,
				move.ID, move.PartOf, nonNilIDs(move.After), p.UpdatedAt, move.From)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				return ErrTodoChanged
			}
		}
		return nil
	})
	if err == nil {
		d.planGen.Add(1)
	}
	return err
}

func (d *Store) TaskPlan(ctx context.Context, id string) (*TaskPlanRow, error) {
	var p TaskPlanRow
	var tasks []byte
	err := d.QueryRow(ctx, `SELECT id, conversation, tasks, state, created_at, updated_at FROM task_plans WHERE id = $1`, id).
		Scan(&p.ID, &p.Conversation, &tasks, &p.State, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return nil, ErrTaskPlanNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Tasks = tasks
	return &p, nil
}

// TaskPlansByID reads the plans with ids in one query (a feed names many), in no particular order: an id with no plan
// is left out, a repeated one read once. No ids: none, without asking.
func (d *Store) TaskPlansByID(ctx context.Context, ids []string) ([]TaskPlanRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := d.Query(ctx, `SELECT id, conversation, tasks, state, created_at, updated_at FROM task_plans
		WHERE id  IN (SELECT value FROM json_each($1))`, ids)
	if err != nil {
		return nil, err
	}
	return scanTaskPlans(rows)
}

// TaskPlans lists a conversation's plans, oldest first.
func (d *Store) TaskPlans(ctx context.Context, conversation string) ([]TaskPlanRow, error) {
	rows, err := d.Query(ctx, `SELECT id, conversation, tasks, state, created_at, updated_at FROM task_plans
		WHERE conversation = $1 ORDER BY created_at`, conversation)
	if err != nil {
		return nil, err
	}
	return scanTaskPlans(rows)
}

// TaskPlansMadeSince lists the plans made at or after since that were started or dismissed, oldest first.
func (d *Store) TaskPlansMadeSince(ctx context.Context, since time.Time) ([]TaskPlanRow, error) {
	rows, err := d.Query(ctx, `SELECT id, conversation, tasks, state, created_at, updated_at FROM task_plans
		WHERE created_at >= $1 AND state IN ('started', 'dismissed') ORDER BY created_at, id`, since)
	if err != nil {
		return nil, err
	}
	return scanTaskPlans(rows)
}

// TaskPlansQueued lists recently updated started or dismissed plans, plus every plan with a serialized queue, oldest
// update first. Queueing or retrying refreshes updated_at, but the durable record must also survive a longer hub outage.
func (d *Store) TaskPlansQueued(ctx context.Context, since time.Time) ([]TaskPlanRow, error) {
	rows, err := d.Query(ctx, `SELECT id, conversation, tasks, state, created_at, updated_at FROM task_plans
		WHERE state IN ('started', 'dismissed')
		AND (updated_at >= $1 OR EXISTS (SELECT 1 FROM json_each(tasks) t WHERE json_type(t.value,'$.queue') IS NOT NULL)) ORDER BY updated_at, id`, since)
	if err != nil {
		return nil, err
	}
	return scanTaskPlans(rows)
}

func scanTaskPlans(rows db.Rows) ([]TaskPlanRow, error) {
	defer rows.Close()
	var out []TaskPlanRow
	for rows.Next() {
		var p TaskPlanRow
		var tasks []byte
		if err := rows.Scan(&p.ID, &p.Conversation, &tasks, &p.State, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Tasks = tasks
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateTaskPlan moves a plan from state from to state to with its (edited) tasks; false when it was not in from
// (someone else started or dismissed it first).
func (d *Store) UpdateTaskPlan(ctx context.Context, id, from, to string, tasks json.RawMessage, at time.Time) (bool, error) {
	tag, err := d.Exec(ctx, `UPDATE task_plans SET state = $3, tasks = $4, updated_at = $5 WHERE id = $1 AND state = $2`,
		id, from, to, tasks, at)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		d.planGen.Add(1)
		return true, nil
	}
	return false, nil
}

// EditStartedPlanTask applies edit to the current task while holding the database row lock.
// A manager claiming the queue on another connection serializes with this edit.
func (d *Store) EditStartedPlanTask(ctx context.Context, id string, index int, edit func(json.RawMessage) (json.RawMessage, error)) (*TaskPlanRow, error) {
	var row TaskPlanRow
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		var task json.RawMessage
		err := tx.QueryRow(ctx, `SELECT state, tasks->$2 FROM task_plans WHERE id = $1`, id, index).Scan(&row.State, &task)
		if errors.Is(err, db.ErrNoRows) {
			return ErrTaskPlanNotFound
		}
		if err != nil || row.State != "started" || index < 0 || task == nil {
			return err
		}
		next, err := edit(task)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `UPDATE task_plans SET tasks = json_set(tasks, '$[' || $2 || ']', json($3)), updated_at = persona_now()
			WHERE id = $1 RETURNING id, conversation, tasks, state, created_at, updated_at`, id, index, next).
			Scan(&row.ID, &row.Conversation, &row.Tasks, &row.State, &row.CreatedAt, &row.UpdatedAt)
	})
	if err != nil || row.ID == "" {
		return nil, err
	}
	d.planGen.Add(1)
	return &row, nil
}

const compareTaskQueueSQL = `UPDATE task_plans SET tasks = json_set(tasks, '$[' || $2 || '].queue', json($5)), updated_at = $6
	WHERE id = $1 AND state = 'started' AND tasks->$2->>'todo_id' = $3 AND persona_json_equal(coalesce(tasks->$2->'queue', 'null'), $4)`

// CompareTaskQueue changes one authorized start's queue only if it is still the entry the dispatcher read.
func (d *Store) CompareTaskQueue(ctx context.Context, id string, index int, todoID string, before, after json.RawMessage, at time.Time) (bool, error) {
	tag, err := d.Exec(ctx, compareTaskQueueSQL, id, index, todoID, before, after, at)
	if err == nil && tag.RowsAffected() == 1 {
		d.planGen.Add(1)
		return true, nil
	}
	return tag.RowsAffected() == 1, err
}

const unstartedQueueTodo = `SELECT 1 FROM todos WHERE id = $1 AND plan_id = $2 AND origin <> ''
	AND done_at IS NULL AND done_by <> 'cancelled' AND start_error = ''
	AND (reopened_at IS NULL OR reopened_at <= $3)`

// UnstartedQueuedTodo reads durable eligibility immediately before dispatch.
// A manager's already-loaded to-do book cannot attest to another writer's changes.
func (d *Store) UnstartedQueuedTodo(ctx context.Context, todoID, planID string, since time.Time) (bool, error) {
	var eligible bool
	err := d.QueryRow(ctx, `SELECT EXISTS (`+unstartedQueueTodo+`)
		AND NOT EXISTS (SELECT 1 FROM todo_agents WHERE todo_id = $1)`, todoID, planID, since).Scan(&eligible)
	return eligible, err
}

// ClaimUnstartedTaskQueue combines to-do eligibility and the exact queue CAS.
// Agent link writers lock the same to-do row. Check membership in a separate
// statement after acquiring it so links committed while the lock was busy are visible.
func (d *Store) ClaimUnstartedTaskQueue(ctx context.Context, planID string, index int, todoID string, since time.Time, before, after json.RawMessage, at time.Time) (bool, error) {
	var claimed bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		var one int
		err := tx.QueryRow(ctx, unstartedQueueTodo, todoID, planID, since).Scan(&one)
		if errors.Is(err, db.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var linked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM todo_agents WHERE todo_id = $1)`, todoID).Scan(&linked); err != nil || linked {
			return err
		}
		tag, err := tx.Exec(ctx, compareTaskQueueSQL, planID, index, todoID, before, after, at)
		claimed = tag.RowsAffected() == 1
		return err
	})
	if claimed && err == nil {
		d.planGen.Add(1)
	}
	return claimed && err == nil, err
}

func (d *Store) AppendFeed(ctx context.Context, f FeedRow) error {
	body := []byte(f.Body)
	if len(body) == 0 {
		body = []byte("{}")
	}
	// sent_at mirrors body.sent_at (0390) so that Feed finds the sent cards by index.
	return d.Transaction(ctx, func(tx *db.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO assistant_feed (id, conversation, at, kind, ref, body, sent_at, after_seq)
			VALUES ($1, $2, $3, $4, $5, $6, persona_time(json($6)->>'sent_at'), $7)`,
			f.ID, f.Conversation, f.At, f.Kind, f.Ref, string(body), f.AfterSeq)
		return err
	})
}

// Feed lists a conversation's items after since (zero: from the start), oldest first, at most limit, and the
// message cards put in before since but sent after it (their body changed, not their time). Each half reads its own
// index (assistant_feed_conversation, assistant_feed_sent): one OR over both read every row of the conversation.
func (d *Store) Feed(ctx context.Context, conversation string, since time.Time, limit int) ([]FeedRow, error) {
	q := `SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
		WHERE conversation = $1 AND at > $2 ORDER BY at, id LIMIT $3`
	if !since.IsZero() {
		// From the start there is nothing put in before since; the sent half would read every sent card for none.
		q = `SELECT * FROM (` + q + `)
		UNION ALL
		SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
			WHERE conversation = $1 AND kind = 'message' AND sent_at > $2 AND at <= $2)
		UNION ALL
		SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
			WHERE conversation = $1 AND kind = 'message' AND updated_at > $2 AND at <= $2
			AND (sent_at IS NULL OR sent_at <= $2))
		ORDER BY at, id LIMIT $3`
	}
	rows, err := d.Query(ctx, q, conversation, since, limit)
	if err != nil {
		return nil, err
	}
	return scanFeed(rows)
}

// FeedItem is one item by its id; nil when there is none.
func (d *Store) FeedItem(ctx context.Context, id string) (*FeedRow, error) {
	rows, err := d.Query(ctx, `SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanFeed(rows)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

// feedByRefSQL is FeedByRef's query. Its WHERE matches the partial index assistant_feed_unsent (migrations/0392):
// only legacy message cards ever got sent_at, so for every other kind the predicate leaves nothing out, and a to-do's
// history is read off the index instead of the whole feed, which is never pruned.
const feedByRefSQL = `SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
	WHERE kind  IN (SELECT value FROM json_each($1)) AND ref = $2 AND json_type(body, '$.sent_at') IS NULL
	ORDER BY at DESC, id DESC LIMIT $3`

// ErrFeedByRefMessage: FeedByRef was asked for message cards, which it cannot read whole (a sent one left its index).
var ErrFeedByRefMessage = errors.New("FeedByRef does not read message cards")

// FeedByRef lists the items of kinds about ref, whatever conversation they are in, newest first, at most limit (#10465:
// a to-do's history). It refuses the message kind (ErrFeedByRefMessage) rather than leave the sent cards out.
func (d *Store) FeedByRef(ctx context.Context, ref string, kinds []string, limit int) ([]FeedRow, error) {
	if slices.Contains(kinds, "message") {
		return nil, ErrFeedByRefMessage
	}
	if len(kinds) == 0 || limit <= 0 {
		return nil, nil
	}
	rows, err := d.Query(ctx, feedByRefSQL, kinds, ref, limit)
	if err != nil {
		return nil, err
	}
	return scanFeed(rows)
}

// FeedBefore continues a single-kind read in FeedByRef order.
func (d *Store) FeedBefore(ctx context.Context, ref, kind string, at time.Time, id string, limit int) ([]FeedRow, error) {
	if kind == "message" {
		return nil, ErrFeedByRefMessage
	}
	rows, err := d.Query(ctx, `SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
 WHERE ref=$1 AND kind=$2 AND json_type(body, '$.sent_at') IS NULL AND (at,id)<($3,$4)
 ORDER BY at DESC,id DESC LIMIT $5`, ref, kind, at, id, limit)
	if err != nil {
		return nil, err
	}
	return scanFeed(rows)
}

// feedConversationsSQL is FeedConversations' query, through assistant_feed_unsent as feedByRefSQL is.
const feedConversationsSQL = `SELECT DISTINCT ref, conversation FROM assistant_feed
	WHERE kind  IN (SELECT value FROM json_each($1)) AND ref  IN (SELECT value FROM json_each($2)) AND json_type(body, '$.sent_at') IS NULL
	ORDER BY ref, conversation`

// FeedConversations are the conversations the items of kinds about each of refs are in, by ref, each once and in
// order; a ref with none is left out (#10941: whose words a to-do's history may hold, every item counted, not only the
// newest FeedByRef reads). It refuses the message kind as FeedByRef does.
func (d *Store) FeedConversations(ctx context.Context, refs, kinds []string) (map[string][]string, error) {
	if slices.Contains(kinds, "message") {
		return nil, ErrFeedByRefMessage
	}
	out := map[string][]string{}
	if len(kinds) == 0 || len(refs) == 0 {
		return out, nil
	}
	rows, err := d.Query(ctx, feedConversationsSQL, kinds, refs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref, conversation string
		if err := rows.Scan(&ref, &conversation); err != nil {
			return nil, err
		}
		out[ref] = append(out[ref], conversation)
	}
	return out, rows.Err()
}

func scanFeed(rows db.Rows) ([]FeedRow, error) {
	defer rows.Close()
	var out []FeedRow
	for rows.Next() {
		var f FeedRow
		var body []byte
		if err := rows.Scan(&f.ID, &f.Conversation, &f.At, &f.Kind, &f.Ref, &body, &f.AfterSeq); err != nil {
			return nil, err
		}
		f.Body = body
		out = append(out, f)
	}
	return out, rows.Err()
}

// FeedPageOptions controls bounded, filtered feed paging (newest or oldest first).
type FeedPageOptions struct {
	Since    time.Time
	Until    time.Time
	CursorAt time.Time
	CursorID string
	Kinds    []string
	Desc     bool
	Limit    int
}

// FeedPage keeps the initial change window while advancing through original
// conversation positions. Updating an older card does not restart pagination.
func (d *Store) FeedPage(ctx context.Context, conversation string, since, until, afterAt time.Time, afterID string, limit int) ([]FeedRow, error) {
	return d.FeedPageFiltered(ctx, conversation, FeedPageOptions{
		Since:    since,
		Until:    until,
		CursorAt: afterAt,
		CursorID: afterID,
		Limit:    limit,
	})
}

// FeedPageFiltered lists a bounded page of conversation feed items matching opts.
// When Desc is true or Kinds excludes legacy "message" cards, it scans assistant_feed_conversation directly.
func (d *Store) FeedPageFiltered(ctx context.Context, conversation string, opts FeedPageOptions) ([]FeedRow, error) {
	if opts.Limit <= 0 {
		return nil, nil
	}
	hasKinds := len(opts.Kinds) > 0
	if opts.Desc {
		var b strings.Builder
		args := []any{conversation, opts.Until}
		b.WriteString(`SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed WHERE conversation = $1 AND at <= $2`)
		if !opts.Since.IsZero() {
			args = append(args, opts.Since)
			b.WriteString(fmt.Sprintf(` AND at > $%d`, len(args)))
		}
		if !opts.CursorAt.IsZero() {
			args = append(args, opts.CursorAt, opts.CursorID)
			b.WriteString(fmt.Sprintf(` AND (at, id) < ($%d, $%d)`, len(args)-1, len(args)))
		}
		if hasKinds {
			args = append(args, opts.Kinds)
			b.WriteString(fmt.Sprintf(` AND kind IN (SELECT value FROM json_each($%d))`, len(args)))
		}
		args = append(args, opts.Limit)
		b.WriteString(fmt.Sprintf(` ORDER BY at DESC, id DESC LIMIT $%d`, len(args)))
		rows, err := d.Query(ctx, b.String(), args...)
		if err != nil {
			return nil, err
		}
		return scanFeed(rows)
	}
	if hasKinds && !slices.Contains(opts.Kinds, "message") {
		rows, err := d.Query(ctx, `SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
			WHERE conversation = $1 AND at > $2 AND at <= $3
			AND (at, id) > ($4, $5)
			AND kind IN (SELECT value FROM json_each($6))
			ORDER BY at, id LIMIT $7`,
			conversation, opts.Since, opts.Until, opts.CursorAt, opts.CursorID, opts.Kinds, opts.Limit)
		if err != nil {
			return nil, err
		}
		return scanFeed(rows)
	}
	if hasKinds {
		rows, err := d.Query(ctx, `SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
			WHERE conversation = $1 AND at > $2 AND at <= $3
			AND (at, id) > ($4, $5) AND kind IN (SELECT value FROM json_each($7)) ORDER BY at, id LIMIT $6)
			UNION ALL
			SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
			WHERE conversation = $1 AND kind = 'message' AND at <= $2
			AND sent_at > $2 AND sent_at <= $3 AND (at, id) > ($4, $5)
			ORDER BY at, id LIMIT $6)
			UNION ALL
			SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
			WHERE conversation = $1 AND kind = 'message' AND at <= $2
			AND updated_at > $2 AND updated_at <= $3 AND (at, id) > ($4, $5)
			AND (sent_at IS NULL OR sent_at <= $2 OR sent_at > $3)
			ORDER BY at, id LIMIT $6)
			ORDER BY at, id LIMIT $6`,
			conversation, opts.Since, opts.Until, opts.CursorAt, opts.CursorID, opts.Limit, opts.Kinds)
		if err != nil {
			return nil, err
		}
		return scanFeed(rows)
	}
	q := `SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
		WHERE conversation = $1 AND at > $2 AND at <= $3
		AND (at, id) > ($4, $5) ORDER BY at, id LIMIT $6)
		UNION ALL
		SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
		WHERE conversation = $1 AND kind = 'message' AND at <= $2
		AND sent_at > $2 AND sent_at <= $3 AND (at, id) > ($4, $5)
		ORDER BY at, id LIMIT $6)
		UNION ALL
		SELECT * FROM (SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
		WHERE conversation = $1 AND kind = 'message' AND at <= $2
		AND updated_at > $2 AND updated_at <= $3 AND (at, id) > ($4, $5)
		AND (sent_at IS NULL OR sent_at <= $2 OR sent_at > $3)
		ORDER BY at, id LIMIT $6)
		ORDER BY at, id LIMIT $6`
	rows, err := d.Query(ctx, q, conversation, opts.Since, opts.Until, opts.CursorAt, opts.CursorID, opts.Limit)
	if err != nil {
		return nil, err
	}
	return scanFeed(rows)
}

// FeedRoutedAgent finds routed feed items in conversation that started agent session_id (newest first).
func (d *Store) FeedRoutedAgent(ctx context.Context, conversation, agent string, limit int) ([]FeedRow, error) {
	if conversation == "" || agent == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := d.Query(ctx, `SELECT id, conversation, at, kind, ref, body, after_seq FROM assistant_feed
		WHERE conversation = $1 AND kind = 'routed' AND json_extract(body, '$.new_agent') = $2
		ORDER BY at DESC, id DESC LIMIT $3`, conversation, agent, limit)
	if err != nil {
		return nil, err
	}
	return scanFeed(rows)
}
