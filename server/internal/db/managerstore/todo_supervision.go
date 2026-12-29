package managerstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// TodoSupervisionRow is a supervised task's ledger (#3124): its supervisor (the conversation that handed it out),
// what done means, how long it should take, and its review: State "" while it goes on, then pending_review, accepted,
// rework (Round counts them), needs_user or cancelled. Reviews is the assistant's reviews, oldest first, as it wrote
// them (JSON the assistant owns).
type TodoSupervisionRow struct {
	Control           json.RawMessage                   `json:"-"`
	NextCheckAt       *time.Time                        `json:"next_check_at,omitempty"`
	CheckNote         string                            `json:"check_note,omitempty"`
	TodoID            string                            `json:"todo_id"`
	Supervisor        string                            `json:"supervisor"`
	SupervisorSource  string                            `json:"supervisor_source,omitempty"`
	AutoSupervisor    bool                              `json:"auto_supervisor,omitempty"`
	DoneWhen          []string                          `json:"done_when"`
	Criteria          []TodoCriterion                   `json:"criteria"`
	CriterionEvidence []assistantwire.CriterionEvidence `json:"criterion_evidence,omitempty"`
	ExpectMinutes     int                               `json:"expect_minutes"`
	State             string                            `json:"state"`
	Round             int                               `json:"round"`
	Reviews           json.RawMessage                   `json:"reviews"`
	Runs              json.RawMessage                   `json:"runs,omitempty"`
	// AutoReview is the latest independent review run (#2173), JSON the assistant owns; nil when none ran.
	AutoReview json.RawMessage `json:"auto_review,omitempty"`
	// PendingSince is when the task entered pending_review; nil in every other state, and for a task that was already
	// waiting for review with no time recorded.
	PendingSince *time.Time `json:"pending_since,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// Above is the conversation that supervised the to-do before a supervisor Agent took it over ("" when none did).
	Above string `json:"above,omitempty"`
	// OnDone is what the acceptance tells the planning conversation: "wake" sends it one supervision message ("" none).
	OnDone string `json:"on_done,omitempty"`
	// Checks are the typed checks the to-do declares on its criteria, JSON the assistant owns (assistant/acceptance).
	Checks json.RawMessage `json:"checks,omitempty"`
	// Revision is the existing supervisor launch epoch.
	Revision      int        `json:"revision,omitempty"`
	SpecRev       int        `json:"-"`
	SpecUpdatedAt *time.Time `json:"-"`
	SeenSpecRev   int        `json:"-"`
	// Escalation is the supervisor Agent's open question or blocker to the conversation above, JSON the assistant owns
	// (assistant/supervision); nil when none is open.
	Escalation json.RawMessage `json:"escalation,omitempty"`
}

// TodoScopeEdit commits the to-do metadata and brief event alongside a revised supervision ledger.
type TodoScopeEdit struct {
	Title, Notes *string
	BriefID      string
	BriefState   json.RawMessage
}

// TodoCriterion is the latest report or check of one done_when entry. At and By
// are absent for an entry nobody has checked; a report never accepts the task.
type TodoCriterion struct {
	Criterion string     `json:"criterion"`
	State     string     `json:"state"` // pending, met, not_met
	Evidence  string     `json:"evidence,omitempty"`
	At        *time.Time `json:"at,omitempty"`
	By        string     `json:"by,omitempty"` // agent:<machine>/<session>, supervisor:<conversation>, judge
}

// AlignTodoCriteria keeps the text and order of done_when authoritative. Reordered
// entries keep their evidence; new or edited entries start pending. The result
// owns its slice and timestamps, as callers use it for snapshots too.
func AlignTodoCriteria(doneWhen []string, criteria []TodoCriterion) []TodoCriterion {
	byText := make(map[string]TodoCriterion, len(criteria))
	for _, c := range criteria {
		byText[c.Criterion] = c
	}
	out := make([]TodoCriterion, 0, len(doneWhen))
	for _, text := range doneWhen {
		c, ok := byText[text]
		if !ok || c.State != "pending" && c.State != "met" && c.State != "not_met" {
			c = TodoCriterion{Criterion: text, State: "pending"}
		}
		if c.At != nil {
			at := *c.At
			c.At = &at
		}
		out = append(out, c)
	}
	return out
}

// ListTodoSupervision returns every supervised task's ledger.
func (d *Store) ListTodoSupervision(ctx context.Context) ([]TodoSupervisionRow, error) {
	rows, err := d.Query(ctx, `SELECT todo_id, supervisor, done_when, expect_minutes, state, round, reviews, auto_review, updated_at, criteria, pending_since, supervisor_source, auto_supervisor, above, checks, revision, on_done, escalation, spec_rev, spec_updated_at, seen_spec_rev, next_check_at, check_note, runs, control_epoch, criterion_evidence
		FROM todo_supervision`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TodoSupervisionRow
	for rows.Next() {
		var r TodoSupervisionRow
		var autoSup sql.NullBool
		var when, auto, criteria, checks, escalation, evidence []byte
		if err := rows.Scan(&r.TodoID, &r.Supervisor, &when, &r.ExpectMinutes, &r.State, &r.Round, &r.Reviews, &auto, &r.UpdatedAt, &criteria, &r.PendingSince, &r.SupervisorSource, &autoSup, &r.Above, &checks, &r.Revision, &r.OnDone, &escalation, &r.SpecRev, &r.SpecUpdatedAt, &r.SeenSpecRev, &r.NextCheckAt, &r.CheckNote, &r.Runs, &r.Control, &evidence); err != nil {
			return nil, err
		}
		r.AutoSupervisor = autoSup.Bool // NULL in rows from when a global setting decided
		if len(auto) > 0 {
			r.AutoReview = auto
		}
		if len(escalation) > 0 {
			r.Escalation = escalation
		}
		if string(checks) != "[]" {
			r.Checks = checks
		}
		_ = json.Unmarshal(when, &r.DoneWhen)
		_ = json.Unmarshal(criteria, &r.Criteria)
		if err := json.Unmarshal(evidence, &r.CriterionEvidence); err != nil {
			return nil, err
		}
		r.Criteria = AlignTodoCriteria(r.DoneWhen, r.Criteria)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutTodoSupervision writes a task's ledger whole (the assistant keeps it and writes it as it changes).
// ErrTodoNotFound when the todo is gone.
func (d *Store) PutTodoSupervision(ctx context.Context, r TodoSupervisionRow) error {
	return putTodoSupervision(ctx, d, r)
}

// PutTodoScope commits the metadata, supervision ledger and brief event of one scope edit together.
func (d *Store) PutTodoScope(ctx context.Context, r TodoSupervisionRow, edit TodoScopeEdit) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE todos SET title = COALESCE($2, title), notes = COALESCE($3, notes), updated_at = $4
			WHERE id = $1 AND done_at IS NULL`, r.TodoID, edit.Title, edit.Notes, r.UpdatedAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrTodoChanged
		}
		if err := putTodoSupervision(ctx, tx, r); err != nil {
			return err
		}
		written, err := putTaskBriefState(ctx, tx, edit.BriefID, edit.BriefState, r.UpdatedAt)
		if err == nil && !written {
			return ErrTodoChanged
		}
		return err
	})
}

type todoWriteExecutor interface {
	Exec(context.Context, string, ...any) (db.Result, error)
}

func putTodoSupervision(ctx context.Context, executor todoWriteExecutor, r TodoSupervisionRow) error {
	when, _ := json.Marshal(r.DoneWhen)
	if r.DoneWhen == nil {
		when = []byte("[]")
	}
	criteria, err := json.Marshal(AlignTodoCriteria(r.DoneWhen, r.Criteria))
	if err != nil {
		return err
	}
	evidence, err := json.Marshal(r.CriterionEvidence)
	if err != nil {
		return err
	}
	if len(r.CriterionEvidence) == 0 {
		evidence = []byte("[]")
	}
	reviews := r.Reviews
	if len(reviews) == 0 {
		reviews = json.RawMessage("[]")
	}
	checks := []byte("[]")
	if len(r.Checks) > 0 {
		checks = r.Checks
	}
	runs := r.Runs
	if len(runs) == 0 {
		runs = json.RawMessage("[]")
	}
	var auto, escalation []byte // NULL when no review ran / when nothing is escalated
	if len(r.AutoReview) > 0 {
		auto = r.AutoReview
	}
	if len(r.Escalation) > 0 && string(r.Escalation) != "null" {
		escalation = r.Escalation
	}
	control := r.Control
	if len(control) == 0 {
		control = json.RawMessage("{}")
	}
	tag, err := executor.Exec(ctx, `INSERT INTO todo_supervision (todo_id, supervisor, done_when, expect_minutes, state, round, reviews, auto_review, updated_at, criteria, pending_since, supervisor_source, auto_supervisor, above, checks, revision, on_done, escalation, spec_rev, spec_updated_at, seen_spec_rev, next_check_at, check_note, runs, control_epoch, criterion_evidence)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26 WHERE EXISTS (SELECT 1 FROM todos WHERE id = $1)
		ON CONFLICT (todo_id) DO UPDATE SET supervisor = EXCLUDED.supervisor, done_when = EXCLUDED.done_when,
			expect_minutes = EXCLUDED.expect_minutes, state = EXCLUDED.state, round = EXCLUDED.round,
			reviews = EXCLUDED.reviews, auto_review = EXCLUDED.auto_review, waits = NULL, updated_at = EXCLUDED.updated_at, criteria = EXCLUDED.criteria,
			pending_since = EXCLUDED.pending_since, supervisor_source = EXCLUDED.supervisor_source, auto_supervisor = EXCLUDED.auto_supervisor, cardless_told_at = NULL, above = EXCLUDED.above, checks = EXCLUDED.checks, revision = EXCLUDED.revision, on_done = EXCLUDED.on_done, escalation = EXCLUDED.escalation,
			spec_rev = EXCLUDED.spec_rev, spec_updated_at = EXCLUDED.spec_updated_at, seen_spec_rev = EXCLUDED.seen_spec_rev, next_check_at = EXCLUDED.next_check_at, check_note = EXCLUDED.check_note, runs = EXCLUDED.runs, control_epoch = EXCLUDED.control_epoch, criterion_evidence = EXCLUDED.criterion_evidence`,
		r.TodoID, r.Supervisor, string(when), r.ExpectMinutes, r.State, r.Round, reviews, json.RawMessage(auto), r.UpdatedAt, string(criteria), r.PendingSince, r.SupervisorSource, r.AutoSupervisor, r.Above, string(checks), r.Revision, r.OnDone, json.RawMessage(escalation), r.SpecRev, r.SpecUpdatedAt, r.SeenSpecRev, r.NextCheckAt, r.CheckNote, runs, control, string(evidence))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTodoNotFound
	}
	return nil
}

// LinkTodoReviewer records the independent reviewer of a supervised task's change (#2173) on its todo: source
// "review", via the review run's id, released from the start, so it never counts as one of the task's working agents
// (the judge, rework, closing). Written once; a link already there stays as it is.
func (d *Store) LinkTodoReviewer(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, via string, at time.Time) error {
	tag, err := d.Exec(ctx, `INSERT INTO todo_agents (todo_id, machine_id, session_id, linked_at, released_at, title, cwd, agent, start_error, source, via)
		SELECT $1, $2, $3, $4, $4, $5, $6, $7, '', 'review', $8 WHERE EXISTS (SELECT 1 FROM todos WHERE id = $1)
		ON CONFLICT (todo_id, machine_id, session_id) DO NOTHING`,
		todoID, machineID, sessionID, at, title, cwd, agent, via)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, gerr := d.GetTodo(ctx, todoID); gerr != nil {
			return gerr
		}
	}
	return nil
}
