package supervision

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type Run = todorecord.Run
type WorkerAnswer = todorecord.WorkerAnswer
type WorkerInput = todorecord.WorkerInput

const historyLimit = 50

// KeepRun adds a completed turn to an oldest-first history of at most 50 unique runs. Two supervisors on one computer can
// begin within the same list, which gives both turns one time.
func KeepRun(history []Run, run Run) []Run {
	if i := slices.IndexFunc(history, func(r Run) bool {
		return r.At.Equal(run.At) && (r.Actor == run.Actor || r.Actor == "" || run.Actor == "")
	}); i >= 0 {
		history = slices.Clone(history)
		history[i].Signals = MergeSignals(history[i].Signals, run.Signals)
		if history[i].Summary.Action == "" || history[i].Summary.Action == NoEffect && run.Summary.Action != "" {
			history[i].Summary = run.Summary
		}
		history[i].Actor, history[i].Look = cmp.Or(history[i].Actor, run.Actor), cmp.Or(run.Look, history[i].Look)
		return history
	}
	history = append(slices.Clone(history), run)
	slices.SortFunc(history, func(a, b Run) int { return a.At.Compare(b.At) })
	return slices.Clone(history[max(0, len(history)-historyLimit):])
}

// KeepAnswer retains the same depth of answer history as run history, independently of turn boundaries.
func KeepAnswer(history []WorkerAnswer, answer WorkerAnswer) []WorkerAnswer {
	return append(slices.Clone(history[max(0, len(history)+1-historyLimit):]), answer)
}

// Targets records why this delivery woke the supervisor for each affected task.
type Targets map[string][]string

// HoldIDs preserves the old conversation-wide push hold for a legacy digest with no structured targets.
func (t Targets) HoldIDs() []string {
	if len(t) == 0 {
		return []string{""}
	}
	return slices.Sorted(maps.Keys(t))
}

func (t Targets) Add(id, signal string) { t[id] = MergeSignals(t[id], []string{signal}) }

// AddSignal records a signal of kind about to-do id as a reason of this delivery, with "spec_updated" beside it when the
// supervisor has not read the to-do's latest specification. A piece's signal is a run of the piece alone: its request
// did nothing, and its circuit breaker counts only its own runs.
func (t Targets) AddSignal(id, kind string, specUpdated bool) {
	t.Add(id, kind)
	if specUpdated {
		t.Add(id, "spec_updated")
	}
}

func MergeSignals(base, more []string) []string {
	out := slices.Clone(base)
	for _, signal := range more {
		if signal != "" && !slices.Contains(out, signal) {
			out = append(out, signal)
		}
	}
	return out
}

type runTargetsKey struct{}

func WithRunTargets(ctx context.Context, targets Targets) context.Context {
	return context.WithValue(ctx, runTargetsKey{}, targets)
}

func RunTargets(ctx context.Context) Targets {
	targets, _ := ctx.Value(runTargetsKey{}).(Targets)
	return targets
}

type RunUpdate struct {
	Targets  Targets
	Run      Run
	Finished bool
	EndedAt  time.Time
	Source   string
	// Effects are the deterministic effects the run had on each target to-do (RunBook.NoteEffect), and Looks the next
	// look it set at each (RunBook.NoteLook).
	Effects map[string][]RunEffect
	Looks   map[string]todorecord.Look
}

// Apply updates one task's ledger. Running cues are transient, and finished runs keep their cues in the history.
func (u RunUpdate) Apply(id string, history *[]Run, at **time.Time, signals *[]string) bool {
	run := u.Run
	run.Signals = u.Targets[id]
	if look, ok := u.Looks[id]; ok {
		run.Look = &look
	}
	if u.Finished {
		if *at != nil && (*at).Equal(run.At) {
			*at, *signals = nil, nil
		}
		*history = KeepRun(*history, run)
		return true
	}
	if (*at != nil && run.At.Before(**at)) || slices.ContainsFunc(*history, func(r Run) bool { return r.At.Equal(run.At) }) {
		return false
	}
	if *at == nil || run.At.After(**at) {
		*at, *signals = &run.At, nil
	}
	*signals = MergeSignals(*signals, run.Signals)
	return true
}

type runDelivery struct {
	targets    Targets
	receipts   map[string][]DeliveryReceipt
	effects    map[string][]RunEffect
	looks      map[string]todorecord.Look
	deliveryID string
	applied    bool
	accepted   bool
	started    time.Time
	ended      time.Time
}

func (d *runDelivery) update(key string) RunUpdate {
	if !d.accepted || d.started.IsZero() {
		return RunUpdate{}
	}
	u := RunUpdate{Targets: d.targets, Run: Run{At: d.started, Actor: key}, Source: key, EndedAt: d.ended, Effects: maps.Clone(d.effects), Looks: maps.Clone(d.looks)}
	if u.Finished = !d.ended.IsZero(); u.Finished {
		u.Run.DurationMs = max(0, d.ended.Sub(d.started).Milliseconds())
	}
	return u
}

type runSession struct {
	waiting, running []*runDelivery
}

// RunBook associates real deliveries with the native turn they open. An RPC reply can
// arrive after a start or even an end, so the attempt is registered before dispatch.
type RunBook struct {
	mu       sync.Mutex
	sessions map[string]*runSession
	open     map[string]bool // session keys with an observed running turn
}

func (b *RunBook) Offer(key string, targets Targets) func(bool) RunUpdate {
	return b.OfferDelivery(key, targets, nil)
}

func (b *RunBook) OfferDelivery(key string, targets Targets, receipts map[string][]DeliveryReceipt) func(bool) RunUpdate {
	return b.OfferTurn(key, targets, receipts, false, time.Time{})
}

// OfferTurn registers a delivery into session key. A delivery into its running turn (midTurn) is no new turn: it
// joins the run of that turn when the turn is a supervision run, and otherwise starts a run at, so a review the turn
// writes after it falls inside that run. Any other delivery becomes a run at the next observed turn start.
func (b *RunBook) OfferTurn(key string, targets Targets, receipts map[string][]DeliveryReceipt, midTurn bool, at time.Time) func(bool) RunUpdate {
	d := &runDelivery{targets: targets, receipts: receipts, deliveryID: batchID(receipts)}
	b.mu.Lock()
	if b.sessions == nil {
		b.sessions = map[string]*runSession{}
	}
	s := b.sessions[key]
	if s == nil {
		s = &runSession{}
		b.sessions[key] = s
	}
	if midTurn && b.open[key] {
		d.started = at.UTC()
		if len(s.running) > 0 {
			d.started = s.running[0].started
		}
		s.running = append(s.running, d)
	} else {
		s.waiting = append(s.waiting, d)
	}
	b.mu.Unlock()
	return func(accepted bool) RunUpdate {
		b.mu.Lock()
		defer b.mu.Unlock()
		d.accepted = accepted || d.applied
		if !d.accepted && b.sessions[key] == s {
			s.waiting = slices.DeleteFunc(s.waiting, func(item *runDelivery) bool { return item == d })
			s.running = slices.DeleteFunc(s.running, func(item *runDelivery) bool { return item == d })
			if len(s.waiting)+len(s.running) == 0 {
				delete(b.sessions, key)
			}
		}
		return d.update(key)
	}
}

func (b *RunBook) Started(key string, at time.Time) []RunUpdate {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open == nil {
		b.open = map[string]bool{}
	}
	b.open[key] = true
	s := b.sessions[key]
	if s == nil || len(s.running) > 0 {
		return nil
	}
	s.running, s.waiting = s.waiting, nil
	var updates []RunUpdate
	for _, d := range s.running {
		d.started = at.UTC()
		if d.accepted {
			updates = append(updates, d.update(key))
		}
	}
	return updates
}

func (b *RunBook) Ended(key string, at time.Time) []RunUpdate {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.open, key)
	s := b.sessions[key]
	if s == nil {
		return nil
	}
	var updates []RunUpdate
	for _, d := range s.running {
		d.ended = at
		if d.accepted {
			updates = append(updates, d.update(key))
		}
	}
	s.running = nil
	if len(s.waiting) == 0 {
		delete(b.sessions, key)
	}
	return updates
}

// Supervising includes deliveries joining an owner turn without a push hold.
func (b *RunBook) Supervising(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[key]
	return s != nil && (len(s.running) != 0 || len(s.waiting) != 0)
}

// AppliedReceipts returns the receipts that belong to the currently observed run.
func (b *RunBook) AppliedReceipts(key, todo string) []DeliveryReceipt {
	b.mu.Lock()
	defer b.mu.Unlock()
	var receipts []DeliveryReceipt
	if s := b.sessions[key]; s != nil {
		for _, set := range [][]*runDelivery{s.waiting, s.running} {
			for _, d := range set {
				if d.applied {
					receipts = append(receipts, d.receipts[todo]...)
				}
			}
		}
	}
	return receipts
}

// NativeApplied records the exact identity echoed on the native turn boundary.
func (b *RunBook) NativeApplied(key, message string) (found bool) {
	if message == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sessions[key]; s != nil {
		for _, set := range [][]*runDelivery{s.waiting, s.running} {
			for _, d := range set {
				if d.deliveryID == message || d.deliveryID != "" && "segment-once:"+d.deliveryID == message {
					d.applied = true
					found = true
				}
			}
		}
	}
	return found
}

// NoteEffect records effect, made at at on to-do todo by the supervisor in session, on each running supervision run
// of that session that targets todo. An effect outside a run is no run's.
func (b *RunBook) NoteEffect(session, todo string, effect RunSummary, at time.Time) {
	b.eachRunning(session, todo, func(d *runDelivery) {
		if d.effects == nil {
			d.effects = map[string][]RunEffect{}
		}
		d.effects[todo] = append(d.effects[todo], RunEffect{RunSummary: effect, At: at.UTC()})
	})
}

// NoteLook records the next look the supervisor in session set at to-do todo on the same runs; the last one stands.
func (b *RunBook) NoteLook(session, todo string, look todorecord.Look) {
	b.eachRunning(session, todo, func(d *runDelivery) {
		if d.looks == nil {
			d.looks = map[string]todorecord.Look{}
		}
		d.looks[todo] = todorecord.Look{Says: look.Says, Until: look.Until.UTC()}
	})
}

func (b *RunBook) eachRunning(session, todo string, note func(*runDelivery)) {
	if session == "" || todo == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, s := range b.sessions {
		if _, of, _ := strings.Cut(key, "/"); of != session {
			continue
		}
		for _, d := range s.running {
			if _, target := d.targets[todo]; target {
				note(d)
			}
		}
	}
}
