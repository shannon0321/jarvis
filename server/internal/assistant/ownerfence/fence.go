// Package ownerfence orders owner input and supervisory actions on managed sessions.
package ownerfence

import (
	"slices"
	"sync"
	"time"
)

type Ref struct{ Machine, Session string }

type Input struct {
	Seq         uint64
	At          time.Time
	Text        string
	ClientMsgID string
	RelayOf     uint64 // the owner input in main this write relays
	ByOwner     bool
}

// Book owns the manager's input and observation watermarks. A zero Book is ready to use.
type Book struct {
	answers  map[answerKey]Answer
	mu       sync.Mutex
	seq      uint64
	inputs   map[Ref]Input
	direct   map[Ref]Direct // the owner's last words typed into, or the last answer to a card of, the session themselves
	observed map[Ref]map[Ref]uint64
	open     func(Ref) bool      // whether a session still works for an open to-do (nil: every one does)
	redact   func(string) string // what is done to the owner's words before the book keeps them (nil: nothing)
}

// Redactor sets what the book does to every owner text it keeps (secrets left out, clipped). Call it before b is used.
func (b *Book) Redactor(f func(string) string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.redact = f
}

// Direct is what the owner last gave a session themselves.
type Direct struct {
	At   time.Time
	Text string
}

func (b *Book) record(target Ref, input Input) Input {
	if b.inputs == nil {
		b.inputs = make(map[Ref]Input)
	}
	if b.redact != nil {
		input.Text = b.redact(input.Text)
	}
	b.seq++
	input.Seq = b.seq
	b.inputs[target] = input
	if input.ByOwner && input.RelayOf == 0 {
		if b.direct == nil {
			b.direct = make(map[Ref]Direct)
		}
		b.direct[target] = Direct{At: input.At, Text: input.Text}
	}
	b.prune(time.Now())
	return input
}

// LastDirect is when the owner last gave target input of their own (not one relayed from the main conversation) within
// Window, which is the archive guard's view of it; zero when this manager has seen none.
func (b *Book) LastDirect(target Ref) time.Time {
	if d := b.LastDirectInput(target); time.Since(d.At) <= Window {
		return d.At
	}
	return time.Time{}
}

// LastDirectInput is the owner's last input of their own to target, with its words (clipped as recorded), for as long as
// the fence keeps it.
func (b *Book) LastDirectInput(target Ref) Direct {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.direct[target]
}

func (b *Book) Record(target Ref, input Input) Input {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.record(target, input)
}

func (b *Book) Latest(target Ref) Input {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inputs[target]
}

// Observe records exactly the input shown to the supervisor. An input that arrives while the result is being built
// still compares newer. Concurrent reads completing out of order cannot roll back an observation.
func (b *Book) Observe(supervisor, target Ref, input Input) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.observe(supervisor, target, input.Seq)
}

func (b *Book) observe(supervisor, target Ref, seq uint64) {
	if seq <= b.observed[supervisor][target] {
		return
	}
	if b.observed == nil {
		b.observed = make(map[Ref]map[Ref]uint64)
	}
	if b.observed[supervisor] == nil {
		b.observed[supervisor] = make(map[Ref]uint64)
	}
	b.observed[supervisor][target] = seq
}

type Action struct {
	Supervisor, Target Ref
	Observed           uint64
	StartedAt          time.Time
	// Owner is the input verified in the main conversation's current transcript.
	Owner Input
}

func (b *Book) Action(supervisor, target Ref, askedAt ...time.Time) Action {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := Action{Supervisor: supervisor, Target: target, Observed: b.observed[supervisor][target]}
	// An explicitly addressed card opened after the latest input is a new question. Its answer does not advance
	// the supervisor's general-purpose observation of the worker.
	if len(askedAt) > 0 {
		if input := b.inputs[target]; !input.At.After(askedAt[0]) {
			a.Observed = max(a.Observed, input.Seq)
		}
	}
	return a
}

func (b *Book) Check(a Action) Input {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.check(a)
}

func (b *Book) check(a Action) Input {
	cur := b.inputs[a.Target]
	if cur.Seq > max(a.Observed, a.Owner.Seq) && (cur.RelayOf == 0 || cur.RelayOf != a.Owner.Seq) {
		return cur
	}
	return Input{}
}

// Admit is the linearization point before delivery. An instruction expressly relayed from the owner's main turn
// advances the worker's watermark and spends that authority for this call's competing supervisors.
func (b *Book) Admit(a Action, relayed Input) Input {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur := b.check(a); cur.Seq != 0 {
		return cur
	}
	if relayed.Text != "" {
		input := b.record(a.Target, relayed)
		b.observe(a.Supervisor, a.Target, input.Seq)
	}
	return Input{}
}

const (
	Window  = 24 * time.Hour
	MaxKept = 256
)

func (b *Book) SetOpenTask(open func(Ref) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.open = open
}

func (b *Book) prune(now time.Time) {
	keeps := func(ref Ref, at time.Time) bool { return now.Sub(at) <= Window || b.open == nil || b.open(ref) }
	for ref, in := range b.inputs {
		if !keeps(ref, in.At) {
			delete(b.inputs, ref)
		}
	}
	for ref, d := range b.direct {
		if !keeps(ref, d.At) {
			delete(b.direct, ref)
		}
	}
	for sup, targets := range b.observed {
		for target := range targets {
			if _, ok := b.inputs[target]; !ok {
				delete(targets, target)
			}
		}
		if len(targets) == 0 {
			delete(b.observed, sup)
		}
	}
	bound(b.inputs, func(in Input) time.Time { return in.At })
	bound(b.direct, func(d Direct) time.Time { return d.At })
}

// bound keeps the MaxKept newest entries of m.
func bound[V any](m map[Ref]V, at func(V) time.Time) {
	if len(m) <= MaxKept {
		return
	}
	refs := make([]Ref, 0, len(m))
	for ref := range m {
		refs = append(refs, ref)
	}
	slices.SortFunc(refs, func(x, y Ref) int { return at(m[y]).Compare(at(m[x])) })
	for _, ref := range refs[MaxKept:] {
		delete(m, ref)
	}
}

// snapshot is the maps as documents. Under the mutex.

// Answer links an ordinary worker's queued supervisor reply to its native
// message. The caller rechecks the current question when the receipt arrives.
type Answer struct {
	Action Action
	Text   string
}

type answerKey struct {
	target Ref
	client string
}

func (b *Book) OfferAnswer(a Action, client, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.answers == nil {
		b.answers = map[answerKey]Answer{}
	}
	b.answers[answerKey{a.Target, client}] = Answer{a, text}
}

func (b *Book) TakeAnswer(target Ref, client string) (Answer, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := answerKey{target, client}
	a, ok := b.answers[key]
	delete(b.answers, key)
	return a, ok
}
