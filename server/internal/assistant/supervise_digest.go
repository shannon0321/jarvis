package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/quietturn"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// ---- the supervision message ----

// superviseTool marks a queued supervision message (relayMsg.Tool).
const superviseTool = "supervise"

// Normalize durable outbox and queued digest entries before routing them.
func (g *superviseSignal) UnmarshalJSON(data []byte) error {
	type wire superviseSignal
	if err := json.Unmarshal(data, (*wire)(g)); err != nil {
		return err
	}
	switch g.Kind {
	case "main_reviewed":
		g.Kind = sigAccepted
	case sigMainCloseout:
		g.SupervisorUp = true
	}
	return nil
}

// Deliverable admits only the current wire kinds. Retired outbox entries are acknowledged.
func (g superviseSignal) Deliverable() bool {
	return supervision.ActiveSignal(g.Kind) && !(g.Kind == sigWorkerInput && g.Report == upReportProgress)
}

// sendDigest puts the due signals into their supervisors' conversations, one supervision message each: now, or queued
// behind its turn (a message still queued takes these in too). A signal goes to its task's leader, to the background
// supervisor for a task no leader supervises (made here on first use, supervise_background.go), or to the main
// conversation (digestTo, supervise_leader.go); while no main conversation is set, what would go to it goes to the
// conversation that dispatched its task (routeTo), but nothing that asks for a verdict goes to a main one that was
// replaced (reviewTo). A signal that no longer holds (answered, done, reviewed meanwhile) is dropped.
func (s *Service) sendDigest(ctx context.Context) { s.runDigest(ctx, false) }

func (s *Service) runDigest(ctx context.Context, fromTimer bool) {
	b := &s.supervise
	b.digestMu.Lock()
	defer b.digestMu.Unlock()
	if fromTimer {
		ctx = s.runCtx()
	}
	if ctx.Err() != nil {
		return
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		b.mu.Lock()
		b.init()
		s.retryDigestLocked(s.superviseTimings().urgent)
		b.mu.Unlock()
		return
	}
	b.routingMu.RLock()
	defer b.routingMu.RUnlock()
	s.restoreSupervisePending(ctx)
	reading, cancel := context.WithTimeout(ctx, replyWait)
	b.ReadReplies(reading, &b.mu, s.lastReply)
	cancel()
	here := s.settings(ctx)
	batch := time.Duration(supervisionBatchMinutesOf(here)) * time.Minute
	b.dedupMu.Lock()
	defer b.dedupMu.Unlock()
	b.Dispatch(ctx, s.supervisionFlow, &b.mu, here.MachineID, here.Main,
		queueTiming(s.superviseTimings(), batch), &digestRun{s: s, settings: here})
}

const (
	replyWait  = 550 * time.Millisecond // one shared budget for enriching stops with their full replies
	replyItems = 20                     // the end of a transcript a last reply is looked for in: notices can follow it
)

// lastReply is what the Agent that stop is about said last, empty when it cannot be read now. A closeout is a supervisor
// Agent's word on the work of another one.
func (s *Service) lastReply(ctx context.Context, stop supervision.Signal) supervision.Reply {
	machine, session := stop.Machine, stop.Session
	if stop.Kind == sigMainCloseout {
		t, _ := s.todoNow(stop.Todo)
		worker := lastAgent(t)
		machine, session = worker.MachineID, worker.SessionID
	}
	var page historyPage
	if session != "" {
		_ = s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": session, "limit": replyItems, "lazy_images": true}, &page)
	}
	text, item := textfmt.FinalReply(page.Items, stop.Detail)
	if item == "" {
		return supervision.Reply{Text: text}
	}
	return supervision.Reply{Text: text, Link: deeplink.At(deeplink.Session(machine, session), item)}
}

type digestRun struct {
	s        *Service
	settings Settings
	web      string
}

func (r *digestRun) Available(ctx context.Context, to string) bool {
	m := r.s.conversationMachine(ctx, to, "")
	c, ok := r.s.session(ctx, m, to)
	return ok && c.Assistant && !c.IsSubagent && r.s.conversationAvailable(ctx, m, to) == nil && r.s.conversationIDAvailable(ctx, to) == nil
}

func (r *digestRun) Prepare(ctx context.Context, there func(string) bool) (supervision.DigestRoutes, string) {
	r.web = r.s.webBase(ctx)
	r.s.rehomeLeaderlessWorkers(ctx)
	// Handover can enqueue the successor's closeout after the initial availability
	// check. Bind routing and delivery to the same Main after claiming the batch.
	r.settings = r.s.settings(ctx)
	return digestRoutes{digestRun: r, available: there}, r.settings.Main
}

func (r *digestRun) Retire(ctx context.Context, signals []superviseSignal, receipt supervision.DigestRetirement) {
	if receipt == supervision.DigestMoot {
		r.s.clearSent(signals)
	} else {
		r.s.ackSupervisePending(signals)
	}
	if receipt != supervision.DigestOutboxAck {
		r.s.turnsTold(ctx, signals)
	}
}

func (r *digestRun) Restore(signals []superviseSignal) { r.s.restoreDigest(signals) }

func (r *digestRun) DeliverLeader(ctx context.Context, target supervision.LeaderTarget, signals []superviseSignal, now time.Time) {
	r.s.deliverToLeaderAgent(ctx, TodoAgent{MachineID: target.Machine, SessionID: target.Session}, signals, r.web, now)
}

func (r *digestRun) ScheduleLocked(now time.Time) { r.s.scheduleDigestLocked(now) }
func (r *digestRun) RetryLocked()                 { r.s.retryDigestLocked(r.s.superviseTimings().urgent) }

type digestRoutes struct {
	*digestRun
	available func(string) bool
}

func (r digestRoutes) Refresh(g supervision.Signal) supervision.Signal {
	original := superviseSignal(g)
	if next := r.s.currentSupervisorSignal(original); next.To != g.To {
		r.s.replaceSupervisePending(original, next)
		return supervision.Signal(next)
	}
	return g
}

func (r digestRoutes) DeferHealthyCheck(ctx context.Context, g supervision.Signal, now time.Time) bool {
	t, ok := r.s.todoNow(g.Todo)
	return ok && t.Supervision != nil && t.Supervision.NextCheckAt != nil && supervisionCheckKey(t.Supervision, t) == g.Key &&
		r.s.deferCheckDueIfHealthy(ctx, t, r.s.taskAgents(ctx, t), maxTime(now, g.At))
}

func (r digestRoutes) SupervisorLaunching(_ context.Context, g supervision.Signal) bool {
	return r.s.supervisorLaunching(superviseSignal(g))
}

func (r digestRoutes) AttachedLeader(g supervision.Signal) (supervision.LeaderTarget, bool, bool) {
	lead, dest, ok := r.s.supervisorRoute(superviseSignal(g))
	return supervision.LeaderTarget{Machine: lead.MachineID, Session: lead.SessionID},
		ok && (dest == taskleader.ToSupervisor || dest == taskleader.Absorbed), dest == taskleader.Absorbed
}

func (r digestRoutes) BoundLeader(g supervision.Signal) (supervision.LeaderTarget, bool, bool) {
	lead, handled, reachable := r.s.leaderRoute(superviseSignal(g))
	return supervision.LeaderTarget{Machine: lead.MachineID, Session: lead.SessionID}, handled, reachable
}

func (r digestRoutes) Escalate(ctx context.Context, g supervision.Signal) (supervision.Signal, bool) {
	original := superviseSignal(g)
	next := r.s.escalateLeaderSignal(ctx, original)
	if next.Todo == "" {
		_, open := r.s.todoNow(g.Todo)
		return supervision.Signal{}, open && r.settings.Main == ""
	}
	r.s.replaceSupervisePending(original, next)
	return supervision.Signal(next), false
}

func (r digestRoutes) StartSupervisor(ctx context.Context, g supervision.Signal) bool {
	return r.s.superviseAuto(ctx, superviseSignal(g))
}

func (r digestRoutes) Settled(g supervision.Signal) bool {
	return r.s.toldWithTask(r.settings, superviseSignal(g), "")
}

func (r digestRoutes) Conversation(ctx context.Context, g supervision.Signal) string {
	return r.s.routeTo(ctx, r.settings, superviseSignal(g), r.available)
}

func (s *Service) routeTo(ctx context.Context, here Settings, g superviseSignal, there func(string) bool) string {
	return s.reviewTo(here, g, supervision.ResolveRouteTarget(s.routeInput(ctx, here, g, false, there)))
}

// toldWithoutMain: signal g can be told now while no main conversation is set: its task leader's agent takes it
// (leaderRoute: never the main conversation's); with that agent unreachable, the conversation above the leader does
// (supervisorAboveTask, the decision escalateLeaderSignal makes, routed as sendDigest routes it); or a conversation does
// (routeTo), or nobody needs to (toldWithTask). A leader's signal with nobody above the leader to tell waits, as every
// signal did before (#5420).
func (r *digestRun) WithoutMain(ctx context.Context, g superviseSignal, there func(string) bool) bool {
	s, here := r.s, r.settings
	if _, dest, ok := s.supervisorRoute(g); ok && (dest == taskleader.ToSupervisor || dest == taskleader.Absorbed) {
		return true
	}
	if _, handled, reachable := s.leaderRoute(g); handled {
		if reachable {
			return true
		}
		t, ok := s.todoNow(g.Todo)
		if !ok {
			return true // its task went meanwhile: nothing is told of it
		}
		up, _ := s.supervisorAboveTask(ctx, t)
		return up != "" && s.routeTo(ctx, here, superviseSignal{Todo: g.Todo, Kind: sigWorkerInput, SupervisorUp: true, To: up}, there) != ""
	}
	return s.toldWithTask(here, g, "") || s.routeTo(ctx, here, g, there) != ""
}

// dispatcherOf is the conversation that dispatched task id, while it can be told now (there): the one its ledger names
// as its supervisor, else the one it was planned
// in (Todo.Origin). "" when neither can, and for a ledger that names a task leader's agent (leaderRef), which is no
// conversation.
func (s *Service) dispatcherOf(id string, there func(string) bool) string {
	t, ok := s.todoNow(id)
	if !ok {
		return ""
	}
	var sup string
	if t.Supervision != nil {
		sup = t.Supervision.Supervisor
	}
	for _, c := range []string{sup, t.Origin} {
		if _, _, ref := parseLeaderRef(c); c != "" && !ref && there(c) {
			return c
		}
	}
	return ""
}

func (r *digestRun) PrepareDelivery(to string, list []superviseSignal) { r.s.remedyGoesTo(to, list) }

func (r *digestRun) Entry(ctx context.Context, g superviseSignal, _ bool) (prompts.SuperviseEntry, bool, bool) {
	return r.s.digestEntryChecked(ctx, g, r.web)
}

func (r *digestRun) RecordTold(ctx context.Context, to string, delivered, checked []superviseSignal) {
	r.s.handoffResultsTold(ctx, delivered)
	r.s.wakesTold(ctx, to, delivered)
	r.s.turnsTold(ctx, checked)
}

func (r *digestRun) LedgerSignals(list []superviseSignal) []supervision.DeliverySignal {
	return deliverySignals(list)
}

// Durable reports whether every signal that is about to be delivered still has its exact durable
// outbox entry. A failed initial write must never turn into a successful send and told receipt before a retry lands it.
func (d *digestRun) Durable(list []superviseSignal) bool {
	s := d.s
	if s.store() == nil {
		return true
	}
	r := &s.relays
	r.mu.Lock()
	defer r.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return false
	}
	for _, g := range list {
		if cur, ok := r.st.SupervisePending[g.id()]; !ok || cur.Key != g.Key {
			return false
		}
	}
	return true
}

func needsReview(g superviseSignal) bool { return supervision.Signal(g).NeedsReview() }

func (r *digestRun) Queued(to string, list []superviseSignal) []superviseSignal {
	review := to == r.settings.Main && slices.ContainsFunc(list, needsReview)
	return r.s.queuedDigest(to, &review)
}

// Send projects a structured digest onto the existing relay protocol and commits delivery.
func (r *digestRun) Send(ctx context.Context, to string, entries []prompts.SuperviseEntry, kept []superviseSignal, now time.Time, replace bool) supervision.DigestResult {
	s, here := r.s, r.settings
	b := &s.supervise
	msg := relayMsg{From: superviseTool, FromTitle: "督办", Tool: superviseTool, At: now.UTC()}
	msg.setDigest(to == here.Main, kept)
	targetMachine := cmp.Or(s.conversationMachine(ctx, to, ""), here.MachineID)
	var c proto.Session
	var ok, queue bool
	if !replace {
		c, ok = s.session(ctx, targetMachine, to)
		queue = !ok || c.Starting || s.relayBusy(targetMachine, c) || s.relayWaits(to, msg)
		// Persist the complete envelope and its stable delivery ID before
		// even an idle logical conversation can take the batch.
		if !queue {
			if st, ok := s.store().(logicalSwitchStore); ok {
				root, err := st.LogicalConversation(ctx, targetMachine, to)
				queue = err != nil || root != nil
			}
		}
		if !queue && !s.addCheckCounts(ctx, entries, kept) {
			r.Restore(kept)
			return supervision.DigestFailed
		}
	}
	msg.Text = s.renderQueuedDigest(ctx, to, entries, &msg)
	// Bind the source envelope before dispatch. Only the physical offer
	// carries RunTargets. Session reads cannot start a supervision run.
	if batch := supervision.DeliveryID(s.deliveryContext(ctx, to, kept)); batch != "" {
		msg.OnceID = conversation.RelayID(to, superviseTool, superviseTool, "", time.Time{}, batch)
	}
	if replace {
		if !s.replaceQueuedSupervise(to, msg) {
			return supervision.DigestFailed
		}
		b.mu.Lock()
		b.SetQueuedLocked(to, kept)
		b.mu.Unlock()
		s.publish(ctx)
		if msg.MidTurn || msg.MainReview {
			s.drainAfter(targetMachine, to, 0)
		}
		return supervision.DigestQueued
	}
	if to != here.Main {
		s.logf("supervise: %d signal(s) to conversation %s", len(entries), short(to))
	} else {
		s.logf("supervise: %d signal(s) to the main conversation", len(entries))
	}
	if queue {
		if !s.queueDigest(to, msg, kept) {
			return supervision.DigestFailed
		}
		s.publish(ctx)
		if ok && msg.MidTurn {
			s.drainRelays(targetMachine, []proto.Session{c}) // its running turn may take it now
		} else {
			s.drainReady(targetMachine, c, ok)
		}
		return supervision.DigestQueued
	}
	if err := s.tryDirectRelay(ctx, targetMachine, to, &msg); err != nil {
		if s.refusedDirect(ctx, targetMachine, to, msg, err) {
			// A permanent refusal retains review responsibility.
			return supervision.DigestRefused
		}
		s.logf("supervise: %v; queued", err)
		if s.queueDigest(to, msg, kept) {
			s.drainAfter(targetMachine, to, relayRetryGap)
			return supervision.DigestQueued
		}
		return supervision.DigestFailed
	}
	s.supervise.seenRules.Confirm(msg.reviewReceipt)
	b.mu.Lock()
	b.SetQueuedLocked(to, nil)
	b.mu.Unlock()
	return supervision.DigestDelivered
}

func sentUp(list []superviseSignal) bool {
	return slices.ContainsFunc(list, func(g superviseSignal) bool { return g.Deliverable() && g.SupervisorUp })
}

// forgetQueued drops the signals of the supervision message raw (relayMsg.Signals) that has left the relay queue of
// conversation to from the memory of what waits there. Left in it, a later rehoming would tell them again.
func (b *superviseBook) forgetQueued(to, raw string) {
	left, ok := decodeDigestSignals(raw)
	if !ok {
		return
	}
	b.mu.Lock()
	b.ForgetQueuedLocked(to, left)
	b.mu.Unlock()
}

// queueDigest persists a digest that needs a delivery retry or an owner-choice recheck. When the relay queue can't be
// read nothing is queued (false): the signals wait again, no longer marked told (a newer one of the same task and kind
// keeps its place), the message still queued for it (supervise.queued) stays as it was, and the digest is tried again
// in the urgent gap.
func (s *Service) queueDigest(to string, msg relayMsg, kept []superviseSignal) bool {
	b := &s.supervise
	if msg.Signals == "" {
		msg.setDigest(s.isMain(context.Background(), to), kept)
	}
	if n, err := s.queueRelayDurable(to, msg); err == nil && n > 0 {
		b.mu.Lock()
		b.SetQueuedLocked(to, kept)
		b.mu.Unlock()
		return true
	}
	retry := s.superviseTimings().urgent
	s.logf("supervise: the relay queue can't be read; %d signal(s) wait, trying again in %s", len(kept), retry)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	for _, g := range kept {
		id := g.id()
		if b.Sent[id] != g.Key {
			continue // a newer one of its kind went out meanwhile
		}
		delete(b.Sent, id)
		if cur, ok := b.Pending[id]; !ok {
			b.Pending[id] = g
		} else if g.Kind == sigWorkerInput && g.Report != "" && cur.Key != g.Key {
			b.Pending[id] = joinReports(g, cur) // both reports are told, this one first
		}
	}
	s.updateSupervisePending(func(pending map[string]superviseSignal) {
		for _, g := range kept {
			if cur, ok := b.Pending[g.id()]; ok {
				pending[g.id()] = cur
			}
		}
	})
	s.retryDigestLocked(retry)
	return false
}

// replaceQueuedSupervise: a supervision message still waits in the queue: msg takes its place (true).
func (s *Service) replaceQueuedSupervise(to string, msg relayMsg) bool {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return false
	}
	previousQueue := b.st.Queue
	previousPending := maps.Clone(b.st.SupervisePending)
	q := slices.Clone(previousQueue[to])
	for i := range q {
		if q[i].stopped(to) || !b.sameDigest(to, msg.MainReview, q[i].MainReview) {
			continue
		}
		// A withdrawn or doubtful head still owns the outcome of its original send. Let drainRelays check its durable
		// doubt and remove it before a replacement can replay any of the same signals under a new message id (#5732).
		if q[i].Tool == superviseTool && (q[i].Withdrawn || !q[i].DoubtedAt.IsZero() || !q[i].TriedAt.IsZero()) {
			return false
		}
		if q[i].Tool == superviseTool && !q[i].Withdrawn && q[i].DoubtedAt.IsZero() && (i > 0 || !b.draining[to]) {
			q[i] = msg.replacing(q[i], time.Now()) // it waited since then (relay_presence.go)
			if signals, structured := decodeDigestSignals(msg.Signals); structured {
				ackSupervisePendingLocked(b.st.SupervisePending, signals)
				if len(b.st.SupervisePending) == 0 {
					b.st.SupervisePending = nil
				}
			}
			b.st.Queue = maps.Clone(previousQueue)
			b.st.Queue[to] = q
			if err := s.saveRelayLocked(); err != nil {
				// Restore the old queue and every outbox predecessor together. The caller's fallback must restore its
				// reservation instead of finalizing new signals that were never admitted (#5732).
				b.st.Queue = previousQueue
				b.st.SupervisePending = previousPending
				return false
			}
			return true
		}
	}
	return false
}

// digestEntryChecked asks the outbox to retry while delivery facts are unknown.
func (s *Service) digestEntryChecked(ctx context.Context, g superviseSignal, web string) (prompts.SuperviseEntry, bool, bool) {
	return s.digestEntryWithDeferral(ctx, g, web, true)
}

// acceptedDigestEntry builds a compact (<300B) conclusion pointer for a closed to-do.
func (s *Service) acceptedDigestEntry(ctx context.Context, g superviseSignal, _ string) (prompts.SuperviseEntry, bool) {
	if g.ReviewedTodo != "" {
		goal, ok := s.todoNow(g.Todo)
		piece, found := s.todoNow(g.ReviewedTodo)
		if !ok || !found || goal.DoneAt != nil || goal.Supervision != nil && goal.Supervision.WaitsOnPeople(goal) || s.seatOf(piece) != goal.ID || pieceChangeKey(piece) != g.Key {
			return prompts.SuperviseEntry{}, false
		}
		return prompts.SuperviseEntry{ID: goal.ID, Title: goal.Title, Kind: sigAccepted, Detail: piece.ID, SpecFromTodo: true}, true
	}
	t, ok := s.todoNow(g.Todo)
	if !ok || t.DoneAt == nil || t.Supervision == nil {
		return prompts.SuperviseEntry{}, false
	}
	f := s.completionFacts(ctx, t)
	in := digestfmt.AcceptedInput{ID: t.ID, Title: t.Title, By: f.By, Agent: f.Agent, PR: f.PR, PRState: f.PRState, Quiet: t.Quiet}
	if a, asked := s.askCopy(t.ID); t.Cancelled() || asked && a.Conclusion && a.Outcome == outcomeCannot {
		in.Outcome, in.Reason = "cannot", cmp.Or(a.Reason, t.DoneReason)
		if t.Cancelled() {
			in.Outcome = "cancelled"
		}
	} else if r := t.Supervision.LastReview(); r != nil && r.Verdict == reviewAccepted {
		in.Reason = cmp.Or(strings.TrimSpace(r.Note), rolledReason(t, rolledUp(t)), t.DoneReason, a.Reason)
	} else {
		in.Reason = cmp.Or(rolledReason(t, rolledUp(t)), t.DoneReason, a.Reason)
	}
	return digestfmt.AcceptedEntry(in), true
}

// todoReadyDigestEntry describes the candidate once all its prerequisites are complete, or one ended without a result.
func (s *Service) todoReadyDigestEntry(ctx context.Context, g superviseSignal) (prompts.SuperviseEntry, bool, bool) {
	t, ok := s.todoNow(g.Todo)
	if !ok || t.DoneAt != nil {
		return prompts.SuperviseEntry{}, false, false
	}
	after := s.afterOf(ctx, t)
	if after.key(t) != g.Key {
		return prompts.SuperviseEntry{}, false, false
	}
	var doneWhen []string
	if t.Supervision != nil {
		doneWhen = t.Supervision.DoneWhen
	}
	return prompts.SuperviseEntry{
		ID:       t.ID,
		Title:    t.Title,
		Kind:     sigTodoReady,
		DoneWhen: doneWhen,
		Link:     deeplink.Todo(t.ID),
		Quiet:    t.Quiet,
		TodoReady: &prompts.SuperviseTodoReady{
			PartOf:    t.PartOf,
			Notes:     clip(strings.TrimSpace(t.Notes), 2000),
			Satisfied: after.satisfied,
			Ended:     after.ended,
		},
	}, true, false
}

func (s *Service) digestEntryWithDeferral(ctx context.Context, g superviseSignal, web string, deferCheck bool) (prompts.SuperviseEntry, bool, bool) {
	if supervision.RetiredPRSignal(g.Kind, g.Key) {
		return prompts.SuperviseEntry{}, false, false
	}
	switch g.Kind {
	case sigTodoReady:
		return s.todoReadyDigestEntry(ctx, g)
	case sigParentCloseout:
		return s.parentCloseoutDigestEntry(ctx, g)
	case sigMainCloseout:
		t, ok := s.todoNow(g.Todo)
		if !ok || !t.AwaitingMain() {
			return prompts.SuperviseEntry{}, false, false
		}
		r := *t.Supervision.LastReview()
		if g.Key != s.mainCloseoutSignal(ctx, t, r).Key && g.Key != supervision.CloseoutSignal(t.ID, r).Key {
			return prompts.SuperviseEntry{}, false, false
		}
		e := supervision.CloseoutEntry(*t.Supervision.Control.Closeout, t.ID, t.Title, deeplink.Todo(t.ID), r, t.Supervision.CriterionEvidence, s.closeoutFresh(t, r))
		e.LastLink = g.ReplyLink
		return e, true, false
	case sigAccepted:
		e, ok := s.acceptedDigestEntry(ctx, g, web)
		return e, ok, false
	case sigDeliveryUpdate:
		e, ok := s.deliveryUpdateEntry(g)
		return e, ok, false
	}
	if !g.Deliverable() {
		return prompts.SuperviseEntry{}, false, false
	}
	if len(g.HandedOver) > 0 {
		e, ok := s.handedOverEntry(ctx, g)
		return e, ok, false
	}
	t, ok := s.todoNow(g.Todo)
	if !ok || t.ClosedForGood() || t.FailedStart() && g.FaultKind != "start_failed" || t.Supervision == nil && g.FaultKind != "start_failed" && g.FaultKind != "start_unknown" && g.FaultKind != supervision.FaultTaskStalled {
		return prompts.SuperviseEntry{}, false, false
	}
	v := t.Supervision
	if v == nil {
		v = &Supervision{}
	}
	if v.Control.Processed(supervision.EventIdentity(supervision.Signal(g))) || !g.currentEpoch(t) || g.Session != "" && !g.SupervisorUp && membership.Left(todoMembers(t), g.Session) ||
		supervision.Superseded(supervision.Signal(g), v.LastReview(), v.Parking() != nil) { // reviewed since: pruned before it wakes anyone
		return prompts.SuperviseEntry{}, false, false
	}
	selfDescribing := supervision.Signal(g).TaskQuestion()
	if selfDescribing {
		q, _ := openTodoEscalation(t)
		if q == nil || q.ReplyTo == "" || g.Key != todorecord.QuestionKey(t.ID, q.At) {
			return prompts.SuperviseEntry{}, false, false
		}
		g.Detail = q.Body
	}
	if supervision.HeldWhileStopped(supervision.Signal(g)) {
		if _, stopped := supervisionStopped(t, time.Now(), func() []proto.Session { return s.taskAgents(ctx, t) }); stopped {
			return prompts.SuperviseEntry{}, false, false
		}
	}
	e := prompts.SuperviseEntry{ID: t.ID, Title: t.Title, Kind: g.Kind, Detail: g.Detail, Link: deeplink.Todo(t.ID),
		Quiet: t.Quiet, Session: g.Session, Machine: g.Machine, OmitRule: selfDescribing}
	if t.Supervision != nil {
		e.Facts = digestfmt.Facts(v.SpecRev, managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria), criteria.ReadEvidence(v.CriterionEvidence, time.Now(), s.independentVerifier(t)))
	}
	if g.Kind == sigWorkerStopped {
		if supervision.StaleStop(t.ReviewState(), v.Parking(), v.Control.Covered, supervision.Signal(g)) {
			return prompts.SuperviseEntry{}, false, false
		}
		if g.Handoff {
			h := v.HandoffResult()
			if h == nil || h.ID != g.Key || !h.ToldAt.IsZero() {
				return prompts.SuperviseEntry{}, false, false
			}
			e.Detail = handoffResultDetail(h)
			return e, true, false
		}
	}
	if g.Kind == sigWorkerStopped || g.Kind == sigWorkerFault && g.FaultKind == "turn_error" {
		if current, err := s.workerSignalCurrent(ctx, t, g); !current {
			if err != nil && time.Since(g.At) < supervision.StallRecoverWithin {
				return prompts.SuperviseEntry{}, false, true
			}
			if err != nil && g.Kind == sigWorkerStopped && v.State == reviewPending && v.PendingSince != nil && !v.LookedSince(*v.PendingSince) {
				// Preserve the outbox event and binding, but report only the failed
				// verification. The worker's unverified result cannot speak for it.
				e.Kind, e.FaultKind, e.Detail = sigWorkerFault, supervision.FaultTaskStalled, DeviceSessionGet+": "+err.Error()
				return e, true, false
			}
			return prompts.SuperviseEntry{}, false, false
		}
	}
	switch g.Kind {
	case sigWorkerStopped:
		if t.Supervision != nil && s.stoppedToWait(ctx, t, g) {
			return prompts.SuperviseEntry{}, false, false
		}
		e.Last, e.LastWhole, e.LastLink, e.Said, e.Evidence, e.Detail = g.Detail, g.Whole, g.ReplyLink, g.ReportSaid, g.Evidence, g.Hint
		if g.EarlyReport {
			e.Report = "done"
		}
		e.Criteria = criterionReadings(v)
	case sigWorkerFault:
		switch g.FaultKind {
		case supervision.StallWorkerOffline, supervision.FaultTaskStalled:
			if current, retry := s.stallFaultCurrent(ctx, t, g); !current {
				return prompts.SuperviseEntry{}, false, retry
			}
		case "session_gone":
			if o, ok := s.orphanOf(t.ID); s.archiveCloseRequested(g.Machine, g.Session) || !g.SupervisorUp && (!ok || o.key != g.Key || !s.stillOrphaned(ctx, t)) {
				return prompts.SuperviseEntry{}, false, false
			}
			if g.WorkerSet != "" {
				if state := t.ReviewState(); state != "" && state != reviewRework {
					return prompts.SuperviseEntry{}, false, false
				}
				todoRead := s.todos.Read()
				group := completedWorkerSets(todoRead.Entries(), todoRead.Item)[t.ID]
				todoRead.Close()
				if group.key() != g.WorkerSet {
					return prompts.SuperviseEntry{}, false, false
				}
			}
		case "start_failed":
			if _, p, i, err := s.remedyOf(ctx, t.ID); err == nil {
				e.RetryWith = p.Tasks[i].RetryWith
			}
		}
		e.FaultKind, e.Channel = g.FaultKind, supervision.Signal(g).ChannelFault()
	case sigWorkerInput:
		if nativeWorkerQuestion(g) {
			cards := s.heldAsks(t.ID, g.To)
			for _, card := range cards {
				if card.ID == g.Key {
					e.Asks, e.Said, e.Evidence = []prompts.SuperviseAsk{card}, g.Detail, g.Evidence
					break
				}
			}
			if len(e.Asks) == 0 {
				return prompts.SuperviseEntry{}, false, false
			}
		} else {
			e.Detail, e.Said, e.Evidence, e.Report = "", g.Detail, g.Evidence, g.Report
			e.LeaderGone = g.Unreachable
		}
	case sigCheckDue:
		if v.NextCheckAt == nil || supervisionCheckKey(v, t) != g.Key {
			return prompts.SuperviseEntry{}, false, false
		}
		e.Detail = v.CheckNote
		if room := v.Parking().RoomWait(); room != nil {
			e.Detail = prompts.RenderRoomCheck(room.RoomID, room.RoomSeq, v.CheckNote)
		}
		if !deferCheck {
			break
		}
		agents := s.taskAgents(ctx, t)
		if s.deferCheckDueIfHealthy(ctx, t, agents, maxTime(time.Now(), g.At)) {
			return prompts.SuperviseEntry{}, false, false
		}
		look := v.Control.LastCheckLook()
		if look.At.IsZero() {
			break
		}
		current, ok := s.todoNow(t.ID)
		if !ok || current.Supervision == nil || current.Supervision.NextCheckAt == nil ||
			supervisionCheckKey(current.Supervision, current) != g.Key {
			return prompts.SuperviseEntry{}, false, false
		}
		agents = slices.DeleteFunc(agents, func(agent proto.Session) bool {
			worker, ok := checkWorker(current, agent.MachineID, agent.SessionID)
			prior, priorOK := checkWorker(t, agent.MachineID, agent.SessionID)
			return !ok || !priorOK || !worker.LinkedAt.Equal(prior.LinkedAt)
		})
		e.Look = renderCheckLook(current, agents)
	}
	e.Terminals = s.terminals.Supervision(web, t.ID, g.Machine, g.Session) // tty-exec terminals waiting for the user, never input
	return e, true, false
}

// stallFaultCurrent checks the named worker for a mid-run loss and the whole
// assignment for a watch signal. A missing row counts only on a complete list.
func (s *Service) stallFaultCurrent(ctx context.Context, t Todo, g superviseSignal) (current, retry bool) {
	reason := supervision.Signal(g).WorkerStallReason()
	if reason == "" {
		return true, false
	}
	if g.Session == "" && !g.At.IsZero() && s.taskStretch(t).After(g.At) {
		return false, false
	}
	lists := machineSessions{}
	agents := s.taskAgentsIn(ctx, t, lists)
	now := time.Now()
	for machine, on := range lists {
		if errors.Is(on.err, ErrNoDevice) {
			continue // the machine is gone, so its empty inventory is conclusive
		}
		if on.unlisted || on.err != nil {
			return false, true
		}
		if s.devs != nil {
			// During warm start and reconnect a computer can still show its previous inventory.
			shown, _ := s.devs.Shown(machine)
			connected := s.devs.ConnectedAt(machine)
			if now.Before(shown.Until) || !connected.Equal(s.fleetPreviousConn(machine)) ||
				connectedJustNow(connected, now) && now.Sub(g.At) < orphanReconnectWait {
				return false, true
			}
		}
	}
	if g.Session != "" {
		// A peer already assigned at the time of this loss worked alongside the worker.
		// Only a later assignment can have taken over from it.
		agents = slices.DeleteFunc(agents, func(c proto.Session) bool {
			return (c.MachineID != g.Machine || c.SessionID != g.Session) && t.HeldBy(c.MachineID, c.SessionID, g.At)
		})
	}
	gone := supersededAgents(t, agents)
	finished := finishedExits(t, agents)
	relevant := func(machine, session string) bool {
		_, done := finished[session]
		return !done && !gone[[2]string{machine, session}] && (g.Session == "" || g.Machine == machine && g.Session == session)
	}
	bound := 0
	for link := range s.activeTaskLinks(t) {
		if link.Supervisor || !relevant(link.Machine, link.Session) {
			continue
		}
		if !t.HeldBy(link.Machine, link.Session, g.At) {
			return false, false
		}
		bound++
	}
	agents = slices.DeleteFunc(agents, func(c proto.Session) bool { return !relevant(c.MachineID, c.SessionID) })
	live, lost := stallWorkerFacts(bound, 0, agents, now)
	if reason == supervision.StallWorkerOffline || reason == supervision.StallWorkerInterrupted {
		return lost == reason, false
	}
	return live == 0, false
}

// A transcript hint has one read deadline across a digest. Its I/O never
// shares the context that commits a deadline or a delivery receipt.
const checkTranscriptBudget = time.Second

func workerPositionKey(worker TodoAgent) string {
	return todorecord.SessionLivenessKey(proto.Session{MachineID: worker.MachineID, SessionID: worker.SessionID})
}

func checkWorker(t Todo, machine, session string) (TodoAgent, bool) {
	for _, worker := range t.Agents {
		if worker.MachineID == machine && worker.SessionID == session && worker.Active() && !isTodoSupervisorRow(t, worker) {
			return worker, true
		}
	}
	return TodoAgent{}, false
}

func (s *Service) cachedCheckWorkers(t Todo) []proto.Session {
	var agents []proto.Session
	for worker := range activeTaskLinks(t) {
		if worker.Supervisor {
			continue
		}
		if agent, ok := s.rawNodeSession(worker.Machine, worker.Session); ok {
			agent.MachineID = worker.Machine
			agents = append(agents, agent)
		}
	}
	return agents
}

func pendingLook(t Todo) *todorecord.CheckLook {
	if t.DoneAt == nil && t.Supervision != nil && t.Supervision.NextCheckAt != nil {
		return t.Supervision.Control.Look
	}
	return nil
}

// observeCheckLook samples established workers after the look is durable.
func (s *Service) observeCheckLook(parent context.Context, id string, at time.Time) {
	ctx, cancel := context.WithTimeout(parent, checkTranscriptBudget)
	defer cancel()
	t, _ := s.todoNow(id)
	if look := pendingLook(t); look == nil || !look.At.Equal(at) {
		return
	}
	counts := make(map[string]todorecord.WorkerCount)
	for _, worker := range t.Agents {
		if ctx.Err() != nil {
			break
		}
		if !worker.Active() || isTodoSupervisorRow(t, worker) || worker.LinkedAt.After(at) || !s.stillCheckWorker(id, worker) {
			continue
		}
		if count, ok := s.transcriptHistory.TranscriptCount(ctx, worker.MachineID, worker.SessionID); ok {
			counts[workerPositionKey(worker)] = todorecord.WorkerCount{Count: count, LinkedAt: worker.LinkedAt}
		}
	}
	s.saveCheckCounts(ctx, id, at, counts)
}

func (s *Service) saveCheckCounts(ctx context.Context, id string, at time.Time, counts map[string]todorecord.WorkerCount) {
	if len(counts) == 0 || ctx.Err() != nil {
		return
	}
	unlock := s.lockTodoLedger()
	defer unlock()
	t, _ := s.todoNow(id)
	look := pendingLook(t)
	if look == nil || !look.At.Equal(at) {
		return
	}
	v := t.Supervision.Clone()
	if v.Control.Look.Counts == nil {
		v.Control.Look.Counts = make(map[string]todorecord.WorkerCount)
	}
	changed := false
	for _, worker := range t.Agents {
		key := workerPositionKey(worker)
		count, known := counts[key]
		if known && worker.Active() && !isTodoSupervisorRow(t, worker) && worker.LinkedAt.Equal(count.LinkedAt) {
			v.Control.Look.Counts[key] = count
			changed = true
		}
	}
	if !changed {
		return
	}
	if err := s.persistSupervision(ctx, v.Row(id)); err != nil {
		s.logf("supervise: record transcript counts: %v", err)
		return
	}
	edit := s.todos.Edit()
	edit.Item(id).Supervision.Control.Look = v.Control.Look
	edit.Close()
}

func (s *Service) stillCheckWorker(id string, worker TodoAgent) bool {
	current, _ := s.todoNow(id)
	link, ok := checkWorker(current, worker.MachineID, worker.SessionID)
	return current.DoneAt == nil && ok && link.LinkedAt.Equal(worker.LinkedAt)
}

// addCheckCounts observes optional counts only while composing a fresh
// routine digest. Its rendered envelope is then independent of the sources.
func (s *Service) addCheckCounts(ctx context.Context, entries []prompts.SuperviseEntry, signals []superviseSignal) bool {
	if slices.ContainsFunc(signals, func(signal superviseSignal) bool { return signal.Kind != sigCheckDue }) {
		return true
	}
	read, cancel := context.WithTimeout(ctx, checkTranscriptBudget)
	defer cancel()
	type measurement struct {
		task     Todo
		lookAt   time.Time
		total    int
		complete bool
	}
	measured := make([]measurement, len(signals))
	for i, g := range signals {
		if entries[i].Look == nil || read.Err() != nil {
			continue
		}
		t, _ := s.todoNow(g.Todo)
		look := pendingLook(t)
		if look != nil && supervisionCheckKey(t.Supervision, t) == g.Key {
			total, complete := s.checkTranscriptCounts(read, t, *look)
			measured[i] = measurement{t, look.At, total, complete}
		}
	}
	for i, g := range signals {
		t, ok := s.todoNow(g.Todo)
		if !ok || t.DoneAt != nil || t.Supervision == nil || t.Supervision.NextCheckAt == nil ||
			supervisionCheckKey(t.Supervision, t) != g.Key {
			return false
		}
		entries[i].Look = renderCheckLook(t, s.cachedCheckWorkers(t))
		m := measured[i]
		if look := pendingLook(t); look != nil && look.At.Equal(m.lookAt) && sameCheckWorkers(m.task, t) {
			entries[i].Look.Entries, entries[i].Look.EntriesIncomplete = m.total, !m.complete
		}
	}
	return true
}

func renderCheckLook(t Todo, agents []proto.Session) *prompts.SuperviseLook {
	look := t.Supervision.Control.LastCheckLook()
	look.Samples = maps.Clone(look.Samples)
	for _, worker := range t.Agents {
		if worker.LinkedAt.After(look.At) {
			delete(look.Samples, workerPositionKey(worker))
		}
	}
	out := supervision.LookDelta(look, agents, t.Supervision.Criteria, time.Now())
	if out != nil {
		out.EntriesIncomplete = slices.ContainsFunc(t.Agents, func(worker TodoAgent) bool {
			return worker.Active() && !isTodoSupervisorRow(t, worker)
		})
	}
	return out
}

func (s *Service) checkTranscriptCounts(ctx context.Context, task Todo, look todorecord.CheckLook) (int, bool) {
	total, complete := 0, true
	for _, worker := range task.Agents {
		if !worker.Active() || isTodoSupervisorRow(task, worker) {
			continue
		}
		before, known := look.Counts[workerPositionKey(worker)]
		if !known || !worker.LinkedAt.Equal(before.LinkedAt) || ctx.Err() != nil || !s.stillCheckWorker(task.ID, worker) {
			complete = false
			continue
		}
		after, ok := s.transcriptHistory.TranscriptCount(ctx, worker.MachineID, worker.SessionID)
		if !ok || before.Count.History != after.History || after.Entries < before.Count.Entries {
			complete = false
			continue
		}
		total += after.Entries - before.Count.Entries
	}
	return total, complete
}

func sameCheckWorkers(before, after Todo) bool {
	for _, task := range []Todo{before, after} {
		for _, worker := range task.Agents {
			if !worker.Active() || isTodoSupervisorRow(task, worker) {
				continue
			}
			prior, was := checkWorker(before, worker.MachineID, worker.SessionID)
			next, remains := checkWorker(after, worker.MachineID, worker.SessionID)
			if !was || !remains || !prior.LinkedAt.Equal(next.LinkedAt) {
				return false
			}
		}
	}
	return true
}

// handedOverEntry says where each to-do stands now that a lost supervisor Agent gave back; nothing when no conversation
// supervises any of them any more.
func (s *Service) handedOverEntry(ctx context.Context, g superviseSignal) (prompts.SuperviseEntry, bool) {
	list := s.openTodos(ctx, func(t *Todo) bool {
		return slices.Contains(g.HandedOver, t.ID) && t.Supervision != nil && !s.isLeaderRef(t.Supervision.Supervisor)
	})
	t, ok := s.todoNow(g.Todo)
	if !ok || len(list) == 0 {
		return prompts.SuperviseEntry{}, false
	}
	return prompts.SuperviseEntry{ID: t.ID, Title: t.Title, Kind: g.Kind, FaultKind: g.FaultKind, Detail: g.Detail,
		Link: deeplink.Todo(t.ID), Quiet: t.Quiet, OmitRule: g.FaultKind == taskleader.FaultSupervisorStart, Standings: s.standings(ctx, list, false)}, true
}

func criterionReadings(v *Supervision) []prompts.SuperviseCriterion {
	return digestfmt.Readings(managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria))
}

// ---- the main conversation's pushes ----

// newQuietTurns makes the book of push holds (quietturn).
func (s *Service) newQuietTurns() *quietturn.Book {
	return quietturn.New(quietturn.Dependencies{Max: superviseHoldMax})
}

// promoteSupervision: a card, a notification or a question of conversation self reached the owner, so its held
// supervision turn is shown.
func (s *Service) promoteSupervision(self string) {
	if s.turns.Effect(self, "owner_visible") {
		s.publish(context.Background()) // a late effect turned an archived turn shown (quietturn)
	}
}

// holdPushes: a supervision message went into conversation id: its turn's normal finish is not pushed (the hub and the
// channels read it off the snapshot, SessionView.Supervising) until the user or anything else speaks there.
func (s *Service) holdPushes(ctx context.Context, id string, todos ...string) {
	s.turns.Hold(id, todos...)
	s.publish(ctx)
}

// holdPushesParam marks an assistant.send whose supervision turn holds the conversation's pushes (holdPushes).
// Any other send releases them (call); scheduled inputs carry their own persisted push mode.
const holdPushesParam = "hold_pushes"

// releasePushes: someone else speaks in conversation id: its turns are pushed as ever. Its open supervision batches
// stay open: the turn they started may still finish.
func (s *Service) releasePushes(ctx context.Context, id string) {
	if s.turns.Release(id) {
		s.publish(ctx)
	}
}

// supervising: conversation id's current turn was started by a supervision message.
func (s *Service) supervising(id string) bool { return s.turns.Held(id) }

func (s *Service) heldConversations() []string { return s.turns.HeldIDs() }

// setDigest binds one relay to the same delivery policy at admission, merge and recheck.
// A worker review waits for idle. An urgent question can still use negotiated input.
func (m *relayMsg) setDigest(main bool, list []superviseSignal) {
	m.Signals, m.Urgent, m.SentUp = encodeDigestSignals(list), anyDecision(list), sentUp(list)
	m.MainReview = main && slices.ContainsFunc(list, needsReview)
	m.MidTurn = main && !m.MainReview && slices.ContainsFunc(list, func(g superviseSignal) bool {
		return supervision.Signal(g).CanJoinTurn()
	})
}
