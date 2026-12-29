// Package turnctx keeps, for each conversation, the turn it is on and what started it: the owner's own message, or a
// message Persona put there (a supervision round's, a scheduled run's, another conversation's relay, a wake-up, a
// notice). A tool reads it instead of asking the model who asked (RFC tool-contract-simplification §4.2): a turn the
// owner started may start work at once, and its words and attachments are the owner's; any other turn's are not.
//
// Each input is recorded as it goes to its computer (Delivered), with its intent id: the app's client_msg_id for the
// owner's message, the id Persona gave its own message (proto.MessageSource.TurnID). A turn begins when the
// conversation is seen working (Started) and takes the inputs that came since the turn before ended; an input that
// comes while a turn runs joins it (the runtimes read a message that comes mid-turn at the next tool boundary), and one
// that comes into a turn that has none is what started it. One input of the owner's makes the whole turn the owner's. A
// turn that starts with nothing new, within Grace of the end of the turn before, takes the inputs that came during that
// turn's last LateWindow: those the model had no tool boundary left to read. An input that did not go in is taken out
// again (Refused). The book is in memory only:
// after a restart a running turn is unknown until the next one, and a tool that needs the owner's word treats it as
// not given. The Manager separately persists causal lineage at input and turn boundaries.
package turnctx

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

type ctxKey struct{}

// With is ctx carrying the turn a tool call is made in.
func With(ctx context.Context, t TurnContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, t)
}

// From is the turn ctx carries; false when the call is no tool call of a conversation's, or its turn is unknown.
func From(ctx context.Context) (TurnContext, bool) {
	t, ok := ctx.Value(ctxKey{}).(TurnContext)
	return t, ok
}

// OwnerTurn: ctx is a tool call made in a turn the owner's own message started.
func OwnerTurn(ctx context.Context) bool {
	t, ok := From(ctx)
	return ok && t.ByOwner()
}

// Origin is what started a turn.
type Origin string

// The origins.
const (
	Owner       Origin = "owner"       // the owner's own message in this conversation
	Rollover    Origin = "rollover"    // a private handoff brief
	Supervision Origin = "supervision" // a supervision round's message
	Schedule    Origin = "schedule"    // a scheduled run or follow-up
	Relay       Origin = "relay"       // another conversation's message
	Wake        Origin = "wake"        // Persona continuing earlier work (a wake-up, a usage limit that reset)
	System      Origin = "system"      // any other message of Persona's (a task's notice, a meeting's batch)
)

// KindDecision is the kind of an input that brings the owner's answer to a decision into a conversation.
const KindDecision = "decision"

// LateWindow is how long before a turn's end an input may have come too late for that turn to read it.
const LateWindow = 30 * time.Second

// Grace is how long after its end a turn still answers for a tool call that raced the end.
const Grace = 10 * time.Second

// StartsWithin is how long an accepted input may wait for the turn it starts: resuming a stopped conversation takes a while.
const StartsWithin = 5 * time.Minute

// Keep is how long a conversation nobody sends to or hears from is remembered.
const Keep = 24 * time.Hour

// inputsMost bounds the inputs one turn keeps (the first one, the owner's ones and the latest others).
const inputsMost = 32

// OwnerInput is one message of the owner's: written in this conversation, or another conversation's relay carrying
// the owner's own words as the hub verified them (Conversation is where the owner wrote them, Via those that passed
// them on).
type OwnerInput struct {
	MessageID    string // the app's client_msg_id
	Text         string
	At           time.Time
	Conversation string
	Via          []string
}

// Input is one input accepted into a conversation.
type Input struct {
	ID     string // intent id: the owner's client_msg_id, or the id Persona gave its own message
	Origin Origin
	Kind   string      // the message source's kind (proto.MessageSource), "" for the owner's own message
	Title  string      // what sent a message of Persona's (a routine's or a conversation's title), for the owner to read
	Owner  *OwnerInput // set when Origin is Owner
	At     time.Time   // when it was accepted (Delivered sets it)

	ScheduleRunID string // the scheduler's run that supplied this input
}

// TurnContext is the turn a conversation is on.
type TurnContext struct {
	Conversation string
	TurnID       string       // the intent id of the turn's first input
	Origin       Origin       // Owner when any input of the turn is the owner's, else the first input's
	Starter      Origin       // the first input's: who started the turn, whoever spoke during it
	Kind         string       // the source kind of the turn's first input ("" when the owner's own message started it)
	Title        string       // the title of the input that started a turn the owner did not start
	Owner        []OwnerInput // the owner's messages in this turn, oldest first
	Decided      bool         // an answer of the owner's to a decision is among its inputs, whatever started it
	Started      time.Time
	Running      bool

	ScheduleRunID string // the scheduler's run that started the turn
}

// ByOwner: the owner's own message is in this turn.
func (t TurnContext) ByOwner() bool { return t.Origin == Owner }

// OwnerText is the owner's words in this turn, one message after another.
func (t TurnContext) OwnerText() string {
	parts := make([]string, 0, len(t.Owner))
	for _, o := range t.Owner {
		if s := strings.TrimSpace(o.Text); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

type conversation struct {
	pending []Input // inputs since the last turn ended, not yet in a turn
	late    []Input // inputs that came while the last turn ran, kept for a turn that starts with nothing new
	turn    *TurnContext
	inputs  []Input // the current (or last) turn's inputs
	ended   time.Time
	seen    time.Time
	board   boardState // what it was told of Main's board (board.go)
}

// Book is the turns, by conversation key. A zero Book is ready to use and reads time.Now.
type Book struct {
	mu    sync.Mutex
	convs map[string]*conversation
	now   func() time.Time
}

// New is an empty book reading time from now (nil: time.Now).
func New(now func() time.Time) *Book {
	if now == nil {
		now = time.Now
	}
	return &Book{convs: map[string]*conversation{}, now: now}
}

func (b *Book) clock() time.Time {
	if b.now == nil {
		return time.Now()
	}
	return b.now()
}

func (b *Book) conv(key string) *conversation {
	now := b.clock()
	if b.convs == nil {
		b.convs = map[string]*conversation{}
	}
	for k, c := range b.convs {
		if now.Sub(c.seen) > Keep {
			delete(b.convs, k)
		}
	}
	c, ok := b.convs[key]
	if !ok {
		c = &conversation{}
		b.convs[key] = c
	}
	c.seen = now
	return c
}

// Delivered: input in went into conversation key. It joins the turn that runs there, else it waits for the next one.
// False: it was counted already, or nothing keeps it.
func (b *Book) Delivered(key string, in Input) bool {
	if b == nil || key == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.conv(key)
	in.At = b.clock()
	if in.Owner != nil && in.Owner.At.IsZero() {
		owner := *in.Owner
		owner.At = in.At
		in.Owner = &owner
	}
	if in.ID != "" && (seen(c.inputs, in.ID) && c.turn != nil && c.turn.Running || seen(c.pending, in.ID)) {
		return false // a retry of a send already counted
	}
	if c.turn != nil && c.turn.Running {
		// The first input of a turn that has none started it and was read: the turn was seen to run before the input was
		// noted. One that joins a turn may come too late for that turn to read it.
		if len(c.inputs) > 0 {
			c.late = keepInputs(append(c.late, in))
		}
		c.inputs = keepInputs(append(c.inputs, in))
		*c.turn = contextOf(key, c.inputs, c.turn.Started, true)
		return true
	}
	c.pending = keepInputs(append(c.pending, in))
	return true
}

// Refused: input id, accepted into conversation key, did not go in. No turn has it, and none takes it.
func (b *Book) Refused(key, id string) {
	if b == nil || id == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.convs[key]
	if c == nil {
		return
	}
	is := func(in Input) bool { return in.ID == id }
	c.pending, c.late = slices.DeleteFunc(c.pending, is), slices.DeleteFunc(c.late, is)
	if c.turn != nil && slices.ContainsFunc(c.inputs, is) {
		c.inputs = slices.DeleteFunc(c.inputs, is)
		*c.turn = contextOf(key, c.inputs, c.turn.Started, c.turn.Running)
	}
}

// Started: conversation key began a new turn. It takes the inputs that came since the turn before ended, or when none
// did and it begins within Grace of that end, those that came in that turn's last LateWindow. A turn still running is
// taken for ended now: its end was missed, and a turn that never ends must not lend its origin to the ones after it.
func (b *Book) Started(key string) { b.ObserveStart(key, true) }

// ObserveStart returns the new turn for the visibility ledger. An initial or
// reconnected working snapshot may describe the same turn, including all its inputs.
func (b *Book) ObserveStart(key string, newTurn bool) (TurnContext, bool) {
	if b == nil || key == "" {
		return TurnContext{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.conv(key)
	now := b.clock()
	if c.turn != nil && c.turn.Running {
		if !newTurn {
			return TurnContext{}, false
		}
		c.turn.Running, c.ended = false, now
	}
	inputs := c.next(now)
	c.pending, c.late, c.inputs = nil, nil, inputs
	t := contextOf(key, inputs, now, true)
	c.turn = &t
	return t, true
}

// next are the inputs a turn that starts at now takes: those that wait for one, else, when it begins within Grace of
// the end of the turn before, those that came too late for that one to read.
func (c *conversation) next(now time.Time) []Input {
	if len(c.pending) > 0 {
		return c.pending
	}
	if c.ended.IsZero() || now.Sub(c.ended) > Grace {
		return nil
	}
	var late []Input
	for _, in := range c.late {
		if c.ended.Sub(in.At) <= LateWindow {
			late = append(late, in)
		}
	}
	return late
}

// Ended: conversation key's turn ended.
func (b *Book) Ended(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.conv(key)
	if c.turn == nil || !c.turn.Running {
		return
	}
	c.turn.Running = false
	c.ended = b.clock()
}

// Current is the turn conversation key is on: the one running, the one about to start (inputs accepted, the working
// state not seen yet), or one that ended moments ago; false when none is known.
func (b *Book) Current(key string) (TurnContext, bool) {
	if b == nil || key == "" {
		return TurnContext{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.convs[key]
	if !ok {
		return TurnContext{}, false
	}
	now := b.clock()
	switch {
	case c.turn != nil && c.turn.Running:
		return *c.turn, true
	case len(c.pending) > 0:
		return contextOf(key, c.pending, now, false), true
	case c.turn != nil && now.Sub(c.ended) <= Grace:
		return *c.turn, true
	}
	return TurnContext{}, false
}

// Unanswered is a message of the owner's that a conversation has yet to answer. Until: when it no longer counts as one
// if no turn has taken it by then; zero while a turn runs with it.
type Unanswered struct {
	OwnerInput
	Until time.Time
}

// Unanswered are the owner's messages conversation key has yet to answer: those of the turn that runs, else those the
// next one takes.
func (b *Book) Unanswered(key string) []Unanswered {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.convs[key]
	if c == nil {
		return nil
	}
	running := c.turn != nil && c.turn.Running
	inputs := c.inputs
	if !running {
		inputs = c.next(b.clock())
	}
	var out []Unanswered
	for _, in := range inputs {
		if in.Owner == nil {
			continue
		}
		m := Unanswered{OwnerInput: *in.Owner}
		if !running {
			m.Until = in.At.Add(StartsWithin)
			if len(c.pending) == 0 { // it came as the turn before ended, which may have read it
				m.Until = c.ended.Add(Grace)
			}
		}
		out = append(out, m)
	}
	return out
}

func seen(inputs []Input, id string) bool {
	for _, in := range inputs {
		if in.ID == id {
			return true
		}
	}
	return false
}

// contextOf is the turn of conversation key made of inputs, started at started.
func contextOf(key string, inputs []Input, started time.Time, running bool) TurnContext {
	t := TurnContext{Conversation: key, Started: started, Running: running}
	for i, in := range inputs {
		if i == 0 {
			t.TurnID, t.Origin, t.Starter, t.Kind, t.Title = in.ID, in.Origin, in.Origin, in.Kind, in.Title
			t.ScheduleRunID = in.ScheduleRunID
		}
		t.Decided = t.Decided || in.Kind == KindDecision
		if in.Origin == Owner {
			t.Origin = Owner
			if in.Owner != nil {
				t.Owner = append(t.Owner, *in.Owner)
			}
		}
	}
	return t
}

// keepInputs bounds a turn's inputs: the first one, every one of the owner's, and the latest others.
func keepInputs(inputs []Input) []Input {
	if len(inputs) <= inputsMost {
		return inputs
	}
	out := []Input{inputs[0]}
	others := 0
	for i := len(inputs) - 1; i > 0; i-- {
		if inputs[i].Origin == Owner || others < inputsMost/2 {
			out = append(out, inputs[i])
			if inputs[i].Origin != Owner {
				others++
			}
		}
	}
	for i, j := 1, len(out)-1; i < j; i, j = i+1, j-1 { // back to oldest first after the first
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Direct admits only the sole, locally authenticated input of a running turn.
func (b *Book) Direct(session, id string) bool {
	if b == nil || id == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.convs[session]
	return c != nil && c.turn != nil && c.turn.Running && len(c.inputs) == 1 && c.turn.Starter == Owner && c.turn.TurnID == id && len(c.turn.Owner) == 1 && c.turn.Owner[0].Conversation == "" && c.turn.Owner[0].MessageID == id
}
