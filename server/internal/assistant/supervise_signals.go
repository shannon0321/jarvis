package assistant

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/channels"
	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// ---- signals ----

const (
	sigWorkerStopped = "worker_stopped"
	sigWorkerFault   = "worker_fault"
	sigWorkerInput   = "worker_input"
	sigCheckDue      = "check_due"

	// sigTodoReady: an open, unstarted dependent to-do has all of its after prerequisites satisfied, or one of them
	// was cancelled or deleted (todo_after_ready.go, #12606).
	sigTodoReady = "todo_ready"
	// sigParentCloseout requests a decision when all the pieces of an open parent have finished.
	sigParentCloseout = "parent_closeout"
	// sigAccepted announces a terminal result. sigMainCloseout requests a decision on an open task.
	sigAccepted     = "accepted"
	sigMainCloseout = supervision.MainCloseout
	sigMainReviewed = taskleader.KindMainReviewed

	// sigDeliveryUpdate: a pull or merge request an accepted to-do delivered changed (artifactwatch).
	sigDeliveryUpdate = "delivery_update"
)

var (
	// superviseGather is how long a first signal waits for others to go out with it.
	superviseGather = 15 * time.Second
	// superviseEvery and superviseUrgentEvery bound a recipient's routine cooldown (routineCooldown) and pace retries.
	superviseEvery       = 10 * time.Minute
	superviseUrgentEvery = 2 * time.Minute
	// superviseNeedsAfter is how long an agent waits for an answer before the supervisor hears of it (the user was
	// pushed; a quiet task's at once: the user was not).
	superviseNeedsAfter = 3 * time.Minute
	// superviseStallMin is the least time without progress that counts as stuck (or 1.5× what the task should take).
	superviseStallMin = 20 * time.Minute
	// superviseSilentMin is the least time with nothing new in an agent's transcript, in any state, that is told.
	superviseSilentMin = 2 * time.Hour
	// superviseTick is how often the tasks are looked at.
	superviseTick = 30 * time.Second
	// superviseHoldMax bounds how long the main conversation's turns stay unpushed after a supervision message went in.
	superviseHoldMax = 2 * time.Hour
)

type superviseSignal supervision.Signal

func (g superviseSignal) QueueID() string                                 { return g.id() }
func (g superviseSignal) SignalValue() supervision.Signal                 { return supervision.Signal(g) }
func (g superviseSignal) WithSignal(v supervision.Signal) superviseSignal { return superviseSignal(v) }

const (
	supervisionTriage = channels.Triage
	supervisionUser   = "user"
)

var supervisionSignals = channels.NewSignalRegistry()

func (g superviseSignal) currentEpoch(t Todo) bool {
	v := t.Supervision
	if v == nil {
		return true
	}
	var parked time.Time
	if park := v.Parking(); park != nil {
		parked = park.Until
	}
	if (t.Holds.Outside || len(v.Control.Pauses()) > 0) && (g.Kind == sigWorkerStopped || g.Kind == sigWorkerFault && !g.SupervisorUp && !supervision.LostFault(g.FaultKind)) {
		return false
	}
	return supervision.Signal(g).MatchesControl(v.Epoch(t), v.ControlPhaseFor(t), v.NextCheckAt, parked)
}

func (g superviseSignal) channelSignal() channels.Signal {
	info := channels.Signal{Kind: g.Kind, Todo: g.Todo, Key: g.Key, Report: g.Report, To: g.To,
		SupervisorUp: g.SupervisorUp, HasCards: len(g.Cards) > 0}
	return info
}

func (g superviseSignal) descriptor() channels.SignalDescriptor {
	d := supervisionSignals.Describe(g.channelSignal())
	if supervision.Signal(g).WorkerReview() {
		d.Immediate, d.Urgent = true, true
	}
	return d
}
func nativeWorkerQuestion(g superviseSignal) bool {
	return supervision.Signal(g).NativeWorkerQuestion()
}
func (g superviseSignal) level() string { return g.descriptor().Level }
func (g superviseSignal) urgent() bool  { return g.descriptor().Urgent }

// A newer signal replaces the previous signal for this task, kind and, when it names one, member.
func (g superviseSignal) id() string {
	id := membership.SignalID(g.taskID(), g.Kind, g.Session, g.Members)
	if g.Delivery != nil && g.Delivery.AwaitingApplication {
		return supervision.ReceiptSlot(id, g.Key)
	}
	return id
}

func (g superviseSignal) taskID() string {
	return g.descriptor().TaskKey(g.channelSignal())
}

// kindKeys are the ids of todo's signals of kinds, each kind's own and those a member's session adds to it (b.mu held).
func (b *superviseBook) kindKeys(todo string, kinds ...string) []string {
	keys := make([]string, 0, len(kinds))
	for _, k := range kinds {
		keys = append(keys, todo+"|"+k)
	}
	for id := range b.Pending {
		if slices.ContainsFunc(kinds, func(k string) bool { return membership.OfKind(id, todo, k) }) && !slices.Contains(keys, id) {
			keys = append(keys, id)
		}
	}
	return keys
}

// retireReviewedPending applies only receipts committed by this review. A queue slot may
// already hold a later occurrence, even when its kind and member are unchanged.
func (s *Service) retireReviewedPending(todo string, control supervision.Control, receipts []supervision.DeliveryReceipt) {
	if len(receipts) == 0 {
		return
	}
	reviewed := func(_ string, g superviseSignal) bool {
		if g.Todo != todo {
			return false
		}
		receipt, ok := control.ProcessedEvents[supervision.EventIdentity(g.SignalValue())]
		return ok && slices.Contains(receipts, receipt) && (g.Delivery == nil || g.Delivery.ID == "" || g.Delivery.ID == receipt.DeliveryID)
	}
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	maps.DeleteFunc(b.Pending, reviewed)
	s.forgetPendingWhere(reviewed)
}

// takePending takes to-do todo's signals of kinds out of those that have yet to be told.
func (s *Service) takePending(todo string, kinds ...string) (taken []superviseSignal) {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	keys := b.kindKeys(todo, kinds...)
	for _, key := range keys {
		if g, ok := b.Pending[key]; ok {
			taken = append(taken, g)
			delete(b.Pending, key)
		}
	}
	s.forgetSupervisePending(keys...)
	return taken
}

type superviseBook struct {
	supervision.Queue[superviseSignal]
	legacyReviews []string // to-dos loaded with a review state of an older build (settleLegacyReviews)
	workerFaults  map[string]string
	afterFunc     func(time.Duration, func())
	routingMu     sync.RWMutex // moves and card creation exclude routing/delivery; ordinary deliveries may run concurrently
	mu            sync.Mutex
	writeMu       sync.Mutex // one ledger write at a time (updateSupervision)
	digestMu      sync.Mutex // one whole digest, including todo and durable-pending restoration; teardown drains it
	dedupMu       sync.Mutex // serializes digest reservations and delivery
	seenRules     digestfmt.RuleMemory
	pointers      supervision.Pointers // the queued reports the main conversation's tool results named (tools.go)
	runs          supervision.RunBook

	lost      supervision.Debounce  // bound workers lost mid-run, told once per LostCooldown (workerLostIf)
	stalls    supervision.StallBook // the open tasks nothing moves, by the watch's last pass (stallWatch)
	toldTurns supervision.ToldTurns // the worker turn each open task's supervisor was last told of (consumeDueChecks)

	// wakes, by signal kind, are the wakes a sweep raises and that were told already (wakeBooks makes them).
	wakesOnce sync.Once
	wakes     map[string]*supervision.WakeBook

	asks map[string]string // todo → what its agent last asked (InteractionRaised)

	// autoOnce makes auto (Service.autoGate), the supervisors the hub attaches by itself (supervise_leader.go); autoNow is its clock in tests.
	autoOnce sync.Once
	auto     *autosupervise.Gate
	autoNow  func() time.Time

	// failSeen: tasks whose failed start a supervision message carried, when, and for which conversation
	// (start_remedy.go remedyTurnEnded)
	failSeen map[string]failSeen
}

func (b *superviseBook) init() {
	if b.asks == nil || b.Pending == nil {
		b.asks = map[string]string{}
	}
	b.Init()
	if b.failSeen == nil {
		b.failSeen = map[string]failSeen{}
	}
}

// restoreSupervisePending merges the durable outbox into the in-memory gather exactly once. A signal that arrived
// meanwhile wins; a failed read is retried by the digest timer rather than marking the outbox loaded. Already-told
// provisional starts are retracted before the snapshot: startup recovery reaches this path before any session list.
func (s *Service) restoreSupervisePending(ctx context.Context) {
	b := &s.supervise
	b.RestorePending(ctx, &b.mu, s.retractToldStartUnknowns, s.readSupervisePending,
		func() { s.retryDigestLocked(s.superviseTimings().urgent) },
		func() { s.scheduleDigestLocked(time.Now()) })
}

func (s *Service) readSupervisePending(ctx context.Context) (map[string]superviseSignal, bool) {
	r := &s.relays
	r.mu.Lock()
	defer r.mu.Unlock()
	if !s.relayLocked(ctx) {
		return nil, false
	}
	// A crash between an older queue write and its ACK could leave both. The exact queued stretch wins, even after
	// the shorter deduplication window has expired; it must not be restored for a second queue admission.
	var queued []superviseSignal
	for _, queue := range r.st.Queue {
		for _, msg := range queue {
			if msg.Tool != superviseTool {
				continue
			}
			if signals, structured := decodeDigestSignals(msg.Signals); structured {
				queued = append(queued, signals...)
			}
		}
	}
	before := len(r.st.SupervisePending)
	supervision.PruneRestoredPending(r.st.SupervisePending, queued)
	if len(r.st.SupervisePending) != before {
		if len(r.st.SupervisePending) == 0 {
			r.st.SupervisePending = nil
		}
		s.saveRelayLocked()
	}
	out := maps.Clone(r.st.SupervisePending)
	for id, g := range out {
		if g.Delivery != nil { // a restart is worth a try, whatever the last one's back-off
			waits := *g.Delivery
			waits.Next = time.Time{}
			g.Delivery, g.NotBefore = &waits, time.Time{}
			out[id] = g
		}
	}
	return out, true
}

// updateSupervisePending changes the durable outbox. Callers may hold supervise.mu: relay code never takes that lock
// while holding relays.mu. Keeping this per signal, rather than replacing it from pending, preserves in-flight digests.
// A failed write rolls the in-memory durable state back too; delivery checks the durable entry before it can ACK.
func (s *Service) updateSupervisePending(change func(map[string]superviseSignal)) {
	_ = s.saveSupervisePending(change)
}

func (s *Service) saveSupervisePending(change func(map[string]superviseSignal)) error {
	r := &s.relays
	r.mu.Lock()
	defer r.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return errors.New("the relay queue cannot be read")
	}
	previous := maps.Clone(r.st.SupervisePending)
	next := maps.Clone(previous)
	if next == nil {
		next = map[string]superviseSignal{}
	}
	change(next)
	if len(next) == 0 {
		next = nil
	}
	r.st.SupervisePending = next
	err := s.saveRelayLocked()
	if err != nil {
		r.st.SupervisePending = previous
	}
	return err
}

func ackSupervisePendingLocked(pending map[string]superviseSignal, list []superviseSignal) {
	supervision.AckQueuedPending(pending, list)
}

// ackSupervisePending removes exactly the stretches delivered or admitted to the persisted relay queue. A newer
// signal of the same kind with another Key is left for its own digest.
func (s *Service) ackSupervisePending(list []superviseSignal) {
	s.updateSupervisePending(func(pending map[string]superviseSignal) {
		ackSupervisePendingLocked(pending, list)
	})
}

const startUnknownDetail = "启动结果还没确认；待办会按 creation_id 补联，不要重复开 Agent" // i18n-ignore: legacy supervisor diagnostic

// legacyStartUnknownMessage identifies only an unambiguous legacy provisional-start notice. A mixed rendered digest
// has multiple task entries and cannot be withdrawn wholesale without risking a genuine later stop.
func legacyStartUnknownMessage(text, todoID string) bool {
	return strings.Contains(text, todoID) && strings.Contains(text, startUnknownDetail) && strings.Count(text, "任务「") <= 1 // i18n-ignore: legacy rendered entry marker
}

// legacyIdleMessage identifies only a one-entry pre-structured idle. A mixed legacy digest has no exact way to rebuild
// its other members, so it stays queued rather than risking an unrelated stop or a genuine later decision.
func legacyIdleMessage(text, todoID string) bool {
	return strings.Contains(text, todoID) && strings.Contains(text, "Agent 停下了，但没做完") && strings.Count(text, "任务「") <= 1 // i18n-ignore: legacy rendered idle and entry markers
}

// startUnknownArmed reports whether any durable or in-memory form still needs retraction. The read-only check keeps
// repeated sightings of an already-recognized done session from writing an empty acknowledgment on every sync.
func (s *Service) startUnknownArmed(g superviseSignal) bool {
	exact := func(candidate superviseSignal) bool {
		return candidate.Todo == g.Todo && candidate.Kind == g.Kind && candidate.Key == g.Key
	}
	pendingMatch := func(candidate superviseSignal) bool {
		return exact(candidate) || slices.Contains(candidate.PendingPredecessors, g.Key)
	}
	b := &s.supervise
	b.mu.Lock()
	armed := pendingMatch(b.Pending[g.id()])
	for _, queue := range b.Queued {
		for _, candidate := range queue {
			armed = armed || exact(candidate)
		}
	}
	b.mu.Unlock()
	if armed {
		return true
	}

	r := &s.relays
	r.mu.Lock()
	if !s.relayLocked(context.Background()) {
		r.mu.Unlock()
		return true // an unreadable store cannot prove that retraction is a no-op
	}
	armed = pendingMatch(r.st.SupervisePending[g.id()])
	for _, queue := range r.st.Queue {
		for _, msg := range queue {
			signals, structured := decodeDigestSignals(msg.Signals)
			if !structured {
				// A legacy text queue has no structured key: only its unambiguous provisional-start text is retractable.
				armed = armed || legacyStartUnknownMessage(msg.Text, g.Todo)
				continue
			}
			for _, candidate := range signals {
				armed = armed || exact(candidate)
			}
		}
	}
	r.mu.Unlock()
	if armed {
		return true
	}

	turns := &s.tasks.turns
	turns.mu.Lock()
	defer turns.mu.Unlock()
	if !s.turnsReadLocked(context.Background()) {
		return true // an unloaded or unreadable ledger cannot prove that retraction is a no-op
	}
	if entry, ok := turns.doc.Turns[g.Todo]; ok && entry.Signal != nil {
		sig := entry.Signal
		return provisionalStartKind(sig.Kind) && sig.Key == g.Key && sig.Told == nil
	}
	return false
}

// retractStartUnknown retires the provisional start result once its exact session has been linked. A newer unjudged
// stop on the same task has another key and remains pending; queued mixed digests keep and regather their other signals.
func (s *Service) retractStartUnknown(ctx context.Context, todoID string) bool {
	return s.retractStartUnknowns(ctx, []string{todoID})
}

// retractStartUnknowns serializes a whole confirmation batch with durable restoration and digest admission. Otherwise
// restoreSupervisePending can snapshot the old outbox before cleanup and insert that snapshot after it, or a digest can
// slip between two confirmed ids. pendingLoadMu precedes dedupMu, matching simulateSupervisionRestart.
func (s *Service) retractStartUnknowns(ctx context.Context, todoIDs []string) bool {
	b := &s.supervise
	b.PendingLoadMu.Lock()
	defer b.PendingLoadMu.Unlock()
	b.dedupMu.Lock()
	defer b.dedupMu.Unlock()
	for _, todoID := range todoIDs {
		if !s.retractStartUnknownLocked(ctx, todoID) {
			return false
		}
	}
	return true
}

func (s *Service) retractStartUnknownLocked(ctx context.Context, todoID string) bool {
	g := superviseSignal{Todo: todoID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "start-unknown@" + todoID}
	// sendDigest holds dedupMu through queueDigest. Confirmation therefore either precedes a new digest's snapshot or
	// waits for its queue admission and retracts that message too; a post-confirmation queue cannot slip between them.
	if !s.startUnknownArmed(g) {
		return true
	}
	// Persist the exact ledger receipt before discarding every other durable form. A read/write failure leaves the
	// outbox, queue and in-memory signal available for a later exact-session sync or watchTurn to retry.
	if !s.turnsToldDurably(ctx, []superviseSignal{g}) {
		return false
	}
	s.retractSuperviseSignalLocked(g)
	return true
}

// retractSuperviseSignalLocked removes exactly g from pending and queue-admitted supervision. The caller holds
// dedupMu, so no new digest can be admitted between the key scan and the queue write.
func (s *Service) retractSuperviseSignalLocked(g superviseSignal) {
	b := &s.supervise
	b.Retract(&b.mu, g, func(update supervision.QueueReplay[superviseSignal]) {
		r := &s.relays
		r.mu.Lock()
		var conversations []string
		if s.relayLocked(context.Background()) {
			for to := range r.st.Queue {
				conversations = append(conversations, to)
			}
		}
		r.mu.Unlock()
		if len(conversations) == 0 {
			s.updateSupervisePending(func(pending map[string]superviseSignal) { update(pending, nil, nil) })
		}
		for _, to := range conversations {
			_, _ = s.dropQueuedSupervisionSignalAtomic(to, g, update)
		}
	}, func() { s.scheduleDigestLocked(time.Now()) })
}

// retractWorkerStops withdraws the exact, unconsumed stop of a worker that started another turn.
func (s *Service) retractWorkerStops(todo, machine, session string, started time.Time) {
	b := &s.supervise
	b.PendingLoadMu.Lock()
	defer b.PendingLoadMu.Unlock()
	b.dedupMu.Lock()
	defer b.dedupMu.Unlock()
	stops := map[string]superviseSignal{}
	remember := func(g superviseSignal) {
		if g.Todo == todo && g.Kind == sigWorkerStopped && g.Session == session &&
			s.sameMachine(g.Machine, machine) && !g.At.After(started) {
			stops[g.Key] = g
		}
	}
	b.mu.Lock()
	for _, g := range b.Pending {
		remember(g)
	}
	b.mu.Unlock()
	r := &s.relays
	r.mu.Lock()
	if s.relayLocked(context.Background()) {
		for _, g := range r.st.SupervisePending {
			remember(g)
		}
		for _, queue := range r.st.Queue {
			for _, msg := range queue {
				signals, _ := decodeDigestSignals(msg.Signals)
				for _, g := range signals {
					remember(g)
				}
			}
		}
	}
	r.mu.Unlock()
	for _, g := range stops {
		s.retractSuperviseSignalLocked(g)
	}
}

// toldStartUnknownIDs returns provisional starts whose confirmation receipt survived the old process. The caller
// decides whether to reconcile only these durable receipts or add current exact creation ids too. Before the ledger's
// first ordinary read, inspect its stored document without loading the book: loading also restores quiet-turn marks
// and publishes their rows, while this recovery scan must not change that lazy projection's ordering.
func (s *Service) toldStartUnknownIDs(ctx context.Context) ([]string, bool) {
	turns := &s.tasks.turns
	turns.mu.Lock()
	defer turns.mu.Unlock()
	doc := turns.doc
	if !turns.loaded {
		st := s.store()
		if st == nil {
			return nil, true
		}
		found, err := st.Setting(ctx, taskTurnsKey, &doc)
		if err != nil {
			s.logf("task turns: %v", err)
			return nil, false
		}
		if !found {
			return nil, true
		}
	}
	var ids []string
	for id, entry := range doc.Turns {
		if sig := entry.Signal; sig != nil && provisionalStartKind(sig.Kind) && sig.Key == "start-unknown@"+id && sig.Told != nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, true
}

// retractToldStartUnknowns runs before restoreSupervisePending takes its snapshot. Taking the same
// pendingLoadMu → dedupMu order as every other retraction keeps a concurrent restore or digest from reinserting it.
func (s *Service) retractToldStartUnknowns(ctx context.Context) bool {
	ids, ok := s.toldStartUnknownIDs(ctx)
	return ok && s.retractStartUnknowns(ctx, ids)
}

// retractConfirmedStartUnknowns reconciles every start whose exact outcome is already known before a session-list
// drain or digest can deliver an old signal. A persisted told receipt is confirmation even when the task Agent is
// listed by another computer or no relay message is queued; a non-offline creation id also confirms before the
// asynchronous auto-link write. False holds the drain so an unreadable relay or ledger cannot get a second chance to
// deliver the stale start result before retraction.
func (s *Service) retractConfirmedStartUnknowns(ctx context.Context, sessions []proto.Session) bool {
	r := &s.relays
	r.mu.Lock()
	loaded := s.relayLocked(context.Background())
	r.mu.Unlock()
	if !loaded {
		return false // drainRelays must not get a second, successful read before retraction.
	}
	ids, ok := s.toldStartUnknownIDs(ctx)
	if !ok {
		return false
	}
	confirmed := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		confirmed[id] = struct{}{}
	}
	for _, session := range sessions {
		if session.Status == proto.StatusOffline {
			continue
		}
		if id := session.CreationID(); id != "" {
			confirmed[id] = struct{}{}
		}
	}
	ids = ids[:0]
	for id := range confirmed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return s.retractStartUnknowns(ctx, ids)
}

// replaceSupervisePending atomically turns an undelivered leader signal into the escalation that replaces it.
func (s *Service) replaceSupervisePending(old, next superviseSignal) {
	s.updateSupervisePending(func(pending map[string]superviseSignal) {
		if cur, ok := pending[old.id()]; ok && cur.Key == old.Key {
			delete(pending, old.id())
			pending[next.id()] = next
		}
	})
}

// forgetSupervisePending removes signals answered or silenced elsewhere, whether or not they were restored in memory.
// A working/review sweep calls this even when the outbox has no matching entry; do not turn those no-ops into writes.
func (s *Service) forgetSupervisePending(keys ...string) {
	s.forgetPendingWhere(func(key string, _ superviseSignal) bool { return slices.Contains(keys, key) })
}

func (s *Service) forgetPendingWhere(drop func(string, superviseSignal) bool) {
	r := &s.relays
	r.mu.Lock()
	defer r.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return
	}
	before := len(r.st.SupervisePending)
	maps.DeleteFunc(r.st.SupervisePending, drop)
	if len(r.st.SupervisePending) == before {
		return
	}
	if len(r.st.SupervisePending) == 0 {
		r.st.SupervisePending = nil
	}
	s.saveRelayLocked()
}

// superviseTimings are how supervision messages gather and space out (Service.superviseTimes; a zero field: the
// package's superviseGather, superviseEvery or superviseUrgentEvery).
type superviseTimings struct {
	gather, every, urgent time.Duration
	// completion: how long a completion report gathers (zero: the gather this Service set, else
	// supervision.CompletionGather), never longer than gather.
	completion time.Duration
	// cooldown: how long routine signals for a conversation wait after a supervision message went to it (zero:
	// routineCooldown's default).
	cooldown time.Duration
	// hub: how long a review waits for the hub's own run of the to-do's typed checks (zero: a minute).
	hub time.Duration
}

// superviseTimings are s's own timings, the package's for each one it does not set. Tests set them on their Service,
// so that a digest timer left over from one test never reads what another test's cleanup writes.
func (s *Service) superviseTimings() superviseTimings {
	p := s.superviseTimes
	return superviseTimings{
		gather: supervision.FillDuration(p.gather, superviseGather), every: supervision.FillDuration(p.every, superviseEvery),
		urgent: supervision.FillDuration(p.urgent, superviseUrgentEvery), cooldown: p.cooldown, hub: supervision.FillDuration(p.hub, time.Minute),
		completion: supervision.FillDuration(p.completion, supervision.FillDuration(p.gather, supervision.CompletionGather)),
	}
}

// signal records g for the supervisor, unless the same stretch of state was told already, and sees that the message
// goes out when it is due.
func (s *Service) signal(g superviseSignal) {
	info := hookwire.SessionContext{MachineID: g.Machine, SessionID: g.Session, TodoID: g.Todo}
	updated, result := s.hooks(context.Background()).Signal(context.Background(), info, g.Kind, g.Detail, g.Evidence)
	if result.Action == hookwire.Suppress {
		return
	}
	if g.Kind == sigWorkerStopped { // the Agent's whole reply takes the place of its first words, not of an extension's
		g.Whole, g.Hint = g.Whole || updated.Text != g.Detail, textfmt.OneLine(hookwire.WithContext("", result.InjectContext))
		result.InjectContext = nil
	}
	g.Detail, g.Evidence = hookwire.WithContext(updated.Text, result.InjectContext), updated.Evidence
	channels.PublishSignal(g.channelSignal(), g, func(e channels.SignalEnvelope[superviseSignal]) {
		s.signalReplacing(nil, e.Body())
	})
}

// signalReplacing records g and, when old is still pending, atomically replaces that older stretch in the outbox.
func (s *Service) signalReplacing(old *superviseSignal, g superviseSignal) {
	if g.Todo != "" {
		if t, ok := s.todoNow(g.Todo); ok && s.reporterStopped(context.Background(), t.Origin) {
			return // /stop silences the reporting task's notices on every route until the user speaks again (#3308)
		}
	}
	if !g.Deliverable() {
		return
	}
	if g.At.IsZero() {
		g.At = time.Now()
	}
	s.restoreSupervisePending(context.Background())
	if provisionalStartSignal(g) && s.turnSignalled(g) {
		return
	}
	s.queueSignalReplacing(old, g)
}

// queueSignal persists a mandatory decision without applying optional notice suppression.
func (s *Service) queueSignal(g superviseSignal) error {
	return s.queueSignalReplacing(nil, g)
}

// queueSignalReplacing also removes the older stretch it supersedes from the durable outbox.
func (s *Service) queueSignalReplacing(old *superviseSignal, g superviseSignal) error {
	if !g.Deliverable() {
		return nil
	}
	// An unstamped stop observed during a wait must not escape as a
	// fresh notification when the queued digest runs after resumption.
	if g.Epoch != 0 || g.Kind == sigWorkerStopped {
		if t, ok := s.todoNow(g.Todo); (!ok && g.Epoch != 0) || (ok && !g.currentEpoch(t)) {
			return nil
		}
	}
	if !nativeWorkerQuestion(g) {
		g = s.currentSupervisorSignal(g)
	}
	if g.Session != "" && membership.SessionBound(g.Kind) {
		if t, ok := s.todoNow(g.Todo); ok && len(todoWorkingMembers(t)) > 1 {
			g.Members = true
		}
	}
	if g.At.IsZero() {
		g.At = time.Now()
	}
	g.EventID = supervision.EventIdentity(supervision.Signal(g))
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	var closed bool
	if g.FaultKind == "start_failed" {
		t, _ := s.todoNow(g.Todo)
		closed = t.ClosedForGood()
	}
	var err error
	if b.AdmitLocked(old, g, closed, func(change func(map[string]superviseSignal)) {
		err = s.saveSupervisePending(change)
	}) {
		s.scheduleDigestLocked(time.Now())
	}
	return err
}
func (s *Service) clearSent(list []superviseSignal) {
	b := &s.supervise
	b.mu.Lock()
	b.ClearSentLocked(list)
	b.mu.Unlock()
}

// scheduleDigestLocked sets the timer for when the pending signals are due; s.supervise.mu is held.
func (s *Service) scheduleDigestLocked(now time.Time) {
	if s.runCtx().Err() == nil {
		batch := time.Duration(supervisionBatchMinutesOf(s.settings(context.Background()))) * time.Minute
		s.supervise.ScheduleLocked(now, queueTiming(s.superviseTimings(), batch), s.wakeSupervision)
	}
}

// retryDigestLocked tries the digest again in d, unless one is due sooner (b.mu held).
func (s *Service) retryDigestLocked(d time.Duration) {
	if s.runCtx().Err() == nil {
		s.supervise.RetryLocked(time.Now(), d, s.wakeSupervision)
	}
}

func (s *Service) wakeSupervision() { s.runDigest(nil, true) }

// watchSignals returns due check_due signals for open supervised task t at now.
func watchSignals(t Todo, _ []proto.Session, now time.Time, _ ...struct{}) []superviseSignal {
	if v := t.Supervision; t.DoneAt == nil && v != nil && v.NextCheckAt != nil && !v.NextCheckAt.After(now) {
		g := superviseSignal{Todo: t.ID, Kind: sigCheckDue, Key: supervisionCheckKey(v, t), At: now, Detail: v.CheckNote,
			Epoch: v.Epoch(t)}
		if g.currentEpoch(t) {
			return []superviseSignal{g}
		}
	}
	return nil
}

func signalTodoKind(g superviseSignal) (string, string) { return g.Todo, g.Kind }

func (s *Service) deferCheckDueIfHealthy(ctx context.Context, t Todo, agents []proto.Session, now time.Time) bool {
	v := t.Supervision
	if v == nil || !supervision.CheckDueEligible(t.DoneAt != nil, t.Cancelled(), v.NextCheckAt, t.ReviewState(), v.Parking(), parkDate, now) {
		return false
	}
	expected := supervision.CountActive(t.Agents, func(a TodoAgent) bool {
		return a.Active() && !isTodoSupervisorRow(t, a) && !isTodoHelperRow(t, a, s.canonical)
	})
	_, orphaned := s.orphanOf(t.ID)
	s.supervise.mu.Lock()
	// The last fault suppresses duplicate alerts. Only outstanding signals and current worker facts block deferral.
	pendingUrgent := supervision.HasPendingUrgent(s.supervise.InFlight, signalTodoKind, t.ID) || supervision.HasPendingUrgent(s.supervise.Pending, signalTodoKind, t.ID)
	s.supervise.mu.Unlock()
	if orphaned || pendingUrgent || v.WaitsOnPeople(t) || t.Holds.Outside {
		return false
	}
	due := *v.NextCheckAt
	decision := supervision.EvaluateLiveness(supervision.LivenessInput{
		Now: now, CheckArmedAt: v.UpdatedAt, ExpectMinutes: v.ExpectMinutes, NextCheckAt: due,
		ExpectedAgents: expected, Sessions: agents, Previous: v.Control.Liveness, AwaitingPrerequisites: expected == 0 && s.awaitingPrerequisites(ctx, t), Parked: v.Parking() != nil,
	})
	if !decision.Defer {
		return false
	}
	_, changed, err := s.updateSupervisionGuardedAt(ctx, t.ID, now, func(current Todo) bool {
		return current.DoneAt == nil && current.Supervision != nil && current.Supervision.NextCheckAt != nil &&
			supervisionCheckKey(current.Supervision, current) == supervisionCheckKey(v, t) &&
			sameCheckWorkers(t, current)
	}, func(cur *Supervision) bool {
		return supervision.ApplyDefer(&cur.NextCheckAt, &cur.Control.Liveness, cur.Parking(), parkDate, due, decision)
	})
	if err != nil {
		s.logf("supervise: task %s: defer check_due: %v", t.ID, err)
	} else if changed {
		s.logf("supervise: task %s: %s, deferred check_due to %s (defer #%d)", t.ID, decision.Reason, decision.NextCheckAt.Format(time.RFC3339), decision.Defers())
	}
	return err == nil && changed
}

func supervisionCheckKey(v *Supervision, t Todo) string {
	return supervision.CheckKeyEpoch(*v.NextCheckAt, v.Epoch(t))
}

func reviewKey(v *Supervision) string {
	return "review@" + v.UpdatedAt.UTC().Format(time.RFC3339Nano)
}

// superviseLoop looks at the supervised tasks every superviseTick, and lets the supervision messages go out.
func (s *Service) superviseLoop(ctx context.Context) {
	t := time.NewTicker(superviseTick)
	defer t.Stop()
	s.turnOf(ctx, "") // the turns' ledger is kept from the manager's start, not from its first tick (task_turns.go)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !s.taskStarting.BeginPass() {
			continue
		}
		s.rehomeLeaderlessWorkers(ctx) // a worker whose leader's task closed is rehomed even with no signal of its own
		s.reseat(ctx, "", "")          // every open to-do is supervised by whom it is to be (supervise_leader.go)
		s.handOverFormerMainTasks(ctx) // what a replaced main conversation still holds goes to the main one (main_handover.go)
		s.superviseWatch(ctx, time.Now())
		s.drainHeldRelays(ctx, time.Now()) // nothing held for the owner is left behind (relay_presence.go)
		s.taskStarting.Finish()
	}
}

// superviseWatch records what the supervised tasks' agents show now (watchSignals), hands a review a side
// conversation left waiting to the main conversation's follow-up (handOverUnreviewed), and lets go of a hold on the
// main conversation's pushes that outlived superviseHoldMax.
func (s *Service) superviseWatch(ctx context.Context, now time.Time) {
	s.handOverUnreviewed(ctx, now)
	s.pruneTurns(ctx)
	s.pruneWakes(ctx)
	s.sweepTodoAfterReady(ctx)
	closing := s.sweepParentCloseout(ctx)
	tasks := s.todosWhere(ctx, "*", func(t *Todo) bool { return t.InPlay() })
	s.backfillBriefs(ctx, tasks)
	lists, settle := machineSessions{}, sync.OnceValue(func() time.Duration { return s.settleDelay(ctx) })
	asked := s.decisions.AskedAt(ctx, now.Add(-supervision.StallGrace))
	history := s.planHistoryOnce()
	reviews := sync.OnceValue(func() *reviewDeliveries { return s.reviewDeliveries(ctx) })
	roomNews := s.roomNews(ctx, tasks, now)
	for _, t := range tasks {
		if t.Supervision == nil {
			s.stallWatch(ctx, t, s.taskAgentsIn(ctx, t, lists), lists, now, settle, asked[t.ID], closing[t.ID]) // an unsupervised task's lost worker too
			continue
		}
		if t.AwaitingMain() {
			s.queueSignal(s.mainCloseoutSignal(ctx, t, *t.Supervision.LastReview()))
		}
		s.remedyWatch(ctx, t, now, history)
		t = s.wakePark(ctx, s.checkTaskHandoff(ctx, t, now), now, roomNews)
		if h := t.Supervision.HandoffResult(); h != nil && h.ToldAt.IsZero() {
			s.signal(handoffResultSignal(t.ID, h))
		}
		agents := s.taskAgentsIn(ctx, t, lists) // on every tick: a quiescent phase must not hide a lost worker (stallWatch)
		if !supervision.Quiescent(t.Supervision.ControlPhaseFor(t)) {
			if g, ok := s.orphanSignal(t); ok {
				s.signal(g)
			}
			s.reviewFinishedWorkers(ctx, t, agents, lists, now, reviews)
			s.watchTurn(ctx, t, agents)
		}
		s.stallWatch(ctx, t, agents, lists, now, settle, asked[t.ID], closing[t.ID])
		_, stopped := supervisionStopped(t, now, func() []proto.Session { return agents })
		if !stopped && !s.deferCheckDueIfHealthy(ctx, t, agents, now) {
			for _, g := range watchSignals(t, agents, now) {
				s.signal(g)
			}
		}
	}
	open := func(id string) bool { t, ok := s.todoNow(id); return ok && t.InPlay() }
	s.supervise.stalls.Keep(open)
	s.countNextMoves(ctx, now, lists)
	s.supervise.toldTurns.Keep(open)
	if s.turns.Expire() {
		s.publish(ctx)
	}
}

// reviewBusy requires a run or a signal. An unanswered review is work owed.
func (s *Service) reviewBusy(t Todo) bool {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	return t.Supervision != nil && t.Supervision.RunStartedAt != nil || supervision.HasPendingReview(b.InFlight, signalTodoKind, t.ID) || supervision.HasPendingReview(b.Pending, signalTodoKind, t.ID)
}

func (s *Service) seatBusy(ctx context.Context, lists machineSessions, machine, id string) bool {
	on := s.listIn(ctx, lists, machine)
	for _, c := range on.list {
		if c.SessionID == id {
			return c.Status != proto.StatusIdle || c.Archived || len(c.Queued) > 0 || s.relayBusy(machine, c) || s.queuedFor(id) > 0
		}
	}
	return true // no observation of an idle seat
}

// countNextMoves uses the same projection as the web. The first release
// counts reminders without admitting them to the outbox.
func (s *Service) countNextMoves(ctx context.Context, now time.Time, lists machineSessions) {
	read := s.todos.Read()
	open := map[string]bool{}
	for id, t := range read.Entries() {
		if t.DoneAt == nil {
			open[id] = true
		}
	}
	ids := read.Around(open)
	read.Close()
	if len(ids) == 0 {
		s.supervise.stalls.Reminders(now, nil, nil)
		return
	}
	rows, err := s.listedTodosOf(ctx, false, ids)
	if err != nil {
		s.logf("supervise: read next moves: %v", err)
		return
	}
	s.viewed(ctx, rows, now)
	parents := map[string]string{}
	for i := range rows {
		parents[rows[i].ID] = requestIDOf(&rows[i].Todo)
	}
	moves := make([]supervision.NextMove, 0, len(open))
	cfg := s.settings(ctx)
	busy := map[string]bool{assistantwire.TodoNextActorMain: s.seatBusy(ctx, lists, cfg.mainRouteMachine(), cfg.Main)}
	seats := map[string]string{}
	for i := range rows {
		t := &rows[i]
		v := t.View
		if v.NextActor == "" || v.Wait != nil && v.Wait.Until.After(now) {
			continue
		}
		path := pieces.Lineage(t.ID, func(id string) string { return parents[id] })
		m := supervision.NextMove{Todo: t.ID, Goal: path[len(path)-1], Actor: v.NextActor, Since: v.Since}
		if t.UpdatedAt.After(m.Since) {
			m.Since = t.UpdatedAt
		}
		if sv := t.Supervision; sv != nil && sv.SpecUpdatedAt != nil && sv.SpecUpdatedAt.After(m.Since) {
			m.Since = *sv.SpecUpdatedAt
		}
		if v.NextActor == assistantwire.TodoNextActorSupervisor {
			m.Supervisor = supervisorOf(t.Todo)
		}
		if c := v.SupervisingConversation; v.NextActor == assistantwire.TodoNextActorMain && c != nil && !c.IsMain {
			m.Supervisor = c.ConversationID
		}
		moves = append(moves, m)
		seat := m.Seat()
		if seat == "" || seat == assistantwire.TodoNextActorOwner {
			continue
		}
		seats[t.ID] = seat
		if _, seen := busy[seat]; !seen {
			machine, id, agent := parseLeaderRef(seat)
			if !agent {
				machine, id = s.conversationMachine(ctx, seat, ""), seat
			}
			busy[seat] = s.seatBusy(ctx, lists, machine, id)
		}
		if t.Supervision != nil && t.Supervision.RunStartedAt != nil {
			busy[seat] = true
		}
	}
	// A handoff may address a seat directly or name a task in its care.
	b := &s.supervise
	b.mu.Lock()
	for _, queue := range []map[string]superviseSignal{b.Pending, b.InFlight} {
		for _, g := range queue {
			busy[seats[g.Todo]] = true
			if g.To == cfg.Main && g.To != "" {
				busy[assistantwire.TodoNextActorMain] = true
			} else {
				busy[g.To] = true
			}
		}
	}
	b.mu.Unlock()
	for _, r := range s.supervise.stalls.Reminders(now, moves, busy) {
		s.logf("supervise: would remind seat=%s todos=%s level=%d", r.Seat, strings.Join(r.Todos, ","), r.Level)
	}
}

// supervisorSessions are the sessions that supervise t: their own turns are no progress to its circuit breaker.
func supervisorSessions(t Todo) []string {
	var out []string
	if v := t.Supervision; v != nil {
		out = append(out, v.Supervisor)
		if _, session, ok := parseLeaderRef(v.Supervisor); ok {
			out = append(out, session)
		}
	}
	if lead, ok := todoSupervisorAgent(t); ok {
		out = append(out, lead.SessionID)
	}
	return out
}

// supervisionStopped reads task t's circuit breaker (supervision.Breaker): since when nothing wakes for it on its own.
// workers lists its Agents' sessions, asked only once its runs reach the cap.
func supervisionStopped(t Todo, now time.Time, workers func() []proto.Session) (time.Time, bool) {
	v := t.Supervision
	if v == nil {
		return time.Time{}, false
	}
	moments := []time.Time{v.Control.Covered.At}
	for _, at := range []*time.Time{t.ReopenedAt, v.SpecUpdatedAt} {
		if at != nil {
			moments = append(moments, *at)
		}
	}
	if review := v.LastReview(); review != nil {
		moments = append(moments, review.At)
	}
	if e := v.Escalation; e != nil {
		moments = append(moments, e.At)
	}
	for _, a := range t.Agents {
		moments = append(moments, a.LinkedAt)
	}
	return supervision.Breaker{Runs: v.Runs, Progress: moments, Supervisors: supervisorSessions(t), Workers: workers, Now: now}.Stopped()
}

// A failed read cannot establish absence. A machine that no longer exists is conclusive.
func (on machineList) incomplete() bool {
	return on.unlisted || on.err != nil && !errors.Is(on.err, ErrNoDevice)
}

// stallWatch holds open task t to the zero-silent-stall invariant on every tick, whatever its control phase
// (supervision.Stalled): its supervisor is woken at once, past its check; Main hears when the supervisor is gone,
// changes nothing twice, or does not recover lost workers within five minutes (supervision.StallBook).
// asked covers a pending or recently answered owner question. closing comes from this sweep's closeout verdict.
func (s *Service) stallWatch(ctx context.Context, t Todo, agents []proto.Session, lists machineSessions, now time.Time, settle func() time.Duration, asked, closing bool) {
	v, bound := t.Supervision, func(a TodoAgent) bool {
		return a.Active() && !isTodoSupervisorRow(t, a) && !isTodoHelperRow(t, a, s.canonical)
	}
	bare := v == nil && len(t.Agents) == 0
	if t.DoneAt != nil || t.Cancelled() || bare && t.PlanID == "" {
		return // nobody was given a personal to-do
	}
	pending := supervision.CountActive(t.Agents, func(a TodoAgent) bool { // linked a moment ago: its computer may not list it yet
		return bound(a) && !supervision.UnlistedSettled(a.LinkedAt, now) && !slices.ContainsFunc(agents, func(c proto.Session) bool { return c.SessionID == a.SessionID })
	})
	f := supervision.StallFacts{Now: now, Supervised: v != nil, SupervisorLive: true, LastActive: supervision.LastActive(agents, now), Settle: settle(),
		Unstarted: bare && !s.requestStartQueued(ctx, t)}
	supervisor := ""
	if lead, seated := todoSupervisorAgent(t); seated {
		f.Supervised = true
		supervisor = leaderRef(lead.MachineID, lead.SessionID)
	}
	waiting, undelivered := s.waitsForSupervisor(t.ID)
	if undelivered {
		f.Undelivered, supervisor = waiting.Delivery.Since, waiting.Delivery.To
	}
	finished := finishedExits(t, agents) // no loss: their done reports are reviewed
	activeAgents := slices.DeleteFunc(slices.Clone(agents), func(c proto.Session) bool {
		_, done := finished[c.SessionID]
		return done
	})
	f.Live, f.Lost = stallWorkerFacts(supervision.CountActive(t.Agents, func(a TodoAgent) bool {
		_, done := finished[a.SessionID]
		return bound(a) && !done
	}), pending, activeAgents, now)
	_, gone := s.orphanOf(t.ID) // its computer has been away for longer than it is waited for: nothing is left unknown
	// A computer that connected a moment ago lists its Agents once it has found them. Waited for once per loss, not once
	// per connection: a worker that is gone for good is told on a computer that keeps reconnecting too, and once.
	finding := s.supervise.stalls.LostFor(t.ID, f.Lost != "", now) < orphanReconnectWait && f.Lost != "" && s.devs != nil
	f.Unlisted = !gone && slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
		return bound(a) && (s.listIn(ctx, lists, a.MachineID).incomplete() || finding && connectedJustNow(s.devs.ConnectedAt(a.MachineID), now))
	})
	hasParts := !slices.ContainsFunc(t.Agents, bound) && (closing || s.hasOpenParts(t.ID))
	f.ExternalWait, f.Asked = hasParts, asked
	if v != nil {
		park := v.Parking()
		f.OwnerWait = v.WaitsOnPeople(t)
		f.ExternalWait = hasParts || park != nil && park.WaitingOn != parkDate || t.Holds.Outside || s.awaitingPrerequisites(ctx, t) ||
			f.Live == 0 && s.requestStartQueued(ctx, t) // a date-only park is held to its check like any other
		if f.NextCheckAt, f.NoEffect = v.NextCheckAt, supervision.TrailingNoEffect(v.Runs); !hasParts && park != nil && park.WaitingOn != parkDate {
			f.WaitUntil = park.Until
		}
		f.ReviewOwed = v.State == reviewPending || t.AwaitingMain()
		f.Busy = s.reviewBusy(t)
		f.StoppedAt, _ = supervisionStopped(t, now, func() []proto.Session { return agents })
		supervisor = cmp.Or(supervisor, v.Supervisor)
	}
	if supervisor != "" {
		machine, session, agent := parseLeaderRef(supervisor)
		if !agent {
			machine, session = s.conversationMachine(ctx, supervisor, ""), supervisor
		}
		on := s.listIn(ctx, lists, machine)
		f.SupervisorSession = session
		row := supervision.SupervisorSession(on.list, session)
		f.SupervisorWorks = row != nil && supervision.LiveSession(*row)
		if agent { // wherever its own row is
			f.SupervisorUnlisted = on.incomplete()
			f.SupervisorLive = row != nil
			f.Busy = f.Busy || f.SupervisorWorks
		}
	}
	was, shown := s.supervise.stalls.Of(t.ID)
	st, act := s.supervise.stalls.Observe(t.ID, f)
	if is, show := s.supervise.stalls.Of(t.ID); show != shown || show && (is.Reason != was.Reason || !is.Since.Equal(was.Since) || is.Escalated != was.Escalated) {
		s.todosPushSoon() // its card says so (listedTodos), and no write does
	}
	_, orphaned := s.orphanOf(t.ID)
	g := superviseSignal{Todo: t.ID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, Detail: supervision.StallDetail(st, now), At: now,
		Key: "stalled:" + st.Reason + "@" + st.Since.Format(time.RFC3339)}
	if undelivered && (st.Reason == supervision.StallSupervisorGone || st.Reason == supervision.StallWaitOverdue) {
		g.Detail = supervision.UndeliveredDetail(st, supervision.Signal(waiting), now)
		if st.Reason == supervision.StallWaitOverdue {
			g.Key = "delivery@" + checkKey(st.Since) // a worker's progress cannot clear a delivery warning
		}
	}
	s.supervise.mu.Lock()
	faultSid := s.supervise.workerFaults[t.ID]
	s.supervise.mu.Unlock()
	alreadyFaulted := faultSid != "" && slices.ContainsFunc(activeAgents, func(c proto.Session) bool {
		return c.SessionID == faultSid && (c.Status == proto.StatusOffline || c.Status == proto.StatusInterrupted)
	})
	switch {
	case act == supervision.StallWakeSupervisor && !orphaned && !(alreadyFaulted && f.Lost != ""): // an orphaned task's session_gone or workerLostIf is that wake
		g.FaultKind = cmp.Or(f.Lost, g.FaultKind)
		s.signal(g)
	case act == supervision.StallEscalateMain:
		g.To, g.SupervisorUp, g.Key = s.closeoutTarget(ctx, t), true, "task-"+g.Key // high-priority line to owner or Main
		s.signal(g)
	}
	if waiting.Kind == sigMainReviewed && st.Escalated {
		// Main has the stalled parent. Stop retrying this handoff.
		s.supervise.dedupMu.Lock()
		s.retractSuperviseSignalLocked(waiting)
		s.supervise.dedupMu.Unlock()
	}
}

// mainCloseoutSignal returns the single canonical Main closeout signal for t and r scoped to the Main conversation
// responsible for closing t, so submit, watch, handover and digest always agree on the same key.
func (s *Service) mainCloseoutSignal(ctx context.Context, t Todo, r TaskReview) superviseSignal {
	target := ""
	if t.Supervision != nil {
		target = t.Supervision.Above
	}
	target = cmp.Or(target, s.settings(ctx).Main)
	return superviseSignal(supervision.CloseoutSignalFor(t.ID, r, target))
}

func hasActiveBoundAgent(t Todo, sid string, canonical func(string) string) bool {
	return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
		return a.Active() && a.SessionID == sid && !isTodoSupervisorRow(t, a) && !isTodoHelperRow(t, a, canonical)
	})
}

// hasOpenParts reports whether parent to-do id has open child parts tracking its work (excluding ask and
// outside-decision helper to-dos). Each open part runs through stallWatch on its own, so a parent goal that only
// groups parts (and seats a supervisor Agent without direct workers of its own) is not flagged task_stalled.
func (s *Service) hasOpenParts(id string) bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if t.InPlay() && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) && todoRead.HasAncestor(t.ID, id) {
			return true
		}
	}
	return false
}

// finishedExits are the done reports of t's workers whose process is gone since (offline, interrupted or no longer
// listed), by session id: finished work, not a lost run (Todo.FinishedBy).
func finishedExits(t Todo, agents []proto.Session) map[string]todorecord.DoneReport {
	return finishedReports(t, agents, true)
}

func finishedReports(t Todo, agents []proto.Session, exitsOnly bool) map[string]todorecord.DoneReport {
	out := map[string]todorecord.DoneReport{}
	for _, a := range t.Agents {
		if !a.Active() || isTodoSupervisorRow(t, a) || isTodoHelperRow(t, a, nil) {
			continue
		}
		var row proto.Session
		if i := slices.IndexFunc(agents, func(c proto.Session) bool { return c.SessionID == a.SessionID }); i >= 0 {
			if row = agents[i]; exitsOnly && row.Status != proto.StatusOffline && row.Status != proto.StatusInterrupted {
				continue
			}
		}
		if r, ok := t.FinishedBy(a.MachineID, a.SessionID, row); ok {
			out[a.SessionID] = r
		}
	}
	return out
}

type reviewDeliveries struct {
	pending map[string]bool
	sent    map[string]superviseFingerprint
}

// The digest releases its batch while session.send resumes an offline supervisor.
// Read the outbox before the receipts, once per sweep. Confirmation records the
// receipt before it clears the outbox, so a concurrent send appears in either.
func (s *Service) reviewDeliveries(ctx context.Context) *reviewDeliveries {
	d := &reviewDeliveries{pending: map[string]bool{}}
	r := &s.relays
	r.mu.Lock()
	if !s.relayLocked(ctx) {
		r.mu.Unlock()
		return nil
	}
	for _, g := range r.st.SupervisePending {
		if g.Kind == sigWorkerStopped {
			d.pending[g.Todo] = true
		}
	}
	r.mu.Unlock()
	if _, err := (supervisionDigestLedger{s}).ReadFingerprints(ctx, &d.sent); err != nil {
		s.logf("supervise: read review receipts: %v", err)
		return nil
	}
	return d
}

func (d *reviewDeliveries) told(v *Supervision, g superviseSignal) bool {
	key, _ := supervision.FingerprintKey(g.SignalValue())
	last := d.sent[key]
	if last.Delivery == nil || last.Delivery.Binding != v.Supervisor || last.Delivery.Revision != v.Revision {
		return false
	}
	if g.Session == "" {
		return last.Hash == g.Key // a pending review without a worker report has its own identity
	}
	if g.Key != "" {
		return supervision.SameWorkerTurn(last.Hash, g.Key)
	}
	return v.PendingSince != nil && !last.At.Before(*v.PendingSince)
}

// reviewFinishedWorkers restores a finished worker's report under its original
// turn key. A pending review can outlive its wake across a Manager handoff.
func (s *Service) reviewFinishedWorkers(ctx context.Context, t Todo, agents []proto.Session, lists machineSessions, now time.Time, reviews func() *reviewDeliveries) {
	v := t.Supervision
	resume := v.State == reviewPending
	var deliveries *reviewDeliveries
	if resume {
		machine, id, assigned := supervisorRef(v)
		if !assigned || s.reviewBusy(t) {
			return
		}
		on := s.listIn(ctx, lists, machine)
		row := supervision.SupervisorSession(on.list, id)
		if on.incomplete() || row == nil || row.Status != proto.StatusOffline {
			return
		}
		if deliveries = reviews(); deliveries == nil || deliveries.pending[t.ID] {
			return
		}
	}
	reports := finishedReports(t, agents, !resume)
	maps.DeleteFunc(reports, func(_ string, r todorecord.DoneReport) bool { return v.LookedSince(r.At) })
	needsReview := resume && len(reports) == 0 && v.PendingSince != nil && !v.LookedSince(*v.PendingSince)
	for _, a := range t.Agents {
		r, ok := reports[a.SessionID]
		if !ok && !needsReview || !a.Active() || isTodoSupervisorRow(t, a) || isTodoHelperRow(t, a, nil) {
			continue
		}
		g := superviseSignal{Todo: t.ID, Machine: a.MachineID, Session: a.SessionID, Kind: sigWorkerStopped, EarlyReport: true,
			Key: r.Turn, Epoch: v.Epoch(t), At: now, Members: true, ReportSaid: r.Text, ReportAt: r.At, Evidence: r.Evidence, Whole: true}
		if resume && deliveries.told(v, g) {
			if needsReview {
				return // the real stop already delivered this review
			}
			continue
		}
		if ok {
			s.signal(g)
		}
	}
	if needsReview {
		g := superviseSignal{Todo: t.ID, Kind: sigWorkerStopped, Key: "review@" + checkKey(*v.PendingSince), Epoch: v.Epoch(t), At: now}
		if !deliveries.told(v, g) {
			s.signal(g)
		}
	}
}

// waitsForSupervisor is the signal about to-do id that has waited longest for a supervisor Agent that could not be
// told. What waited for an Agent that no longer supervises it goes to whoever does now, at once.
func (s *Service) waitsForSupervisor(id string) (superviseSignal, bool) {
	b := &s.supervise
	for {
		b.mu.Lock()
		g, waits := b.UndeliveredLocked(id)
		b.mu.Unlock()
		if !waits {
			return superviseSignal{}, false
		}
		lead, dest, ok := s.supervisorRoute(g)
		if ok = ok && dest == taskleader.ToSupervisor; !ok {
			lead, _, ok = s.leaderRoute(g)
		}
		if ok && leaderRef(lead.MachineID, lead.SessionID) == g.Delivery.To {
			return g, true
		}
		b.mu.Lock()
		if cur, still := b.Pending[g.id()]; still && cur.Key == g.Key {
			cur.Delivery, cur.NotBefore = nil, time.Time{}
			b.Pending[g.id()] = cur
			s.scheduleDigestLocked(time.Now())
		}
		b.mu.Unlock()
	}
}

// tasksWatch is the [Tasks Watch] line Main reads with a turn (turnctx.TasksWatch): "" while no open task is stalled.
func (s *Service) tasksWatch(now time.Time) string {
	var items []turnctx.WatchItem
	for _, st := range s.supervise.stalls.All() {
		if t, ok := s.todoNow(st.ID); ok && t.ClosedForGood() {
			continue // closed since the stall watch last looked: it never flashes back
		}
		items = append(items, turnctx.WatchItem{ID: st.ID, Words: st.Words(), For: supervision.Ago(st.Since, now)})
	}
	return turnctx.TasksWatch(items)
}

// workerLostIf tells a supervised task's supervisor at once when its bound worker session sess on machine lost its run
// since row was (supervision.WorkerLost), whatever the task's check or control phase: once per session per LostCooldown.
// An unsupervised task's loss reaches Main through stallWatch.
func (s *Service) workerLostIf(machine string, was turnPrev, sess proto.Session, now time.Time) {
	if kind, lost := supervision.WorkerLost(proto.Session{Status: was.Status, BackgroundWorking: was.Background}, sess); lost {
		id := sess.SessionID
		s.inOrder(func() {
			t, ok := s.openTodoOfAgent(s.canonical(machine), id)
			if _, finished := t.FinishedBy(s.canonical(machine), id, sess); finished {
				return // its done report owns the exit
			}
			if lead, led := todoSupervisorAgent(t); ok && t.Supervision != nil && !(led && lead.SessionID == id) && !s.isTodoHelperSession(t, machine, id) && s.supervise.lost.Allow(machine+"/"+id, now, supervision.LostCooldown) {
				s.noteWorkerFault(t.ID, id)
				detail := clip(oneLine(cmp.Or(sess.TurnError, sess.StartError)), 300)
				if detail == "" {
					detail = "its worker Agent went " + strings.TrimPrefix(kind, "worker_") + " mid-run"
				}
				s.signal(superviseSignal{Todo: t.ID, Machine: machine, Session: id, Kind: sigWorkerFault, FaultKind: kind, At: now,
					Key: kind + ":" + id + "@" + now.UTC().Format(time.RFC3339), Detail: detail})
			}
		})
	}
}
