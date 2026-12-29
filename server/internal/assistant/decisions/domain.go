// Package decisions holds the decisions an authorized source (a script, a collector, another program) raises for
// the owner over HTTP, keyed by (source, dedupe_key): an approval, a request, anything the owner decides with one tap.
//
// Nothing here calls a model. A source refreshes a card as often as it likes: the same state_hash writes nothing,
// tells no app and wakes nobody. The owner's Ignore and Later are recorded and end there. Only an action whose
// on_pick is relay_main moves the decision to executing and puts a pointer of under 150 bytes into the main
// conversation (several picks at once: one message), which reads the rest with decision_get and reports back with
// decision_complete. A decision bound to a to-do (todo_id, or an external_ref that names exactly one waiting to-do)
// wakes that to-do's work once it is closed for good: by decision_complete, or by its source withdrawing it as
// resolved or cancelled elsewhere. Each closing wakes it at most once, never a to-do that is done, and never before
// the decision is closed.
package decisions

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Store is what the decisions keep (satisfied by *managerstore.Store).
type Store interface {
	DecisionTransaction(ctx context.Context, fn func(*managerstore.DecisionTx) error) error
	ExternalDecision(ctx context.Context, id string) (managerstore.ExternalDecision, bool, error)
	ExternalDecisionByKey(ctx context.Context, source, dedupeKey string) (managerstore.ExternalDecision, bool, error)
	ExternalDecisions(ctx context.Context, states []string, closedSince time.Time, closedLimit int) ([]managerstore.ExternalDecision, error)
	DueExternalDecisions(ctx context.Context, limit int) ([]managerstore.ExternalDecision, error)
	ExternalDecisionTodos(ctx context.Context, externalRef string) ([]string, error)
}

// Session names one agent conversation.
type Session struct {
	Machine string
	ID      string
	// Conversation says it is the assistant's own, which is sent to as the main conversation is.
	Conversation bool
}

// TodoRoute is what the decisions need to know of a to-do to wake its work.
type TodoRoute struct {
	Found bool
	// Open: neither done nor cancelled.
	Open bool
	// Waiting: its work waits on the owner or on something outside.
	Waiting bool
	// Supervisor and Worker are its supervisor and worker agents while they are alive; nil otherwise.
	Supervisor *Session
	Worker     *Session
	// Last is what its worker said as it stopped, on one line; "" while it works.
	Last string
}

// Host is the assistant's side: the to-dos, and the two ways a message goes in.
type Host interface {
	// SendResume sends an agent (nil: the main conversation) a message about closed or answered decisions, with what the
	// chat shows of them in its place.
	SendResume(context.Context, *Session, string, string, bool, []proto.ResumedDecision) error
	TodoRoute(ctx context.Context, id string) (TodoRoute, error)
	// RefTodos are the to-dos whose own record names ref (the pull request they work on…), newest first.
	RefTodos(ctx context.Context, ref string) []string
	// SendAgent types text into an agent's conversation once under onceID; a turn under way keeps it queued behind.
	SendAgent(ctx context.Context, s Session, text, onceID string) error
	// SendMain returns success only after admission. Owner actions may bypass
	// the presence hold. The caller owns any retry under the same onceID.
	SendMain(ctx context.Context, text, onceID string, owner bool) error
	// NoteTodo adds a line to to-do id's notes (relay.go).
	NoteTodo(ctx context.Context, id, line string) error
}

// Clock is the decisions' time.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// RoomHost is a Host whose shared chats have conversations of their own: the answers to what one asked go back to it.
type RoomHost interface {
	RoomSession(ctx context.Context, room string) (Session, bool)
}

// Dependencies are the decisions' collaborators.
type Dependencies struct {
	Store func() Store
	Host  Host
	// Words releases the lines shared chats hold for the owner; nil: there are none.
	Words Words
	// Changed tells the apps the decisions changed.
	Changed func(ctx context.Context)
	Clock   Clock
	Logf    func(string, ...any)
}

// Domain is the decisions.
type Domain struct {
	d     Dependencies
	clock Clock
	// delivering serializes the deliveries, and a batch of picks with them, so one batch goes out as one message.
	delivering sync.Mutex
	kick       chan struct{}
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// retryEvery is how often what could not be delivered is tried again.
const retryEvery = 30 * time.Second

// shownClosed is how long a closed decision stays in the list the apps read.
const shownClosed = 24 * time.Hour

// New makes the decisions.
func New(d Dependencies) *Domain {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	if d.Changed == nil {
		d.Changed = func(context.Context) {}
	}
	return &Domain{d: d, clock: d.Clock, kick: make(chan struct{}, 1)}
}

func (d *Domain) store() (Store, error) {
	if d.d.Store != nil {
		if st := d.d.Store(); st != nil {
			return st, nil
		}
	}
	return nil, newError(http.StatusServiceUnavailable, CodeUnavailable, "the decisions are unavailable")
}

func (d *Domain) now() time.Time { return d.clock.Now().UTC() }

func randomHex(n int) string {
	b := make([]byte, n/2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Rows are List's decisions as the hub pushes them (assistant/rowsync), and when the list next reads differently with no
// write: a snooze runs out, or a closed one has been shown its day.
func (d *Domain) Rows(ctx context.Context) (rows []proto.Row, next time.Time, err error) {
	list, err := d.List(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	now := d.now()
	for _, r := range list {
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, time.Time{}, err
		}
		rows = append(rows, proto.Row{ID: r.ID, Row: raw})
		var at time.Time
		switch {
		case r.State == StateSnoozed && r.SnoozeUntil != nil:
			at = *r.SnoozeUntil
		case r.ClosedAt != nil:
			at = r.ClosedAt.Add(shownClosed)
		}
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return rows, next, nil
}

func closed(state string) bool {
	return state != StatePending && state != StateSnoozed && state != StateExecuting
}

// picked reports a decision the owner made and nothing took back: not one put off, ignored or waiting.
func picked(state string, resolved *time.Time, action string) bool {
	return resolved != nil && action != "" &&
		slices.Contains([]string{StateExecuting, StateCompleted, StateRejected, StateCancelled, StateFailed}, state)
}

// effective is the state the owner sees: a snooze that ran out is pending again.
func effective(r managerstore.ExternalDecision, now time.Time) string {
	if r.State == StateSnoozed && r.SnoozeUntil != nil && !now.Before(*r.SnoozeUntil) {
		return StatePending
	}
	return r.State
}

func view(r managerstore.ExternalDecision, now time.Time, payload bool) Decision {
	out := Decision{ID: r.ID, Source: r.Source, DedupeKey: r.DedupeKey, StateHash: r.StateHash, State: effective(r, now),
		TodoID: r.TodoID, ExternalRef: r.ExternalRef, ResumePolicy: r.ResumePolicy, InboxItemID: r.InboxItemID,
		ActionID: r.ActionID, CustomText: r.CustomText, Note: r.Note, SnoozeUntil: r.SnoozeUntil, ResolvedAt: r.ResolvedAt,
		OutcomeSummary: r.OutcomeSummary, ClosedAt: r.ClosedAt, WithdrawResolution: r.WithdrawResolution,
		ResumeStatus: r.ResumeStatus, ResumeTarget: r.ResumeTarget, ResumedAt: r.ResumedAt, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt}
	_ = json.Unmarshal(r.Card, &out.Card)
	_ = json.Unmarshal(r.Evidence, &out.Evidence)
	if out.State == StatePending {
		out.SnoozeUntil = nil
	}
	if payload {
		out.Payload = r.Payload
	}
	if roomRef(r.Source, r.ExternalRef) {
		out.RoomID = r.ExternalRef
	}
	if held := releaseOf(r); held != nil {
		out.RoomID, out.Message = held.Room, &Message{Text: held.Text}
	}
	return out
}

func (d *Domain) changed(ctx context.Context) {
	d.d.Changed(context.WithoutCancel(ctx))
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// resumeID names the one wake a decision's closing may send: one per epoch (a reopened decision closes again anew).
func resumeID(r managerstore.ExternalDecision) string {
	return "dcr_" + r.ID + "_" + strconv.FormatInt(r.Epoch, 10)
}

// queueResume arms the to-do's wake when r is bound (or may be) and its policy wakes anything; a question Persona
// queued bound to no to-do wakes the main conversation that asked it.
func queueResume(r *managerstore.ExternalDecision) {
	if r.ResumePolicy == ResumeNone || r.TodoID == "" && r.ExternalRef == "" && r.Source != InternalSource {
		r.ResumeStatus = ""
		return
	}
	r.ResumeStatus, r.ResumeDeliveryID, r.ResumeTarget, r.ResumedAt = deliveryPending, resumeID(*r), "", nil
}

// Upsert raises or refreshes the decision source keeps under key. The same state_hash changes nothing: it is read
// without a write transaction, and nobody is told. A closed decision comes back only when the request asks for it
// (reopen_on_change) and its state_hash changed.
func (d *Domain) Upsert(ctx context.Context, source, key string, in UpsertRequest) (UpsertResult, error) {
	in, bad := normalizeUpsert(source, key, in)
	if bad != nil {
		return UpsertResult{}, bad
	}
	st, err := d.store()
	if err != nil {
		return UpsertResult{}, err
	}
	now := d.now()
	if cur, ok, err := st.ExternalDecisionByKey(ctx, source, key); err != nil {
		return UpsertResult{}, err
	} else if ok && cur.StateHash == in.StateHash {
		return UpsertResult{Decision: view(cur, now, false)}, nil
	}
	if in.TodoID == "" && !roomRef(source, in.ExternalRef) {
		in.TodoID = d.matchTodo(ctx, in.ExternalRef)
	}
	card, _ := json.Marshal(in.Card)
	var row managerstore.ExternalDecision
	res := UpsertResult{}
	err = st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		cur, ok, err := tx.DecisionByKey(source, key)
		if err != nil {
			return err
		}
		if !ok {
			row = managerstore.ExternalDecision{ID: "odc_" + randomHex(12), Source: source, DedupeKey: key, StateHash: in.StateHash,
				State: StatePending, Epoch: 1, Card: card, Payload: in.Payload, TodoID: in.TodoID, ExternalRef: in.ExternalRef,
				ResumePolicy: in.ResumePolicy, InboxItemID: in.InboxItemID, ReopenOnChange: in.ReopenOnChange,
				Evidence: json.RawMessage("[]"), CreatedAt: now, UpdatedAt: now}
			res.Created, res.Changed = true, true
			return tx.InsertDecision(row)
		}
		row = cur
		if cur.StateHash == in.StateHash {
			return nil
		}
		row.StateHash, row.Payload, row.ExternalRef = in.StateHash, in.Payload, in.ExternalRef
		// What the owner decided on stays as they saw it: their pick may be cited (OwnerAnswer).
		if !picked(cur.State, cur.ResolvedAt, cur.ActionID) || closed(cur.State) && in.ReopenOnChange {
			row.Card = card
		}
		row.ResumePolicy, row.InboxItemID, row.ReopenOnChange = in.ResumePolicy, in.InboxItemID, in.ReopenOnChange
		row.TodoID = cmp.Or(in.TodoID, row.TodoID) // a binding stays when the source stops naming it
		if closed(cur.State) && in.ReopenOnChange {
			row = reopened(row)
		}
		row.UpdatedAt, res.Changed = now, true
		return tx.UpdateDecision(row)
	})
	if err != nil {
		return UpsertResult{}, err
	}
	res.Decision = view(row, now, false)
	if res.Changed {
		d.changed(ctx)
	}
	return res, nil
}

// reopened is a closed decision back to pending for a new round: its earlier pick, outcome and wake are cleared,
// and its epoch moves on so its next closing may wake the to-do again.
func reopened(r managerstore.ExternalDecision) managerstore.ExternalDecision {
	r.State, r.Epoch = StatePending, r.Epoch+1
	r.ActionID, r.CustomText, r.Note, r.SnoozeUntil, r.ResolvedAt, r.DispatchStatus, r.DispatchedAt = "", "", "", nil, nil, "", nil
	r.OutcomeSummary, r.Evidence, r.ClosedAt, r.WithdrawResolution = "", json.RawMessage("[]"), nil, ""
	r.ResumeStatus, r.ResumeDeliveryID, r.ResumeTarget, r.ResumedAt = "", "", "", nil
	return r
}

// Withdraw closes the decision source keeps under key: the source saw it handled or gone elsewhere. Resolved or
// cancelled elsewhere wakes a bound to-do (once); obsolete wakes nobody. A closed decision stays as it is.
func (d *Domain) Withdraw(ctx context.Context, source, key string, in WithdrawRequest) (UpsertResult, error) {
	if e := validSource(source); e != nil {
		return UpsertResult{}, e
	}
	if e := validKey(key); e != nil {
		return UpsertResult{}, e
	}
	in, bad := normalizeWithdraw(in)
	if bad != nil {
		return UpsertResult{}, bad
	}
	st, err := d.store()
	if err != nil {
		return UpsertResult{}, err
	}
	now := d.now()
	var row managerstore.ExternalDecision
	res := UpsertResult{}
	err = st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		cur, ok, err := tx.DecisionByKey(source, key)
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound
		}
		row = cur
		if closed(cur.State) {
			return nil
		}
		row.State, row.WithdrawResolution, row.ClosedAt, row.UpdatedAt = StateWithdrawn, in.Resolution, &now, now
		row.OutcomeSummary = cmp.Or(in.EvidenceSummary, row.OutcomeSummary)
		if row.DispatchStatus == deliveryPending {
			row.DispatchStatus = deliverySkipped
		}
		if in.Resolution == WithdrawResolvedExternally || in.Resolution == WithdrawCancelledExternally {
			queueResume(&row)
		}
		res.Changed = true
		return tx.UpdateDecision(row)
	})
	if err != nil {
		return UpsertResult{}, err
	}
	res.Decision = view(row, now, false)
	if res.Changed {
		d.changed(ctx)
	}
	return res, nil
}

// Get reads one decision with its payload.
func (d *Domain) Get(ctx context.Context, id string) (Decision, error) {
	st, err := d.store()
	if err != nil {
		return Decision{}, err
	}
	r, ok, err := st.ExternalDecision(ctx, id)
	if err != nil {
		return Decision{}, err
	}
	if !ok {
		return Decision{}, errNotFound
	}
	return view(r, d.now(), true), nil
}

// List lists the open decisions and those closed in the last day, newest change first, without their payloads.
func (d *Domain) List(ctx context.Context) ([]Decision, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	now := d.now()
	rows, err := st.ExternalDecisions(ctx, []string{StatePending, StateSnoozed, StateExecuting}, now.Add(-shownClosed), 200)
	if err != nil {
		return nil, err
	}
	out := make([]Decision, 0, len(rows))
	for _, r := range rows {
		out = append(out, view(r, now, false))
	}
	return out, nil
}

// supportsCustom says whether a decision accepts a free-form owner custom decision: Persona's own queued questions
// (decision_request / ask_escalate) and external cards whose resolution relays to the main conversation. A release
// card sends the words it shows or none.
func supportsCustom(cur managerstore.ExternalDecision, card Card) bool {
	if cur.Source == InternalSource {
		return releaseOf(cur) == nil
	}
	return slices.ContainsFunc(card.Actions, func(a Action) bool { return a.OnPick == PickRelayMain })
}

// pick applies the owner's pick to r inside a transaction.
func pick(tx *managerstore.DecisionTx, in ResolveRequest, now time.Time) (managerstore.ExternalDecision, error) {
	cur, ok, err := tx.Decision(in.ID)
	if err != nil {
		return managerstore.ExternalDecision{}, err
	}
	if !ok {
		return managerstore.ExternalDecision{}, errNotFound
	}
	if effective(cur, now) != StatePending {
		e := newError(http.StatusConflict, CodeNotPending, "the decision is "+cur.State+", not waiting for you")
		v := view(cur, now, false)
		e.Decision = &v
		return managerstore.ExternalDecision{}, e
	}
	if in.ExpectedStateHash != cur.StateHash {
		e := newError(http.StatusConflict, CodeStateChanged, "the decision changed since it was shown; look at it again")
		v := view(cur, now, false)
		e.Decision = &v
		return managerstore.ExternalDecision{}, e
	}
	var card Card
	_ = json.Unmarshal(cur.Card, &card)
	r := cur
	if in.ActionID == ActionCustom {
		if !supportsCustom(cur, card) {
			return managerstore.ExternalDecision{}, invalid("this decision does not accept custom instructions")
		}
		r.ActionID, r.CustomText, r.Note, r.ResolvedAt, r.UpdatedAt, r.SnoozeUntil = ActionCustom, in.CustomText, in.Note, &now, now, nil
		if cur.Source == InternalSource {
			r.State, r.ClosedAt, r.OutcomeSummary = StateCompleted, &now, in.CustomText
			queueResume(&r)
		} else {
			r.State, r.DispatchStatus, r.DispatchedAt = StateExecuting, deliveryPending, nil
		}
		return r, tx.UpdateDecision(r)
	}
	i := slices.IndexFunc(card.Actions, func(a Action) bool { return a.ID == in.ActionID })
	if i < 0 {
		return managerstore.ExternalDecision{}, invalid("action_id is none of the card's actions")
	}
	a := card.Actions[i]
	r.ActionID, r.CustomText, r.Note, r.ResolvedAt, r.UpdatedAt, r.SnoozeUntil = a.ID, "", in.Note, &now, now, nil
	switch a.OnPick {
	case PickDismiss:
		r.State, r.ClosedAt = StateDismissed, &now
		if releaseOf(cur) != nil { // the words are dropped
			r.DispatchStatus, r.DispatchedAt = deliveryPending, nil
		}
	case PickRelease:
		r.State, r.ClosedAt, r.OutcomeSummary = StateCompleted, &now, answerOf(card, a.ID)
		r.DispatchStatus, r.DispatchedAt = deliveryPending, nil
	case PickAnswer:
		r.State, r.ClosedAt, r.OutcomeSummary = StateCompleted, &now, answerOf(card, a.ID)
		queueResume(&r)
	case PickSnooze:
		until := now.Add(time.Duration(a.SnoozeSeconds) * time.Second)
		r.State, r.SnoozeUntil = StateSnoozed, &until
	case PickRelayMain:
		r.State, r.DispatchStatus, r.DispatchedAt = StateExecuting, deliveryPending, nil
	}
	return r, tx.UpdateDecision(r)
}

func checkPick(in *ResolveRequest) *Error {
	if in.ID == "" {
		return invalid("id and action_id are required")
	}
	if in.ExpectedStateHash == "" {
		return invalid("expected_state_hash is required")
	}
	var e *Error
	if in.CustomText, e = text("custom_text", in.CustomText, maxAnswerText, false); e != nil {
		return e
	}
	if in.Note, e = text("note", in.Note, maxNote, false); e != nil {
		return e
	}
	if in.ActionID == "" && in.CustomText != "" {
		in.ActionID = ActionCustom
	}
	if in.ActionID == "" {
		return invalid("id and action_id are required")
	}
	if in.ActionID == ActionCustom {
		if in.CustomText == "" {
			return invalid("custom_text is required for a custom decision")
		}
		return nil
	}
	if in.CustomText != "" {
		return invalid("custom_text cannot be combined with a preset action_id")
	}
	return nil
}

// Resolve applies the owner's pick on one decision, refused when the decision no longer waits for the owner or
// changed since it was shown (expected_state_hash).
func (d *Domain) Resolve(ctx context.Context, in ResolveRequest) (Decision, error) {
	res, err := d.Batch(ctx, BatchRequest{Items: []ResolveRequest{in}})
	if err != nil {
		return Decision{}, err
	}
	if it := res.Results[0]; !it.OK {
		return Decision{}, it.err
	}
	return *res.Results[0].Decision, nil
}

// Batch applies several picks, each on its own: one refused leaves the others. The pointers of the picks that relay
// to the main conversation go out together as one message.
func (d *Domain) Batch(ctx context.Context, in BatchRequest) (BatchResult, error) {
	if len(in.Items) == 0 || len(in.Items) > maxBatch {
		return BatchResult{}, invalid("items must hold 1 to 20 picks")
	}
	st, err := d.store()
	if err != nil {
		return BatchResult{}, err
	}
	d.delivering.Lock()
	out := BatchResult{Results: make([]BatchItem, 0, len(in.Items))}
	var taken []proto.ResumedDecision
	for _, item := range in.Items {
		res, now := BatchItem{ID: item.ID}, d.now() // each at its own time: they are delivered in the order they were given
		if e := checkPick(&item); e != nil {
			res.Code, res.Error, res.err = e.Code, e.Error(), e
			out.Results = append(out.Results, res)
			continue
		}
		if e := d.checkRelease(ctx, st, item); e != nil {
			res.Code, res.Error, res.Decision, res.err = e.Code, e.Error(), e.Decision, e
			out.Results = append(out.Results, res)
			continue
		}
		var row managerstore.ExternalDecision
		err := st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
			var err error
			row, err = pick(tx, item, now)
			return err
		})
		var e *Error
		switch {
		case errors.As(err, &e):
			res.Code, res.Error, res.Decision, res.err = e.Code, e.Error(), e.Decision, e
		case err != nil:
			res.Code, res.Error, res.err = CodeUnavailable, "the decision could not be saved", err
		default:
			v := view(row, now, false)
			res.OK, res.Decision, taken = true, &v, append(taken, answerTo(row, row.TodoID))
		}
		out.Results = append(out.Results, res)
	}
	// before anybody hears of them: the main conversation's own message about an answer comes after the record of it
	if k, ok := d.d.Host.(Keeper); ok && len(taken) > 0 {
		k.KeepAnswers(ctx, taken)
	}
	d.delivering.Unlock()
	if len(taken) > 0 {
		d.changed(ctx)
	}
	return out, nil
}

// Complete records what came of acting on an executing decision. needs_owner_retry puts it back in front of the
// owner; every other outcome closes it and wakes a bound to-do once.
func (d *Domain) Complete(ctx context.Context, in CompleteRequest) (Decision, error) {
	in, bad := normalizeComplete(in)
	if bad != nil {
		return Decision{}, bad
	}
	st, err := d.store()
	if err != nil {
		return Decision{}, err
	}
	if in.Evidence == nil {
		in.Evidence = []Evidence{}
	}
	evidence, _ := json.Marshal(in.Evidence)
	now := d.now()
	var row managerstore.ExternalDecision
	err = st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		cur, ok, err := tx.Decision(in.ID)
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound
		}
		if cur.State != StateExecuting {
			return newError(http.StatusConflict, CodeNotExecuting, "decision "+cur.ID+" is "+cur.State+
				"; only a decision the owner sent to be acted on can be completed")
		}
		row = cur
		row.OutcomeSummary, row.Evidence, row.UpdatedAt = in.Summary, evidence, now
		if row.DispatchStatus == deliveryPending {
			row.DispatchStatus = deliverySkipped
		}
		if in.Outcome == OutcomeNeedsOwnerRetry {
			row.State, row.ActionID, row.CustomText, row.Note, row.ResolvedAt = StatePending, "", "", "", nil
		} else {
			row.State, row.ClosedAt = in.Outcome, &now
			queueResume(&row)
		}
		return tx.UpdateDecision(row)
	})
	if err != nil {
		return Decision{}, err
	}
	d.changed(ctx)
	return view(row, now, true), nil
}

// matchTodo is the one open to-do waiting on ref: bound to it by an earlier decision or naming it in its own record.
// None, or more than one, is no match.
func (d *Domain) matchTodo(ctx context.Context, ref string) string {
	if ref == "" {
		return ""
	}
	var ids []string
	if st, err := d.store(); err == nil {
		ids, _ = st.ExternalDecisionTodos(ctx, ref)
	}
	if d.d.Host != nil {
		ids = append(ids, d.d.Host.RefTodos(ctx, ref)...)
	}
	found := ""
	for _, id := range ids {
		if id == found {
			continue
		}
		r, err := d.d.Host.TodoRoute(ctx, id)
		if err != nil || !r.Found || !r.Open || !r.Waiting {
			continue
		}
		if found != "" {
			return ""
		}
		found = id
	}
	return found
}

// Run delivers what waits to be delivered whenever something changed, and retries what could not be delivered.
func (d *Domain) Run(ctx context.Context) {
	for {
		d.Deliver(ctx)
		select {
		case <-ctx.Done():
			return
		case <-d.kick:
		case <-d.clock.After(retryEvery):
		}
	}
}

// Deliver sends the pending pointers to the main conversation (as one message) and the pending to-do wakes.
func (d *Domain) Deliver(ctx context.Context) {
	if d.d.Host == nil {
		return
	}
	st, err := d.store()
	if err != nil {
		return
	}
	d.delivering.Lock()
	defer d.delivering.Unlock()
	due, err := st.DueExternalDecisions(ctx, 100)
	if err != nil {
		d.d.Logf("decisions: read what is due: %v", err)
		return
	}
	var dispatch, resumes, releases []managerstore.ExternalDecision
	for _, r := range due {
		if r.DispatchStatus == deliveryPending && r.State == StateExecuting {
			dispatch = append(dispatch, r)
		}
		if r.DispatchStatus == deliveryPending && releaseOf(r) != nil {
			releases = append(releases, r)
		}
		if r.ResumeStatus == deliveryPending {
			resumes = append(resumes, r)
		}
	}
	if len(releases) > 0 {
		d.releases(ctx, st, releases)
	}
	if len(dispatch) > 0 {
		d.dispatch(ctx, st, dispatch)
	}
	if len(resumes) > 0 {
		d.resumeBatch(ctx, st, resumes)
	}
}

// dispatch puts one pointer per decision into the main conversation, all in one message.
func (d *Domain) dispatch(ctx context.Context, st Store, rows []managerstore.ExternalDecision) {
	items, details := make([]prompts.DecisionPointer, 0, len(rows)), make([]proto.ResumedDecision, 0, len(rows))
	h := sha256.New()
	for _, r := range rows {
		items = append(items, prompts.DecisionPointer{ID: r.ID, Action: r.ActionID, Custom: r.ActionID == ActionCustom})
		details = append(details, answerTo(r, r.TodoID))
		h.Write([]byte(r.ID + "/" + strconv.FormatInt(r.Epoch, 10) + "\n"))
	}
	once := "dcd_" + hex.EncodeToString(h.Sum(nil)[:12])
	msg := prompts.RenderDecisionWake(prompts.DecisionDispatchWake, prompts.RenderDecisionDispatch(items))
	if err := d.d.Host.SendResume(ctx, nil, msg, once, true, details); err != nil {
		d.d.Logf("decisions: tell the main conversation about %d decisions: %v", len(rows), err)
		return
	}
	now := d.now()
	err := st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		for _, r := range rows {
			cur, ok, err := tx.Decision(r.ID)
			if err != nil {
				return err
			}
			if !ok || cur.Epoch != r.Epoch || cur.DispatchStatus != deliveryPending {
				continue
			}
			cur.DispatchStatus, cur.DispatchedAt = deliveryDelivered, &now
			if err := tx.UpdateDecision(cur); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		d.d.Logf("decisions: record the pointers sent: %v", err)
	}
}
