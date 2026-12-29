package peera2a

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Callback is a peer's report on task id (POST /api/v1/a2a/callbacks/{task_id}). The same idempotency key answers
// the task as it is and changes nothing, so a report repeated is recorded, and routed, once.
//
// may says whose tasks the credential may report on (G1): a credential bound to a peer (a2a.callback:<peer_id>) only
// that peer's; a report on another peer's task is refused before anything about the task is told.
func (d *Domain) Callback(ctx context.Context, id string, rep Report, may func(peer string) bool) (Task, bool, error) {
	switch {
	case rep.Protocol != Protocol:
		return Task{}, false, badRequest("protocol must be " + Protocol)
	case rep.TaskID != "" && rep.TaskID != id:
		return Task{}, false, badRequest("task_id does not match the callback's task")
	case !routable(rep.State) && rep.State != StateAccepted:
		return Task{}, false, badRequest("state must be completed, failed, needs_input or cancelled")
	case rep.IdempotencyKey == "" || len(rep.IdempotencyKey) > maxKeyLen || hasControl(rep.IdempotencyKey):
		return Task{}, false, badRequest("idempotency_key is required: at most 200 characters")
	}
	st, err := d.store()
	if err != nil {
		return Task{}, false, err
	}
	if d.deps.Hooks != nil {
		// A2AReceived judges the words outside a transaction, once: a report recorded before, or one the task cannot
		// take, is not judged.
		var r managerstore.PeerTask
		var seen bool
		if err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
			var err error
			r, seen, err = reported(tx, id, rep, may)
			return err
		}); err != nil {
			return Task{}, false, err
		}
		if !seen && CanTransition(r.State, rep.State) {
			if err := d.admitCallback(ctx, r, &rep); err != nil {
				return Task{}, false, err
			}
		}
	}
	now := d.now()
	var row managerstore.PeerTask
	dup := false
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, seen, err := reported(tx, id, rep, may)
		if err != nil {
			return err
		}
		row, dup = r, seen
		if seen {
			return nil
		}
		if err := setState(&r, rep, now); err != nil {
			return err
		}
		row = r
		if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "callback", IdempotencyKey: rep.IdempotencyKey,
			State: r.State, Summary: clip(r.Summary, 300), Error: r.Error, At: now}); err != nil {
			return err
		}
		return tx.UpdateTask(r)
	})
	if err != nil {
		return Task{}, false, err
	}
	if !dup {
		d.changed(ctx, row)
		d.route(ctx, row)
	}
	return toTask(row), dup, nil
}

// reported is task id, which rep reports on with may's leave, and whether it did before under rep's key.
func reported(tx *managerstore.PeerA2ATx, id string, rep Report, may func(peer string) bool) (managerstore.PeerTask, bool, error) {
	r, found, err := tx.Task(id)
	switch {
	case err != nil:
		return r, false, err
	case !found:
		return r, false, errNotFound
	case may != nil && !may(r.PeerID):
		return r, false, newError(http.StatusForbidden, CodeForbidden, "this credential reports for another peer's tasks")
	case r.Binding != "" && r.Binding != string(a2awire.BindingPersonaPush):
		return r, false, newError(http.StatusConflict, CodeWrongState, "task "+id+" is not reported by callback ("+r.Binding+")")
	}
	if _, err := taskPeer(tx, r); err != nil {
		return r, false, err
	}
	_, seen, err := tx.EventByKey(id, rep.IdempotencyKey)
	return r, seen, err
}

// Cancel withdraws a task that has not ended: Persona stops waiting for it. A standard agent is asked to cancel it
// (CancelTask); a pulling agent is told on its next renewal or report; persona.a2a.v1 has no cancel request, so a
// push peer that already works on it is not told.
func (d *Domain) Cancel(ctx context.Context, id string) (Task, error) {
	st, err := d.store()
	if err != nil {
		return Task{}, err
	}
	note := ""
	if r, found, err := st.PeerTask(ctx, id); err == nil && found {
		note = d.cancelRemote(ctx, st, r)
	}
	now := d.now()
	var row managerstore.PeerTask
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, found, err := tx.Task(id)
		if err != nil {
			return err
		}
		if !found {
			return errNotFound
		}
		if err := setState(&r, Report{State: StateCancelled, Error: strings.TrimSuffix("cancelled by the owner; "+note, "; ")}, now); err != nil {
			return err
		}
		if leased(r.Binding) {
			r.CancelRequested = true
		}
		r.RoutedEpoch, row = r.Epoch, r // the owner did it: nobody is told
		if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "owner", State: r.State, Error: r.Error, At: now}); err != nil {
			return err
		}
		return tx.UpdateTask(r)
	})
	if err != nil {
		return Task{}, err
	}
	d.changed(ctx, row)
	return toTask(row), nil
}

const routeRetry = time.Minute

// route tells the task's callback ref about its latest state, once per change: a to-do gets a line in its notes and
// its live supervisor or worker is woken, a decision gets the line as evidence and its to-do is woken, an Inbox item
// a completed task handled is marked so quietly, and a conversation gets a short notice. Failed and needs_input news
// for an Inbox item goes to the conversation that delegated it. A route that fails is tried again by the sweep.
func (d *Domain) route(ctx context.Context, r managerstore.PeerTask) {
	if r.RoutedEpoch >= r.Epoch || !routable(r.State) {
		return
	}
	d.mu.Lock()
	wait := d.retry[r.ID]
	d.mu.Unlock()
	if d.clock.Now().Before(wait) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	target, err := d.deliver(ctx, r)
	d.mu.Lock()
	if err != nil {
		d.retry[r.ID] = d.clock.Now().Add(routeRetry)
	} else {
		delete(d.retry, r.ID)
	}
	d.mu.Unlock()
	if err != nil {
		d.logf("a2a: tell the %s %s about %s: %v", r.CallbackKind, r.CallbackID, r.ID, err)
		return
	}
	st, err := d.store()
	if err != nil {
		return
	}
	now := d.now()
	var row managerstore.PeerTask
	if err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		cur, found, err := tx.Task(r.ID)
		if err != nil || !found || cur.Epoch != r.Epoch {
			return err
		}
		cur.RoutedEpoch, cur.RouteTarget, cur.RoutedAt = r.Epoch, target, &now
		row = cur
		return tx.UpdateTask(cur)
	}); err != nil {
		d.logf("a2a: record the route of %s: %v", r.ID, err)
		return
	}
	if row.ID != "" {
		d.changed(ctx, row)
	}
}

// deliver takes the news of r to its callback ref and says where it went.
func (d *Domain) deliver(ctx context.Context, r managerstore.PeerTask) (string, error) {
	text := prompts.RenderPeerTaskUpdate(prompts.PeerTaskUpdate{ID: r.ID, Peer: r.PeerID, State: r.State, Intent: r.Intent,
		Summary: r.Summary, Error: r.Error})
	once := "xa2a-" + r.ID + "-" + strconv.FormatInt(r.Epoch, 10)
	line := noteLine(r)
	router := d.router()
	if router == nil && r.CallbackKind != RefInbox {
		return "", errUnavailable
	}
	switch r.CallbackKind {
	case RefTodo:
		if err := router.NoteTodo(ctx, r.CallbackID, line); err != nil {
			d.logf("a2a: note %s on to-do %s: %v", r.ID, r.CallbackID, err)
		}
		target, err := router.WakeTodo(ctx, r.CallbackID, text, once)
		return "todo:" + r.CallbackID + ":" + target, err
	case RefDecision:
		todo, err := router.DecisionEvidence(ctx, r.CallbackID, line)
		if err != nil {
			d.logf("a2a: evidence %s on decision %s: %v", r.ID, r.CallbackID, err)
		}
		if todo != "" {
			target, err := router.WakeTodo(ctx, todo, text, once)
			return "decision:" + r.CallbackID + ":todo:" + target, err
		}
		return "decision:" + r.CallbackID + ":main", router.SendConversation(ctx, "", "", text, once)
	case RefInbox:
		if d.deps.Inbox != nil {
			if err := d.deps.Inbox.LinkA2A(ctx, r.CallbackID, r.ID, r.State, r.Summary, "peer:"+r.PeerID); err != nil {
				return "", err
			}
		}
		if r.State == StateCompleted || r.State == StateCancelled {
			return "inbox:" + r.CallbackID, nil
		}
		if router == nil {
			return "", errUnavailable
		}
		return "inbox:" + r.CallbackID + ":" + d.origin(r), router.SendConversation(ctx, r.MachineID, r.SessionID, text, once)
	}
	machine, session := "", ""
	if m, s, ok := strings.Cut(r.CallbackID, "/"); ok {
		machine, session = m, s
	}
	return "conversation:" + r.CallbackID, router.SendConversation(ctx, machine, session, text, once)
}

func (d *Domain) origin(r managerstore.PeerTask) string {
	if r.SessionID == "" {
		return "main"
	}
	return r.MachineID + "/" + r.SessionID
}

// noteLine is the line a to-do's notes or a decision's evidence get: the task, its state, and the peer's summary.
func noteLine(r managerstore.PeerTask) string {
	words := r.Summary
	if words == "" {
		words = r.Error
	}
	line := "[" + r.ID + " · peer:" + r.PeerID + " · " + r.State + "]"
	if words = strings.Join(strings.Fields(words), " "); words != "" {
		line += " " + clip(words, 400)
	}
	return line
}

// Get reads one task with its events.
func (d *Domain) Get(ctx context.Context, id string) (Detail, error) {
	st, err := d.store()
	if err != nil {
		return Detail{}, err
	}
	r, found, err := st.PeerTask(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	if !found {
		return Detail{}, errNotFound
	}
	events, err := st.PeerTaskEvents(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	out := Detail{Task: toTask(r), Events: []Event{}}
	for _, e := range events {
		out.Events = append(out.Events, Event{Seq: e.Seq, Source: e.Source, State: e.State, Summary: e.Summary, Error: e.Error,
			HTTPStatus: e.HTTPStatus, At: e.At})
	}
	arts, err := st.PeerTaskArtifacts(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	for _, a := range arts {
		out.Artifacts = append(out.Artifacts, artifactView(a, viewPartRunes))
	}
	out.ArtifactCount = len(arts)
	return out, nil
}

// ListQuery narrows a list of tasks.
type ListQuery struct {
	States []string
	PeerID string
	Before time.Time
	Limit  int
}

// List lists tasks, most recently changed first.
func (d *Domain) List(ctx context.Context, q ListQuery) ([]Task, error) {
	for _, s := range q.States {
		if !slices.Contains(States, s) {
			return nil, badRequest("unknown state " + s)
		}
	}
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.PeerTasks(ctx, managerstore.PeerTaskFilter{States: q.States, PeerID: q.PeerID, Before: q.Before, Limit: q.Limit})
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	counts, err := st.PeerArtifactCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(rows))
	for _, r := range rows {
		t := toTask(r)
		t.ArtifactCount = counts[r.ID]
		out = append(out, t)
	}
	return out, nil
}

const (
	sweepInterval = 5 * time.Second
	sweepBatch    = 20
)

// Sweep posts the tasks whose next attempt is due and routes the news no route has taken yet.
func (d *Domain) Sweep(ctx context.Context) {
	st, err := d.store()
	if err != nil {
		return
	}
	due, err := st.PeerTasksDue(ctx, d.now(), sweepBatch)
	if err != nil {
		d.logf("a2a: read the due tasks: %v", err)
	}
	for _, r := range due {
		d.post(ctx, r.ID)
	}
	unrouted, err := st.PeerTasksUnrouted(ctx, sweepBatch*5)
	if err != nil {
		d.logf("a2a: read the unrouted tasks: %v", err)
	}
	for _, r := range unrouted {
		d.route(ctx, r)
	}
	polls, err := st.PeerTasksToPoll(ctx, d.now(), sweepBatch)
	if err != nil {
		d.logf("a2a: read the tasks to poll: %v", err)
	}
	for _, r := range polls {
		d.poll(ctx, st, r)
	}
	d.lapseLeases(ctx, st)
	d.refreshCards(ctx, st)
	if now := d.now(); now.Sub(d.pruned) > time.Hour {
		d.pruned = now
		if _, err := st.PruneA2AAudit(ctx, now.Add(-auditKeep)); err != nil {
			d.logf("a2a: prune the audit: %v", err)
		}
	}
}

// Run sweeps until ctx ends.
func (d *Domain) Run(ctx context.Context) {
	for {
		d.Sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-d.clock.After(sweepInterval):
		}
	}
}
