package assistant

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// ---- the turns a task's completion was handled for (#5718) ----
//
// Completion handling (the receipt, the judgment, the supervision message: tasks_follow.go, done.go,
// supervise_events.go) used to start only where a session list said working and a later one done or idle. A node
// whose inventory never says working for a runtime (idle, done or unknown through the whole turn), a manager that was
// down or disconnected while the turn ended, and a list that arrives out of order all left a finished turn with
// nothing, or handled it twice.
//
// Here completion is reconciled by session and turn instead. The runtime closes a turn in its transcript (turnEndOf),
// and that end names the turn. The ledger below, kept in the database, says for each open task which turn of which
// session was taken up, the judgment written for it and whether its supervision signal was told:
//
//   - the receipt of (task, machine, session, turn) has one feed id (receiptID): written once, whoever writes it;
//   - a turn taken up again (the same end told twice, a stale working row before it, a manager started again) gets
//     no second judgment: the one on the ledger is put back, or made now when there is none yet (turnAgain);
//   - its signal is told once: the ledger keeps what was told, and a manager started again tells what was not;
//   - the supervision sweep reads the transcript of a supervised task whose agents look stopped and whose rows moved
//     since it last looked, and takes up a closed turn the ledger does not have (watchTurn, recoverTurn), through the
//     end's own handler (settleTurn, tasks_follow.go): nothing of the task is changed for an end that handler refuses
//     or puts off, and a look that cannot finish is tried again ever later, or not at all where looking cannot help.
//
// A turn the runtime did not close in its transcript (an older runtime, a transcript that cannot be read) has no
// name: it is handled as before, from the working → stopped edge alone, and the sweep does not take it up. When its
// end record shows later (the node can say stopped before the runtime wrote it), the turn the ledger has is
// recognised as that one and gets its name (sameUnnamed): it is not a new turn.

// taskTurnsKey is the setting the ledger is kept in, with the stages and the supervision deduplication (no migration).
const taskTurnsKey = "assistant.task_turns"

var (
	// turnRecoverMost is how many transcripts the supervision sweep reads at one time looking for a turn that ended
	// unheard: the rest wait for the next tick.
	turnRecoverMost = 4
	// turnJudgeTries is how often the sweep has a turn judged whose judgment did not land; when the last one does not
	// land either, the turn is told unjudged.
	turnJudgeTries = 3
	// receiptRetryAfter is how long after a look that could not ask the task's agents again the turn end is looked at
	// once more (taskTurnSettled).
	receiptRetryAfter = 30 * time.Second
	// turnRetryBase and turnRetryMost space the sweep's looks at a row that stays as it is while a look at it could not
	// finish (the node did not answer the read, the judgment did not land): the next tick, then turnRetryBase doubled
	// each time, turnRetryMost at most. A row that moved is looked at on the next tick whatever came before.
	turnRetryBase = time.Minute
	turnRetryMost = 10 * time.Minute
)

// What a turn on the ledger got: a done receipt (and then a judgment), an interrupted one (nothing to judge), or
// nothing (turnBefore): it ended before the ledger began, before its agent was the task's or before the task was
// opened again, or its end was refused as the task stood (cancelled, a meeting's turn). The sweep makes nothing of
// such a turn again; an end that is told for it is handled as any first one.
const (
	turnDone        = "done"
	turnInterrupted = "interrupted"
	turnBefore      = "before"
)

// turnClose is where the runtime closed a turn in its transcript: Key names the turn (the runtime's turn id, else the
// id of the item that ends it), At is when.
type turnClose = transcript.TurnClose

func turnEndOf(items []proto.Item) (turnClose, bool) { return transcript.TurnEnd(items) }

// taskTurn is the latest turn of a task that completion handling took up: which session's, the turn's end (Key; ""
// when its transcript named none), the item that opens it (Open: the prompt, when the transcript was read), the
// session's row then (Rev: the transcript's size; Seen: the row's time, which is its node's word for when the
// transcript was last written to), what it got (State), the stretch of work it closed (Work, as the judgment and the
// signals name it), the judgment written for it and the signal it raised. Receipt: a turn with no Key has its done
// receipt in the feed (a named one's receipt is found there by its id).
type taskTurn struct {
	Machine string    `json:"machine"`
	Session string    `json:"session"`
	Key     string    `json:"key,omitempty"`
	Open    string    `json:"open,omitempty"`
	Rev     int64     `json:"rev,omitempty"`
	Seen    time.Time `json:"seen,omitzero"`
	State   string    `json:"state"`
	Work    time.Time `json:"work"`
	At      time.Time `json:"at"`
	Receipt bool      `json:"receipt,omitempty"`
	// JudgeFailures counts failed judgment passes while Judged is still nil; JudgeError keeps the latest service or
	// parse failure for diagnostics. Both survive a manager restart and reset when a new stretch of work starts.
	JudgeFailures int         `json:"judge_failures,omitempty"`
	JudgeError    string      `json:"judge_error,omitempty"`
	Judged        *turnJudged `json:"judged,omitempty"`
	Signal        *turnSignal `json:"signal,omitempty"`
	// Silent: the turn, taken up as interrupted, had no output at all (proto.TurnErrorNoOutput, or
	// proto.TurnErrorStopped when Persona's Stop interrupted it): what the Agent's row says of it (silent_turns.go).
	Silent string `json:"silent,omitempty"`
}

// turnJudged is the judgment written for a turn: the judge's check, the error when it could not say (the supervisor
// was told unjudged), or why the hub does not judge the task at all (Skip, autoDoneSkip).
type turnJudged struct {
	Check     taskDoneCheck `json:"check"`
	ReasonKey string        `json:"reason_key,omitempty"`
	Err       string        `json:"err,omitempty"`
	Skip      string        `json:"skip,omitempty"`
	At        time.Time     `json:"at"`
}

// turnSignal is the supervision signal a turn's outcome raised, and when a supervision message carried it (nil: not yet).
type turnSignal struct {
	Kind      string     `json:"kind"`
	FaultKind string     `json:"fault_kind,omitempty"`
	Key       string     `json:"key"`
	Machine   string     `json:"machine,omitempty"`
	Detail    string     `json:"detail,omitempty"`
	Handoff   bool       `json:"handoff,omitempty"`
	Told      *time.Time `json:"told,omitempty"`
}

// replayTurnSignal queues only the still-current, untold ledger signal. Recovery can wait on Inbox I/O while
// another turn is taken or judged: replay must never use signal's normal path to replace that newer ledger entry.
func (s *Service) replayTurnSignal(todo string, expected taskTurn) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	current, ok := b.doc.Turns[todo]
	if !b.loaded || !ok || current.Machine != expected.Machine || current.Session != expected.Session ||
		current.Key != expected.Key || current.Open != expected.Open || !current.Seen.Equal(expected.Seen) {
		return
	}
	sig := current.Signal
	if sig == nil || expected.Signal == nil || sig.Told != nil || *sig != *expected.Signal {
		return
	}
	queued := superviseSignal{Todo: todo, Kind: sig.Kind, Key: sig.Key, Machine: sig.Machine}
	s.supervise.mu.Lock()
	// Recovery respects both unsent work and a native receipt still owed.
	pending := s.supervise.HasPending(queued.id(), sig.Key) || s.supervise.HasPending(supervision.ReceiptSlot(queued.id(), sig.Key), sig.Key)
	s.supervise.mu.Unlock()
	if pending {
		return
	}
	// Keep the ledger lock until queued, so an obsolete replay cannot replace a newer pending signal.
	// The digest releases its mutex before consulting or marking the turn ledger.
	s.queueSignal(superviseSignal{Todo: todo, Kind: sig.Kind, FaultKind: sig.FaultKind, Key: sig.Key, Machine: sig.Machine, Detail: sig.Detail, Handoff: sig.Handoff})
}

// settled: nothing is left to do for the turn: it is judged (or has nothing to judge) and what it raised was told.
func (e taskTurn) settled() bool {
	if e.State == turnDone && e.Judged == nil {
		return false
	}
	return e.Signal == nil || e.Signal.Told != nil
}

// of: e is the turn that ended at end in session c.
func (e taskTurn) of(c proto.Session, end turnClose) bool {
	return end.Key != "" && e.Key == end.Key && e.Machine == c.MachineID && e.Session == c.SessionID
}

var turnOpen = supervision.TurnOpen

// sameUnnamed: e was taken up with no end to name it (the transcript could not be read then, or the runtime had not
// written the turn's end yet), and the turn now read in c's transcript (items, closed at end) is that turn. The turn
// found is then e's, not a new one. It is that turn when the same prompt opens it. Where no prompt was read then (the
// read failed), it is when nothing was written to the transcript since (the same size), or when it had begun by the
// time the transcript was last written to as e was taken. Both of those times are the node's (the items' and the
// row's), so the manager's clock, which may differ from the node's, decides nothing here: a turn that began after e
// was taken is never taken for e, which would lose its completion.
func (e taskTurn) sameUnnamed(c proto.Session, items []proto.Item, end turnClose) bool {
	if e.Key != "" || end.Key == "" || e.State == turnBefore || e.Machine != c.MachineID || e.Session != c.SessionID {
		return false
	}
	if open := turnOpen(items); e.Open != "" && open != "" {
		return e.Open == open
	}
	if e.Rev != 0 && e.Rev == c.Rev {
		return true
	}
	began := end.At
	if len(items) > 0 && !items[0].TS.IsZero() {
		began = items[0].TS
	}
	return !began.IsZero() && !e.Seen.IsZero() && !began.After(e.Seen)
}

// sameRow: e was taken up at this very row of c: nothing was written to its transcript since. An end that is told
// with no transcript to name it (the read failed) is e's turn again then.
func (e taskTurn) sameRow(c proto.Session) bool {
	return e.State != turnBefore && e.Rev != 0 && e.Rev == c.Rev && e.Machine == c.MachineID && e.Session == c.SessionID
}

// receiptID is the feed id of the done receipt of todo's turn e (supervision.TurnReceiptID).
func receiptID(todo string, e taskTurn) string {
	return supervision.TurnReceiptID(todo, e.Machine, e.Session, e.Key)
}

// taskTurnsDoc is the ledger as it is kept: the turns by todo, and since when it is kept (a turn that ended before
// was handled, or not, by a manager that kept none: it is not taken up again).
type taskTurnsDoc struct {
	Since       time.Time                 `json:"since"`
	Turns       map[string]taskTurn       `json:"turns"`
	InboxEvents map[string]taskInboxEvent `json:"inbox_events,omitempty"`
}

type turnLook = supervision.TurnLook

type turnRecoveryKey struct {
	Todo, Machine, Session string
}

var lookOf = supervision.LookOf

// turnsState is the ledger and what this manager remembers about it; the maps are by todo unless said otherwise.
//
// Lock order: mu (the ledger, held across its database reads and writes) and the task lock s.tasks.mu are never held
// at the same time, in either order; jmu (the judging marks) is a leaf, taken under either of them or alone, and
// nothing is locked and no I/O is done while it is held.
//
// So a ledger write that does not come back keeps the ledger's own callers waiting, and nobody who holds the task
// lock: that one is taken all over the package (starting tasks, routing messages, cards, stages).
type turnsState struct {
	mu     sync.Mutex
	loaded bool
	doc    taskTurnsDoc
	// again: the judgment on the ledger is being put back (turnAgain): the signal it raises is the one told already.
	again map[string]bool
	// looked and retry are per task/recipient: one unreadable transcript must not hold up a peer.
	// recovering serializes a task's reads; tries counts its unfinished judgments.
	looked     map[turnRecoveryKey]turnLook
	recovering map[string]bool
	tries      map[string]int
	retry      map[turnRecoveryKey]turnRetry
	// judging: the end of a turn of the task is being handled (taskJudging). Under jmu, not mu: it is set with the
	// receipt's reservation and read with it under the task lock (settleTurn, turnStartHeard), which must not wait
	// for the ledger. The ledger's own looks read it with mu held (settling), so what they read of the ledger and of
	// the marks is still one moment's.
	jmu     sync.Mutex
	judging map[string]int
	// closed: the sessions whose transcript showed their turn closed, at the row it was read at: an unknown status
	// there is a stopped agent (rowsProven).
	closed map[SessionRef]turnLook
}

// settling: the end of a turn of todo is being handled right now (taskJudging). Callable with the task lock or the
// ledger's mutex held, or neither (jmu is a leaf).
func (b *turnsState) settling(todo string) bool {
	b.jmu.Lock()
	defer b.jmu.Unlock()
	return b.judging[todo] > 0
}

// turnRetry: n looks at row look, over the node's connection that began at conn, could not finish; the next is due
// at at. A row that moved or a node that connected again is looked at on the next tick.
type turnRetry struct {
	look turnLook
	conn time.Time
	n    int
	at   time.Time
}

func turnRetryIn(n int) time.Duration { return supervision.RetryIn(n, turnRetryBase, turnRetryMost) }

// turnsLocked reads the ledger once; b.mu is held. False when the database could not be read: nothing is taken from
// the ledger then, and completion goes on as it does without one. A fresh ledger records its starting time immediately.
func (s *Service) turnsLocked(ctx context.Context) bool {
	return s.turnsLoadLocked(ctx, true)
}

// turnsReadLocked loads the ledger for a read-only decision without writing an empty fresh ledger. A later matching
// state change still saves through saveTurnsLocked; no match means no unnecessary write.
func (s *Service) turnsReadLocked(ctx context.Context) bool {
	return s.turnsLoadLocked(ctx, false)
}

func (s *Service) turnsLoadLocked(ctx context.Context, persistFresh bool) bool {
	b := &s.tasks.turns
	if b.loaded {
		return true
	}
	doc, fresh := taskTurnsDoc{}, true
	st := s.store()
	if st != nil {
		found, err := st.Setting(ctx, taskTurnsKey, &doc)
		if err != nil {
			s.logf("task turns: %v", err)
			return false
		}
		fresh = !found
	}
	if doc.Turns == nil {
		doc.Turns = map[string]taskTurn{}
	}
	if doc.Since.IsZero() {
		doc.Since = time.Now().UTC()
	}
	b.doc, b.loaded = doc, true
	s.restoreQuietTurns(doc.Turns)
	if fresh && persistFresh && st != nil { // since when it is kept must outlive this manager
		if err := st.PutSetting(ctx, taskTurnsKey, b.doc); err != nil {
			s.logf("task turns: %v", err)
		}
	}
	return true
}

// saveTurnsLocked writes the ledger; b.mu is held.
func (s *Service) saveTurnsLocked(ctx context.Context) error {
	if st := s.store(); st != nil {
		if err := st.PutSetting(ctx, taskTurnsKey, s.tasks.turns.doc); err != nil {
			s.logf("task turns: %v", err)
			return err
		}
	}
	return nil
}

// pruneTurns takes the turns of todos closed or gone off the ledger (the sweep, each tick; a write only when there is
// one to take off): the ledger holds one turn for each open task that had one, no more. A closed task that is opened
// again starts from what ends after that (recoverTurn), and a turn's receipt keeps its one id in the feed.
func (s *Service) pruneTurns(ctx context.Context) {
	// The verdicts and Stops kept past their time (silent_turns.go); the apps are told the rows that lose one.
	for m := range s.pruneQuiet(time.Now(), "", nil) {
		go s.publishSessions(m)
	}
	b := &s.tasks.turns
	b.mu.Lock()
	if !s.turnsLocked(ctx) || len(b.doc.Turns)+len(b.doc.InboxEvents) == 0 {
		b.mu.Unlock()
		return
	}
	ids := make([]string, 0, len(b.doc.Turns))
	for id := range b.doc.Turns {
		ids = append(ids, id)
	}
	for _, e := range b.doc.InboxEvents {
		ids = append(ids, e.Todo)
	}
	b.mu.Unlock()
	var gone []string
	todoRead := s.todos.Read()
	if todoRead.Loaded() {
		for _, id := range ids {
			if t := todoRead.Item(id); t == nil || t.DoneAt != nil {
				gone = append(gone, id)
			}
		}
	}
	todoRead.Close()
	if len(gone) == 0 {
		return
	}
	b.mu.Lock()
	for _, id := range gone {
		if e, ok := b.doc.Turns[id]; ok {
			delete(b.closed, SessionRef{MachineID: e.Machine, SessionID: e.Session})
		}
		delete(b.doc.Turns, id)
		delete(b.tries, id)
		for key := range b.looked {
			if key.Todo == id {
				delete(b.closed, SessionRef{MachineID: key.Machine, SessionID: key.Session})
				delete(b.looked, key)
			}
		}
		for key := range b.retry {
			if key.Todo == id {
				delete(b.closed, SessionRef{MachineID: key.Machine, SessionID: key.Session})
				delete(b.retry, key)
			}
		}
		for key, e := range b.doc.InboxEvents {
			if e.Todo == id {
				delete(b.doc.InboxEvents, key)
			}
		}
	}
	s.saveTurnsLocked(ctx)
	b.mu.Unlock()
}

// turnOf is the turn the ledger has for todo.
func (s *Service) turnOf(ctx context.Context, todo string) (taskTurn, bool) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsLocked(ctx) {
		return taskTurn{}, false
	}
	e, ok := b.doc.Turns[todo]
	return e, ok
}

// takeTurn puts on the ledger that task t's stretch of work since since ended with the turn that closed at end in
// its agent last (items: that turn as read, none when the read failed; named: it had an end), and got state. again:
// the ledger has that very turn already, so it was taken up before, by this manager or one before it; the turn as
// the ledger has it is answered then. The ledger's turn is this one when it has the same end; when it was taken with
// no end yet and this is that turn (sameUnnamed: it gets its name now); or when no end is known now either and
// nothing was written to the transcript since (sameRow).
func (s *Service) takeTurn(ctx context.Context, t Todo, last proto.Session, items []proto.Item, end turnClose, named bool, since time.Time, state string) (e taskTurn, again bool) {
	return s.takeTurnAs(ctx, t, last, items, end, named, since, state, "")
}

// takeTurnAs is takeTurn for an interrupted turn with no output (silent: its kind, silent_turns.go), kept on the ledger
// in the same write that takes the turn up: a manager that stops between the two never has the turn without it. A
// turn taken before without it (an older manager) gets it now.
func (s *Service) takeTurnAs(ctx context.Context, t Todo, last proto.Session, items []proto.Item, end turnClose, named bool, since time.Time, state, silent string) (e taskTurn, again bool) {
	if !named {
		end = turnClose{}
	}
	fresh := taskTurn{Machine: last.MachineID, Session: last.SessionID, Key: end.Key, Open: turnOpen(items), Rev: last.Rev,
		Seen: last.UpdatedAt.UTC(), State: state, Work: since.UTC(), At: time.Now().UTC(), Silent: silent}
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsLocked(ctx) {
		return fresh, false
	}
	// A turn the sweep kept as seen (turnBefore) is not one taken up: that only says the sweep makes nothing of it. An
	// end that is told for it is handled as any first one.
	if cur, ok := b.doc.Turns[t.ID]; ok && cur.State != turnBefore && (cur.of(last, end) || cur.sameUnnamed(last, items, end) || !named && cur.sameRow(last)) {
		workChanged := !cur.Work.Equal(since)
		changed := workChanged || cur.Rev != last.Rev
		if named && cur.Key == "" {
			cur.Key, cur.Open, changed = end.Key, fresh.Open, true // its name, now that the transcript has it
		}
		if silent != "" && cur.State == turnInterrupted && cur.Silent == "" {
			cur.Silent, changed = silent, true
		}
		if changed {
			if workChanged && cur.Judged == nil {
				cur.JudgeFailures, cur.JudgeError = 0, "" // judge the latest stretch with a fresh retry budget
			}
			cur.Work, cur.Rev, cur.Seen = since.UTC(), last.Rev, last.UpdatedAt.UTC() // the stretch it closes now, as the judgment and the signals name it
			b.doc.Turns[t.ID] = cur
			s.saveTurnsLocked(ctx)
		}
		return cur, true
	}
	b.doc.Turns[t.ID] = fresh
	delete(b.tries, t.ID)
	s.saveTurnsLocked(ctx)
	return fresh, false
}

// turnReceipted keeps on the ledger that todo's turn, taken up with no end to name it, has its done receipt in the
// feed: found under its name later (sameUnnamed), it gets no second one.
func (s *Service) turnReceipted(ctx context.Context, todo string) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.loaded {
		return
	}
	if e, ok := b.doc.Turns[todo]; ok && e.State == turnDone && !e.Receipt {
		e.Receipt = true
		b.doc.Turns[todo] = e
		s.saveTurnsLocked(ctx)
	}
}

// turnSeen keeps on the ledger that the turn closed at end in task todo's agent last is one the sweep makes nothing
// of (turnBefore).
func (s *Service) turnSeen(ctx context.Context, todo string, last proto.Session, end turnClose) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.loaded {
		return
	}
	if cur, ok := b.doc.Turns[todo]; ok && !cur.settled() {
		return // the turn the ledger has is still owed its judgment or its telling: it stays (the row is not read again as it is)
	}
	b.doc.Turns[todo] = taskTurn{Machine: last.MachineID, Session: last.SessionID, Key: end.Key, Rev: last.Rev, State: turnBefore, At: time.Now().UTC()}
	s.saveTurnsLocked(ctx)
}

// turnStartHeard: a start of task id's work was heard that no receipt closed yet (heard), and whether a look is
// handling an end of it right now (settling). Both are read under the task lock, under which settleTurn sets the
// reservation and the mark together: there is no moment at which this sees the one without the other. The ledger
// is not asked (turnsState's lock order).
func (s *Service) turnStartHeard(id string) (heard, settling bool) {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	work, started := s.tasks.working[id]
	receipt, receipted := s.tasks.receipted[id]
	return started && !(receipted && !receipt.Before(work)), s.tasks.turns.settling(id)
}

// turnJudged keeps on the ledger the judgment written for todo's turn: c, the error when the judge could not say,
// or skip when the hub does not judge the task. A judgment being put back (turnAgain) is on it already.
func (s *Service) turnJudged(ctx context.Context, todo string, c taskDoneCheck, err error, skip string) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsLocked(ctx) || b.again[todo] {
		return
	}
	e, ok := b.doc.Turns[todo]
	if !ok || e.State != turnDone {
		return
	}
	j := &turnJudged{Check: c, ReasonKey: c.reasonKey, Skip: skip, At: time.Now().UTC()}
	if err != nil {
		j.Err = clip(oneLine(err.Error()), 300) // only that it failed is used again; a model service's error can be a page
	}
	e.Judged = j
	b.doc.Turns[todo] = e
	s.saveTurnsLocked(ctx)
}

// turnSignalKind: a signal that says how a turn ended, kept on its turn.
func provisionalStartKind(kind string) bool {
	return kind == sigWorkerFault || kind == "unjudged"
}

func provisionalStartSignal(g superviseSignal) bool {
	return provisionalStartKind(g.Kind) && g.Key == "start-unknown@"+g.Todo
}

func turnSignalKind(g superviseSignal) bool {
	return g.Kind == sigWorkerStopped || g.Kind == sigWorkerFault || provisionalStartSignal(g)
}

func matchingTurnSignalKind(stored string, g superviseSignal) bool {
	return stored == g.Kind || provisionalStartSignal(g) && provisionalStartKind(stored)
}

// turnSignalled keeps on the ledger that todo's turn raised g, before it is told. told: a supervision message
// carried it already (this manager's, or one before a restart), so it is not told again; while the turn's judgment
// is put back, the signal that judgment raised before is this one under a new key.
func (s *Service) turnSignalled(g superviseSignal) (told bool) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.loaded {
		return false
	}
	e, ok := b.doc.Turns[g.Todo]
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if sig := e.Signal; sig != nil && matchingTurnSignalKind(sig.Kind, g) && sig.Told != nil && (sig.Key == g.Key || b.again[g.Todo]) {
		if sig.Key != g.Key {
			next := *sig // a turn handed out keeps the signal it was read with
			next.Key = g.Key
			e.Signal = &next
			b.doc.Turns[g.Todo] = e
			s.saveTurnsLocked(ctx)
		}
		return true
	}
	if sig := e.Signal; sig == nil || sig.Kind != g.Kind || sig.Key != g.Key || sig.Handoff != g.Handoff {
		e.Signal = &turnSignal{Kind: g.Kind, FaultKind: g.FaultKind, Key: g.Key, Machine: g.Machine, Detail: g.Detail, Handoff: g.Handoff}
		b.doc.Turns[g.Todo] = e
		s.saveTurnsLocked(ctx)
	}
	return false
}

// turnsTold keeps on the ledger that the turn signals in list need no telling any more: a supervision message carried
// them, said the same within the deduplication window, or they no longer
// hold. A manager started again does not tell them a second time; until then it tells them from the ledger. An ordinary
// receipt does not load an untouched ledger; recovery loads it through its ordinary read path.
func (s *Service) turnsTold(ctx context.Context, list []superviseSignal) {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded {
		s.turnsToldLocked(ctx, list)
	}
}

// turnsToldDurably is the strict form used before a confirmed start or a resumed stretch discards its durable signals.
// False leaves every form available for retry: neither an unreadable ledger nor a failed told-mark write may make the
// only remaining copy disappear.
func (s *Service) turnsToldDurably(ctx context.Context, list []superviseSignal) bool {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsReadLocked(ctx) {
		return false
	}
	return s.turnsToldLocked(ctx, list)
}

// turnsToldLocked writes matching receipts and rolls their in-memory marks back when persistence fails; b.mu is held.
func (s *Service) turnsToldLocked(ctx context.Context, list []superviseSignal) bool {
	b := &s.tasks.turns
	changed := false
	previous := map[string]*turnSignal{}
	for _, g := range list {
		if !turnSignalKind(g) {
			continue
		}
		e, ok := b.doc.Turns[g.Todo]
		if sig := e.Signal; ok && sig != nil && matchingTurnSignalKind(sig.Kind, g) && sig.Key == g.Key && sig.Told == nil {
			old := *sig
			previous[g.Todo] = &old
			next, now := *sig, time.Now().UTC()
			next.Told = &now
			e.Signal = &next
			b.doc.Turns[g.Todo] = e
			changed = true
		}
	}
	if !changed {
		return true
	}
	if s.saveTurnsLocked(ctx) == nil {
		return true
	}
	for id, sig := range previous {
		e := b.doc.Turns[id]
		e.Signal = sig // the write did not land: a later confirmation or watch must retry the told-mark
		b.doc.Turns[id] = e
	}
	return false
}

// turnAgain: task t's stretch of work since since ended with turn e, which was taken up before. It gets no second
// receipt, notice or report. A judgment it never got (the manager stopped between the receipt and the judgment) is
// made now. One it has is put back, without asking the model again, when a start was heard since (a stale working row
// that came after the turn's end): that start took the check off the todo and the review wait off the ledger, and no
// turn followed it. What the supervisor decided since the judgment stands.
func (s *Service) turnAgain(ctx context.Context, t Todo, e taskTurn, last proto.Session, since time.Time, worked bool) {
	if e.State != turnDone {
		return
	}
	j := e.Judged
	if j == nil {
		if e.JudgeFailures > 0 {
			s.autoFinishTaskRetry(t, since, worked)
		} else {
			s.autoFinishTask(t, since, worked)
		}
		return
	}
	if !worked || !since.After(j.At) || j.Skip != "" {
		return // no start since: the todo and the ledger are as the judgment left them
	}
	s.logf("task %s: its agent's turn %s was handled already: its judgment stands", t.ID, clip(e.Key, 40))
	current, ok := s.todoNow(t.ID)
	if !ok {
		return
	}
	c := j.Check
	c.reasonKey = j.ReasonKey
	var err error
	if j.Err != "" {
		err = errors.New(j.Err)
	}
	if v := current.Supervision; v != nil {
		for _, r := range v.Reviews {
			if r.At.After(j.At) { // reviewed since: only the check goes back, the ledger is the supervisor's
				if err == nil {
					s.keepTaskCheck(ctx, current, since, c)
				}
				return
			}
		}
	}
	b := &s.tasks.turns
	b.mu.Lock()
	b.again[t.ID] = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.again, t.ID)
		b.mu.Unlock()
	}()
	s.applyTaskDone(ctx, current, since, worked, c, err)
}

// rowsProven is agents with an unknown status read as idle where the session's transcript showed its turn closed at
// that very row (recoverTurn): a node that cannot tell a runtime's status says unknown from the start of a turn to
// long after its end, and the transcript is what says it stopped. Any other unknown row stays unknown: not stopped.
func (s *Service) rowsProven(agents []proto.Session) []proto.Session {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.closed) == 0 {
		return agents
	}
	var out []proto.Session
	for i, c := range agents {
		if c.Status != proto.StatusUnknown || b.closed[SessionRef{MachineID: c.MachineID, SessionID: c.SessionID}] != lookOf(c) {
			continue
		}
		if out == nil {
			out = append([]proto.Session(nil), agents...)
		}
		out[i].Status = proto.StatusIdle
	}
	if out == nil {
		return agents
	}
	return out
}

// taskJudging marks the end of a turn of todo as being handled, from its receipt's reservation to its judgment
// (taskTurnSettled, autoFinishTask; n: +1 when one starts, -1 when it ends): the sweep leaves the task alone meanwhile.
// It is in memory only and never waits for the ledger: settleTurn calls it with the task lock held.
func (s *Service) taskJudging(todo string, n int) {
	b := &s.tasks.turns
	b.jmu.Lock()
	defer b.jmu.Unlock()
	if b.judging[todo] += n; b.judging[todo] <= 0 {
		delete(b.judging, todo)
	}
}

// watchTurn is the sweep's look at supervised task t for a turn that ended unheard, from its agents as listed. It
// costs no call to a node unless the task's agents all look stopped and the last one's row moved since the sweep last
// looked (once after a start of the manager); then one transcript read, at most turnRecoverMost going at a time. A
// look that could not finish (the node did not answer, the judgment did not land) is tried again on the next tick and
// then ever later while the row stays as it is (turnRetryIn). A usage limit that is waited out is not looked at until
// the wait is over (its turn goes on then), nor an agent whose computer is not connected. An unchanged revision lets
// the sweep replay a previous manager's untold signal from the ledger alone. Recorded recipients are recovered
// independently of a working peer or another recipient's failed read. Reads remain serial within a task and bounded
// by turnRecoverMost across tasks.
func (s *Service) watchTurn(ctx context.Context, t Todo, agents []proto.Session) {
	agents = currentTaskAgents(agents, supersededAgents(t, agents))
	probe := make([]proto.Session, len(agents))
	var last proto.Session
	now := time.Now()
	waiting := false
	for i, c := range agents {
		if probe[i] = c; c.Status == proto.StatusUnknown {
			probe[i].Status = proto.StatusIdle // the transcript says whether it stopped
		}
		if usagelimit.TakenUp(c, now) {
			waiting = true // another Agent's wait must not hide a recorded event recipient
		}
		if last.SessionID == "" || c.UpdatedAt.After(last.UpdatedAt) {
			last = c
		}
	}
	b := &s.tasks.turns
	b.mu.Lock()
	if !s.turnsLocked(ctx) {
		b.mu.Unlock()
		return
	}
	var candidates []proto.Session
	for i, c := range agents {
		ref := SessionRef{MachineID: c.MachineID, SessionID: c.SessionID}
		key := turnRecoveryKey{Todo: t.ID, Machine: c.MachineID, Session: c.SessionID}
		retry, retrying := b.retry[key]
		// A closed row can still need its settlement read retried.
		if b.closed[ref] == lookOf(c) && (!retrying || retry.look != lookOf(c)) ||
			!taskAgentSettled(probe[i]) || usagelimit.TakenUp(c, now) {
			continue
		}
		for _, e := range b.doc.InboxEvents {
			if e.Todo == t.ID && e.Machine == c.MachineID && e.Session == c.SessionID {
				candidates = append(candidates, c)
				break
			}
		}
	}
	if len(candidates) == 0 {
		if waiting || !taskAgentsSettled(t, probe) {
			b.mu.Unlock()
			return // one works, waits, or is not listed: its end comes later
		}
		candidates = append(candidates, last)
	}
	e, known := b.doc.Turns[t.ID]
	var tell *taskTurn
	if known && e.Signal != nil && e.Signal.Told == nil {
		for _, row := range candidates {
			if e.Machine == row.MachineID && e.Session == row.SessionID && e.Rev == row.Rev {
				tell = &e
				break
			}
		}
	}
	confirmed := known && e.Signal != nil && e.Signal.Told != nil
	for _, c := range agents {
		confirmed = confirmed || c.Status != proto.StatusOffline && c.CreationID() == t.ID
	}
	startUnknown := known && e.Signal != nil && provisionalStartKind(e.Signal.Kind) && e.Signal.Key == "start-unknown@"+t.ID && confirmed
	busy := b.recovering[t.ID] || len(b.recovering) >= turnRecoverMost
	if !busy {
		b.recovering[t.ID] = true
	}
	b.mu.Unlock()
	if startUnknown {
		// Only the exact creation id or an already persisted told receipt confirms the start. Retry retraction even when
		// that receipt landed already: a crash before queue/outbox cleanup must not restore the confirmed signal.
		if !s.retractStartUnknown(ctx, t.ID) {
			if !busy {
				b.mu.Lock()
				delete(b.recovering, t.ID) // this look never started; leave the next sweep free to retry the retraction
				b.mu.Unlock()
			}
			return
		}
		tell = nil
	}
	if tell != nil {
		if t.ReviewState() == reviewParked {
			// Parking supersedes the old stop. Acknowledge its exact turn signal so this and every later sweep leave it
			// untold no longer, rather than reviving the idle/review wait that the parking decision replaced (#7671).
			s.turnsTold(ctx, []superviseSignal{{Todo: t.ID, Kind: tell.Signal.Kind, Key: tell.Signal.Key, Machine: tell.Signal.Machine}})
		} else { // the ledger's untold notice does not need a transcript-read slot
			s.replayTurnSignal(t.ID, *tell)
		}
	}
	if busy {
		return
	}
	go func() {
		defer func() {
			b.mu.Lock()
			delete(b.recovering, t.ID)
			b.mu.Unlock()
		}()
		recoveryCtx := context.WithoutCancel(ctx)
		for _, row := range candidates {
			key := turnRecoveryKey{Todo: t.ID, Machine: row.MachineID, Session: row.SessionID}
			look := lookOf(row)
			var conn time.Time
			if s.devs != nil {
				conn = s.devs.ConnectedAt(row.MachineID)
			}
			b.mu.Lock()
			e, known := b.doc.Turns[t.ID]
			same := known && e.Machine == row.MachineID && e.Session == row.SessionID && e.Rev == row.Rev
			skip := b.looked[key] == look
			if !skip && same && row.Rev != 0 && e.settled() {
				b.looked[key], skip = look, true
			}
			if r, waits := b.retry[key]; waits && (r.look != look || !r.conn.Equal(conn)) {
				delete(b.retry, key) // a new row or connection retries only this recipient
			} else if waits && time.Now().Before(r.at) {
				skip = true
			}
			b.mu.Unlock()
			if skip {
				continue
			}
			if s.devs != nil {
				if m, ok := s.devs.Summary(row.MachineID); ok && !m.Reachable {
					continue
				}
			}
			s.workerTurnSettledAt(recoveryCtx, row.MachineID, row, supervision.WorkerOccurrenceAt(row))
			looked := s.recoverTurn(recoveryCtx, t, row)
			b.mu.Lock()
			if looked {
				b.looked[key] = look
				delete(b.retry, key)
			} else {
				r := b.retry[key]
				if r.look != look || !r.conn.Equal(conn) {
					r = turnRetry{look: look, conn: conn}
				}
				r.n++
				r.at = time.Now().Add(turnRetryIn(r.n))
				b.retry[key] = r
			}
			b.mu.Unlock()
		}
	}()
}

// recoverTurn reads the transcript of supervised task t's selected agent and takes up a closed turn the ledger does not
// have, through settleTurn: the end's own checks first, then the start nobody heard, then the receipt, the judgment
// and the signal. A turn the ledger has but that is not judged yet is judged (resumeTurn); one it has with no name
// gets its name (sameUnnamed). looked: the row needs no second look while it stays as it is; false has the sweep try
// again, later each time (the node did not answer, the task's agents did not all stop, the judgment did not land).
func (s *Service) recoverTurn(ctx context.Context, t Todo, last proto.Session) (looked bool) {
	items, read := s.lastTurnItems(ctx, last.MachineID, last.SessionID)
	if !read && !last.TurnInterrupted {
		return false
	}
	end, closed := turnEndOf(items)
	if !closed && last.TurnInterrupted {
		end.At = last.UpdatedAt
		closed = true
	}
	if closed && s.lifecycle != nil && !s.lifecycle.MayUseClosingTranscript(ctx, last.MachineID, last.SessionID, end.At) {
		return false
	}
	ref := SessionRef{MachineID: last.MachineID, SessionID: last.SessionID}
	b := &s.tasks.turns
	b.mu.Lock()
	if !closed {
		delete(b.closed, ref)
		e, known := b.doc.Turns[t.ID]
		b.mu.Unlock()
		if known && e.State == turnDone && e.Judged == nil && e.JudgeFailures > 0 && e.Key == "" &&
			e.Machine == last.MachineID && e.Session == last.SessionID && e.sameRow(last) {
			// This unnamed turn's receipt already proved that its agents stopped. Its failed judgment is resumed here even
			// when an older runtime never writes a native end; taskCompletionCurrent still rejects any newer work.
			return s.resumeTurn(ctx, t, e)
		}
		return true // open, or nothing to go by: looked at again when its row moves
	}
	b.closed[ref] = lookOf(last)
	e, known := b.doc.Turns[t.ID]
	if known && e.sameUnnamed(last, items, end) {
		// The end that was handled before the transcript named it (the read failed then, or the runtime wrote its end
		// record later): this is that turn, with its name now. Not a new one.
		e.Key, e.Open, e.Rev = end.Key, turnOpen(items), last.Rev
		b.doc.Turns[t.ID] = e
		s.saveTurnsLocked(ctx)
	}
	since := b.doc.Since
	settling := b.settling(t.ID) // with the ledger's mutex held: the turn on the ledger and the mark are one moment's
	b.mu.Unlock()
	current, ok := s.todoNow(t.ID)
	if !ok || current.DoneAt != nil || current.Supervision == nil {
		return true
	}
	if s.taskInboxRecipient(ctx, t.ID, last.MachineID, last.SessionID) {
		if current.AgentAborted(last.MachineID, last.SessionID) {
			return true
		}
		if s.endHeld(ctx, last.MachineID, last.SessionID) {
			return false
		}
	}
	if known && e.of(last, end) {
		s.taskInboxTurnEnded(ctx, current, last, items, silentTurn(items))
		if e.settled() {
			return true
		}
		// A bookkeeping entry can change the revision after the turn ends. Once its native end
		// identifies the same turn, replay its outstanding signal even if the revision keeps moving.
		s.replayTurnSignal(t.ID, e)
		return s.resumeTurn(ctx, current, e)
	}
	if settling {
		return false // its end is being handled right now (settleTurn): looked at again
	}
	// A turn the ledger does not have. One that ended before the ledger was kept, before this agent was the task's or
	// before the task was opened again is not this task's news: a manager that kept no ledger handled it or not, and
	// a reopened task is judged by what its agent does after that (autoDoneSkip). It is kept as seen, and the sweep
	// makes nothing of it.
	for _, at := range []*time.Time{&current.CreatedAt, current.ReopenedAt} {
		if at != nil && at.After(since) {
			since = *at
		}
	}
	for _, a := range current.Agents {
		if a.MachineID == last.MachineID && a.SessionID == last.SessionID && a.LinkedAt.After(since) {
			since = a.LinkedAt
		}
	}
	if end.At.IsZero() || !end.At.After(since) {
		s.turnSeen(ctx, t.ID, last, end)
		return true
	}
	settled := s.settleTurn(ctx, last.MachineID, last.SessionID, t.ID)
	switch settled {
	case settleRefused:
		// Its end is refused as the task stands (cancelled, its agent let go, a meeting's turn), and nothing was
		// changed for it. Kept as seen: not read again, and not taken up when the task changes later.
		s.turnSeen(ctx, t.ID, last, end)
		return true
	case settleHeld:
		return true // nothing until its transcript is written to again: its row moves then
	}
	if last.TurnInterrupted && settled == settleTaken {
		return true // the runtime confirmed the stop even if the transcript never named it
	}
	now, ok := s.turnOf(ctx, t.ID)
	if !ok || !now.of(last, end) {
		// A recipient may settle its event while a peer still works, without closing the task's stretch.
		return settled == settleTaken && s.taskInboxTurnEnded(ctx, current, last, items, silentTurn(items))
	}
	return now.State != turnDone || now.Judged != nil // a judgment that did not land is asked again (resumeTurn)
}

// resumeTurn finishes what a manager before this one, or a look that failed, left of task t's turn e: its judgment.
// The sweep replays its untold signal after matching the revision or the native end. Failed judgment calls use their
// own durable bounded retry budget. When the last of turnJudgeTries judgments whose result did not land is lost too,
// the turn is told unjudged at once, so that the supervisor hears of the stop in any case.
// looked: nothing more to try now.
func (s *Service) resumeTurn(ctx context.Context, t Todo, e taskTurn) (looked bool) {
	if e.State != turnDone || e.Judged != nil {
		return true // judged: only the telling is left
	}
	b := &s.tasks.turns
	serviceRetry := e.JudgeFailures > 0
	b.mu.Lock()
	judging := b.settling(t.ID)
	if !judging && !serviceRetry {
		b.tries[t.ID]++
	}
	tries := b.tries[t.ID]
	b.mu.Unlock()
	if judging {
		return false // this manager is at it
	}
	// stretch is the stretch of work the turn closes, as the manager has it now. A start heard since the receipt, while
	// the transcript just read ends with this very turn and the agents are stopped, opened no turn (a list that arrived
	// late, a start told twice): the stretch it opened is closed by this turn too, and the judgment is made for it.
	stretch := func() time.Time {
		s.tasks.mu.Lock()
		work, started := s.tasks.working[t.ID]
		if !started {
			work = e.Work // the stretch the receipt closed, as the manager before knew it
			s.tasks.working[t.ID] = work
		}
		s.tasks.mu.Unlock()
		if work.After(e.Work) {
			b.mu.Lock()
			if cur, ok := b.doc.Turns[t.ID]; ok && cur.Key == e.Key && cur.Session == e.Session && !cur.Work.Equal(work) {
				cur.Work = work.UTC()
				cur.JudgeFailures, cur.JudgeError = 0, "" // a new stretch gets the full service-failure retry budget
				b.doc.Turns[t.ID] = cur
				s.saveTurnsLocked(ctx)
			}
			b.mu.Unlock()
		}
		return work
	}
	if serviceRetry {
		s.autoFinishTaskRetry(t, stretch(), true)
		if now, ok := s.turnOf(ctx, t.ID); ok && now.Judged != nil {
			return true
		}
		return false // a failed judgment call is retried by the sweep, later each time
	}
	if tries <= turnJudgeTries {
		s.autoFinishTask(t, stretch(), true)
		if now, ok := s.turnOf(ctx, t.ID); ok && now.Judged != nil {
			return true
		}
		if tries < turnJudgeTries {
			return false // asked again, later each time (watchTurn)
		}
	}
	s.logf("task %s: the judgment of its agent's turn did not land %d times: told unjudged", t.ID, turnJudgeTries)
	s.applyTaskDone(ctx, t, stretch(), true, taskDoneCheck{}, errors.New("the judgment did not land")) // for the stretch as it is now
	return true
}

// taskStartMissed is taskWorking for a start nobody heard, found by its turn's end (recoverTurn): the open task is
// taken to work from now. It never reopens a closed task: a turn found in a transcript is no word that someone asked
// for more. False when the task is closed or gone.
func (s *Service) taskStartMissed(ctx context.Context, id string) bool {
	s.tasks.completionMu.Lock()
	defer s.tasks.completionMu.Unlock()
	t, ok := s.todoNow(id)
	if !ok || t.DoneAt != nil {
		return false
	}
	s.taskWorks(ctx, t, time.Now())
	return true
}

// lifecycleReady rechecks transcript evidence in the same bounded recovery pool as the periodic supervisor.
func (s *Service) lifecycleReady(machine, session string) {
	s.inOrder(func() {
		ctx := context.Background()
		todo, ok := s.taskOf(ctx, machine, session)
		if !ok || todo.Supervision == nil {
			return
		}
		row, ok := s.nodeSession(machine, session)
		if !ok || !taskAgentSettled(row) {
			return
		}
		b := &s.tasks.turns
		b.mu.Lock()
		if !s.turnsLocked(ctx) {
			b.mu.Unlock()
			return
		}
		delete(b.looked, turnRecoveryKey{Todo: todo.ID, Machine: machine, Session: session})
		delete(b.closed, SessionRef{MachineID: machine, SessionID: session})
		if b.recovering[todo.ID] || len(b.recovering) >= turnRecoverMost {
			b.mu.Unlock()
			return
		}
		b.recovering[todo.ID] = true
		b.mu.Unlock()
		go func() {
			defer func() {
				b.mu.Lock()
				delete(b.recovering, todo.ID)
				b.mu.Unlock()
			}()
			s.recoverTurn(ctx, todo, row)
		}()
	})
}

// workerTurn selects an observed turn of a current worker, missing on older nodes.
func workerTurn(row proto.Session) *proto.TurnState {
	if row.Facets == nil {
		return nil
	}
	return row.Facets.Turn
}

// An inline first input can finish before session.start returns and the
// Manager links the worker. A reused session already has an earlier owner.
func (s *Service) assignedWorkerTurn(t Todo, machine string, row proto.Session) bool {
	turn := workerTurn(row)
	if turn == nil || turn.Open || turn.ID == "" {
		return true
	}
	if turn.StartedAt.Before(t.CreatedAt) || t.ReopenedAt != nil && turn.StartedAt.Before(*t.ReopenedAt) {
		return false
	}
	if t.HeldBy(machine, row.SessionID, turn.StartedAt) {
		return true
	}
	created := row.CreationID()
	if created != "" && created != t.ID {
		return false
	}
	if started := row.StartedAt(); created == "" && (!row.StartedByPersona || !started.IsZero() && started.Before(t.CreatedAt)) {
		return false
	}
	// Only a pre-link turn needs the history of this machine/session pair.
	links := s.todos.Read()
	defer links.Close()
	if links.ActiveOwner([2]string{machine, row.SessionID}) != t.ID {
		return false
	}
	for id, other := range links.Entries() {
		if id != t.ID && other.AgentAborted(machine, row.SessionID) {
			return false
		}
	}
	return true
}

func workerTurnFinished(row proto.Session) bool {
	return workerTurnFinishedAt(row, time.Now())
}

func workerTurnFinishedAt(row proto.Session, now time.Time) bool {
	if row.Status == proto.StatusInterrupted && row.TurnError != "" {
		row.Status = proto.StatusDone
	}
	return taskAgentSettledAt(row, now)
}

// workerTurnSettled also handles a worker in a group whose peers are still working.
func (s *Service) workerTurnSettled(ctx context.Context, machine string, row proto.Session) bool {
	return s.workerTurnSettledAt(ctx, machine, row, time.Now())
}

func (s *Service) workerTurnSettledAt(ctx context.Context, machine string, row proto.Session, at time.Time) bool {
	return s.workerTurnSettledAtNow(ctx, machine, row, at, time.Now())
}

func (s *Service) workerTurnSettledAtNow(ctx context.Context, machine string, row proto.Session, at, now time.Time) bool {
	if row.TurnInterrupted || !workerTurnFinishedAt(row, now) {
		return false
	}
	machine = s.canonical(machine)
	t, ok := s.openTodoOfAgent(machine, row.SessionID)
	if !ok || t.Supervision == nil || isTodoSupervisorTurn(t, machine, row.SessionID) || s.isTodoHelperSession(t, machine, row.SessionID) {
		return false
	}
	row.MachineID = machine
	key := s.workerTurnKey(t, row)
	if turn := workerTurn(row); turn == nil || turn.Open || turn.ID == "" {
		// Some runtimes keep the native turn open across idle stretches. A
		// report from this stretch and the idle row together prove completion.
		if _, ok := s.reportedTurn(t, row, key); !ok {
			return false
		}
	} else if !s.assignedWorkerTurn(t, machine, row) {
		return false
	}
	if s.completionChildrenRunning(machine, row) {
		return false
	}
	s.workerStopAt(ctx, t, row, key, row.LastText, false, at)
	return true
}

func (s *Service) workerStop(ctx context.Context, t Todo, row proto.Session, key, text string, early bool) {
	s.workerStopAt(ctx, t, row, key, text, early, time.Now())
}

func (s *Service) workerStopAt(ctx context.Context, t Todo, row proto.Session, key, text string, early bool, at time.Time) {
	if isTodoSupervisorTurn(t, s.canonical(row.MachineID), row.SessionID) || s.isTodoHelperSession(t, row.MachineID, row.SessionID) || t.Holds.Outside {
		return
	}
	if key == "" {
		key = s.workerTurnKey(t, row)
	}
	g := superviseSignal{Todo: t.ID, Machine: row.MachineID, Session: row.SessionID, Kind: sigWorkerStopped,
		Key: key, Detail: clipMiddle(strings.TrimSpace(text), 1200), EarlyReport: early, At: at, Members: true, WorkerTurn: s.workerCausalTurn(t, row)}
	if early { // its turn goes on: the report is its word on the task, what it says meanwhile is not
		g.Epoch, g.Detail, g.Whole = t.Supervision.Epoch(t), "", true
	}
	if !early && !turnmodel.NormalFinish(row) {
		g.Kind, g.FaultKind, g.Detail = sigWorkerFault, "turn_error", cmp.Or(row.TurnError, g.Detail)
		s.noteWorkerFault(t.ID, row.SessionID)
		g = s.routeFaultByClass(ctx, t, g, row)
	}
	if report, ok := s.reportedTurn(t, row, key); ok {
		g.ReportSaid, g.Evidence, g.ReportAt = report.Text, report.Evidence, report.At
		if g.Kind == sigWorkerStopped && !early {
			g.Key = report.Turn
		}
	}
	s.signal(g)
}

// reportedTurn binds a report to the Manager's work stretch even when the
// native turn loses its open-stretch suffix on close.
func (s *Service) reportedTurn(t Todo, row proto.Session, key string) (todorecord.DoneReport, bool) {
	// The native key below proves the turn independently of the node's wall clock.
	r, ok := t.FinishedBy(s.canonical(row.MachineID), row.SessionID, proto.Session{})
	return r, ok && !r.At.Before(s.taskStretch(t)) && supervision.SameWorkerTurn(r.Turn, key)
}

func (s *Service) rememberDoneReport(ctx context.Context, t Todo, g superviseSignal, others bool) {
	machine, session, now := s.canonical(g.Machine), g.Session, g.At
	// Keep the report on its own work stretch until the node lists this assignment.
	readWorker := func(task Todo) (proto.Session, bool) {
		row, live := s.session(ctx, machine, session)
		if !s.assignedWorkerTurn(task, machine, row) {
			return proto.Session{}, false
		}
		return row, live
	}
	row, live := readWorker(t)
	key := s.workerTurnKey(t, row)
	s.keepDoneReport(ctx, t, machine, session, todorecord.DoneReport{
		At: now.UTC(), Turn: key, Text: clip(g.Detail, 1200), Evidence: g.Evidence,
	})
	if live && !others && taskAgentSettled(row) && s.workerTurnSettled(ctx, machine, row) {
		return
	}
	// A worker that continues working after reporting can still require an
	// early review. A settled worker is handled by the session update itself.
	epoch := t.Supervision.Epoch(t)
	s.supervise.mu.Lock()
	after := s.supervise.afterFunc
	s.supervise.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	supervision.Schedule(after, supervision.ReportSettles, func() {
		current, open := s.openTodoOfAgent(machine, session)
		if !open || current.ID != t.ID || current.Supervision == nil || current.Supervision.Epoch(current) != epoch ||
			!current.Supervision.Control.Reported[s.sessionKey(machine, session)].At.Equal(now) {
			return
		}
		row, live := readWorker(current)
		if !live || row.PendingInteractions != 0 {
			return
		}
		if wakeKey, early, ok := supervision.DoneReportWake(s.workerTurnKey(current, row), key, now, taskAgentSettled(row), s.completionChildrenRunning(machine, row)); ok {
			row.MachineID = machine
			s.workerStop(ctx, current, row, wakeKey, row.LastText, early)
		}
	})
}

func (s *Service) workerTurnKey(t Todo, row proto.Session) string {
	s.tasks.mu.Lock()
	stretch, worked := s.tasks.working[t.ID]
	s.tasks.mu.Unlock()
	turnID, open := "", false
	if turn := workerTurn(row); turn != nil {
		turnID, open = turn.ID, turn.Open
	}
	return supervision.WorkerTurnKey(turnID, open, stretch, t.CreatedAt, worked)
}

// workerCausalTurn is the causal coordinate (supervision.CausalTurn) of the turn worker row of t is in or last ended.
func (s *Service) workerCausalTurn(t Todo, row proto.Session) string {
	return supervision.CausalTurn(workerTurn(row), s.taskStretch(t))
}

// reportCausalTurn is the causal coordinate of the turn machine's session is in as it reports on t, read off the row
// its node last listed: no node call on the report's path ("" when none is held).
func (s *Service) reportCausalTurn(_ context.Context, t Todo, machine, session string) string {
	if row, ok := s.rawNodeSession(s.canonical(machine), session); ok {
		return s.workerCausalTurn(t, row)
	}
	return ""
}

// reviewedWorker is t's one active Agent, as the row its node last listed has it (false: no single one, or not listed).
// It asks no node.
func (s *Service) reviewedWorker(t Todo) (proto.Session, bool) {
	a, found := workerAgent(t)
	row, listed := s.rawNodeSession(s.canonical(a.MachineID), a.SessionID)
	return row, found && a.Active() && listed && supervision.CountActive(t.Agents, func(b TodoAgent) bool {
		return b.Active() && !isTodoSupervisorRow(t, b) && !isTodoHelperRow(t, b, s.canonical)
	}) == 1
}

// reviewedTurn is the worker turn a verdict on t covers now: its reviewedWorker's session and causal coordinate, and
// whether a delivered signal told of that turn. Without that worker the verdict covers no stop, which is then told.
func (s *Service) reviewedTurn(_ context.Context, t Todo) supervision.Coverage {
	row, ok := s.reviewedWorker(t)
	if !ok {
		return supervision.Coverage{}
	}
	turn := s.workerCausalTurn(t, row)
	return supervision.Coverage{Session: row.SessionID, Turn: turn, Told: s.supervise.toldTurns.Turn(t.ID) == turn}
}

// verdictTurn is the worker turn supervisor Agent session by was last told of on t, beside the one its worker is in now.
func (s *Service) verdictTurn(t Todo, by string) supervision.VerdictTurn {
	v := supervision.VerdictTurn{Told: s.supervise.toldTurns.Last(t.ID)}
	if row, ok := s.reviewedWorker(t); ok {
		turn := workerTurn(row)
		v.Session, v.Current, v.Named = row.SessionID, s.workerCausalTurn(t, row), turn != nil && turn.ID != ""
		v.Working, v.Engine, v.Answered = row.Status == proto.StatusWorking, row.Agent, v.Told.AnsweredBy == by
	}
	return v
}

// noteVerdictTurn records what act of supervisor Agent session by on to-do id spoke of (supervision.VerdictTurnEvent).
func (s *Service) noteVerdictTurn(id, by, act string, v supervision.VerdictTurn) {
	s.workEvent("", "", supervision.VerdictTurnEvent, v.Detail(id, by, act))
	if v.Stale() {
		s.logf("supervise: %s of task %s by %s speaks of worker turn %s, and the worker is in %s", act, id, short(by), v.Told.Turn, v.Current)
	}
}

// routeFaultByClass sends turn_error fault g of t, whose error class (workerror.Class) a supervisor Agent cannot
// remedy, to the conversation above it (conversationAbove, read from the ledger and settings: no node call) instead
// of that Agent. A to-do no Agent supervises, and a transient or unknown class, keep their route.
func (s *Service) routeFaultByClass(ctx context.Context, t Todo, g superviseSignal, row proto.Session) superviseSignal {
	g = superviseSignal(supervision.StampChannel(supervision.Signal(g), row, workerror.TurnCode(row), time.Now())) // one outage, one message
	if _, dest, ok := s.supervisorRoute(g); ok && dest == taskleader.ToSupervisor && taskleader.RouteFault(workerror.Class(row.TurnErrorKind, g.Detail)) == taskleader.ToMain {
		if to := s.conversationAbove(ctx, t); to != "" {
			g.To, g.SupervisorUp = to, true
		}
	}
	return g
}

// A matching report proves its own turn across an inventory gap. An error
// means the turn is unobserved, so the digest still owes a decision.
func (s *Service) workerSignalCurrent(ctx context.Context, t Todo, g superviseSignal) (bool, error) {
	if g.Session == "" {
		return true, nil
	}
	row, ok, err := s.sessionNow(ctx, g.Machine, g.Session)
	turnID := ""
	if turn := workerTurn(row); turn != nil {
		// A node's clock can run ahead of the Manager. A matching causal
		// turn anchors a fresh stop even when its reported start is later.
		if !turn.StartedAt.IsZero() && !s.assignedWorkerTurn(t, g.Machine, row) ||
			!g.At.IsZero() && turn.StartedAt.After(g.At) && g.WorkerTurn != s.workerCausalTurn(t, row) {
			return false, nil
		}
		turnID = turn.ID
	}
	if ok && !supervision.MatchWorkerTurn(g.Key, turnID, s.taskStretch(t), g.At) {
		return false, nil
	}
	if errors.Is(err, ErrNoDevice) {
		err = nil // the machine is known to be gone
	}
	if g.Kind == sigWorkerStopped && (!ok || row.Status == proto.StatusOffline || row.Status == proto.StatusInterrupted) {
		r, finished := t.FinishedBy(g.Machine, g.Session, row)
		if finished && supervision.SameWorkerTurn(g.Key, r.Turn) {
			return row.PendingInteractions == 0, nil
		}
		return false, err
	}
	if !ok {
		return false, err
	}
	if g.EarlyReport {
		return row.PendingInteractions == 0, nil
	}
	return workerTurnFinished(row) && !s.completionChildrenRunning(g.Machine, row), nil
}

// stoppedToWait reports whether stop g is only the end of the turn in which its worker asked the one question open on t,
// which its supervisor has passed on since, to the owner or to the conversation above it: the supervisor knows the
// question, and the answer wakes it. A worker that reported its work done too, or went on with it (ReportSettles), has
// more to say, and a stop that comes after the answer is told like any other.
func (s *Service) stoppedToWait(ctx context.Context, t Todo, g superviseSignal) bool {
	inputs := t.Supervision.Control.Inputs
	in, asked := inputs[s.sessionKey(g.Machine, g.Session)]
	if !asked || len(inputs) > 1 || g.ReportSaid != "" || len(g.Evidence) != 0 || !g.ReportAt.IsZero() || !supervision.SameNativeTurn(in.Turn, g.WorkerTurn) ||
		g.At.Sub(in.At) >= supervision.ReportSettles {
		return false
	}
	if above, _ := openTodoEscalation(t); above != nil {
		return above.At.After(in.At)
	}
	// a card is Main's: its answer wakes no supervisor Agent
	return !s.isLeaderRef(t.Supervision.Supervisor) && s.decisions.AskedSince(ctx, t.ID, in.At, g.At)
}

func (s *Service) workerTurnFault(ctx context.Context, t Todo, machine, session, detail string) {
	if isTodoSupervisorTurn(t, s.canonical(machine), session) || s.isTodoHelperSession(t, machine, session) {
		return
	}
	row, ok := s.session(ctx, machine, session)
	if !ok {
		return
	}
	s.noteWorkerFault(t.ID, session)
	s.signal(s.routeFaultByClass(ctx, t, superviseSignal{Todo: t.ID, Machine: machine, Session: session, Kind: sigWorkerFault,
		Key: s.workerTurnKey(t, row), FaultKind: "turn_error", Detail: detail, Members: true, WorkerTurn: s.workerCausalTurn(t, row)}, row))
}

var checkKey = supervision.CheckKey

func (s *Service) cancelCheck(ctx context.Context, g superviseSignal) {
	s.supervise.writeMu.Lock()
	defer s.supervise.writeMu.Unlock()
	t, ok := s.todoNow(g.Todo)
	if !ok || t.DoneAt != nil || t.Supervision == nil || !g.currentEpoch(t) {
		return
	}
	v := t.Supervision
	key := g.Key
	if g.Kind == sigCheckDue && v.NextCheckAt != nil && supervisionCheckKey(v, t) == g.Key {
		key = checkKey(*v.NextCheckAt)
	}
	if g.Kind != sigCheckDue && supervision.Quiescent(v.ControlPhaseFor(t)) || !supervision.CanCancelCheck(g.Kind, key, v.NextCheckAt, v.UpdatedAt, g.At) {
		return
	}
	v.NextCheckAt, v.CheckNote = nil, ""
	v.Control.Advance(v.Epoch(t), time.Now())
	if err := s.persistSupervision(ctx, v.Row(t.ID)); err != nil {
		s.logf("task %s: clear next check: %v", t.ID, err)
		return
	}
	todoEdit := s.todos.Edit()
	if current := todoEdit.Item(t.ID); current != nil && current.Supervision != nil {
		current.Supervision.NextCheckAt, current.Supervision.CheckNote = nil, ""
		current.Supervision.Control = v.Control
	}
	todoEdit.Close()
	s.todosPushSoon()
}

// consumeDueChecks: signals were delivered to their supervisor. A check they supersede is cleared, and the worker turn
// they tell of is remembered for the verdict that follows (reviewedTurn).
func (s *Service) consumeDueChecks(ctx context.Context, signals []superviseSignal) {
	for _, g := range signals {
		s.supervise.toldTurns.Note(supervision.Signal(g))
		if supervision.SignalConsumesCheck(g.Kind) {
			s.cancelCheck(ctx, g)
		}
	}
}
