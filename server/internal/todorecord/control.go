package todorecord

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Closeout pins the last review to its assignment and specification. The ledger write
// is also the durable intent to wake Main, including after a crash before outbox admission.
type Closeout struct {
	Supervisor string   `json:"supervisor"`
	SpecRev    int      `json:"spec_rev"`
	PR         string   `json:"pr,omitempty"`
	AlsoDone   []string `json:"also_done,omitempty"`
}

// Coverage is the worker turn a supervisor's verdict ruled on: the worker session and the turn's causal coordinate
// (CausalTurn) as they stood when the verdict was recorded, and whether a signal of that turn had been told to a
// supervisor by then (ToldTurns). A zero Turn covers nothing.
type Coverage struct {
	Session string    `json:"session,omitempty"`
	Turn    string    `json:"turn,omitempty"`
	Told    bool      `json:"told,omitempty"`
	Verdict string    `json:"verdict,omitempty"`
	At      time.Time `json:"at,omitzero"`
}

type DeliveryReceipt struct {
	EventID    string `json:"event_id"`
	DeliveryID string `json:"delivery_id"`
	Binding    string `json:"binding"`
	Revision   int    `json:"revision"`
}

// DoneReport binds a worker's completion evidence to the stretch it reported on.
type DoneReport struct {
	ResumedAt time.Time `json:"resumed_at,omitzero"`
	At        time.Time `json:"at"`
	Turn      string    `json:"turn,omitempty"`
	Text      string    `json:"text,omitempty"`
	Evidence  []string  `json:"evidence,omitempty"`
}

// WorkerInput is the question or blocker a worker reported, open until its supervisor replies. Turn is the causal
// coordinate of the turn that asked it ("" from an older build).
type WorkerInput struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	Text string    `json:"text"`
	Turn string    `json:"turn,omitempty"`
}

// WorkerAnswer is one delivered reply. A turn can answer several questions or have no supervision run at all.
type WorkerAnswer struct {
	At time.Time `json:"at"`
	By string    `json:"by"`
	RunSummary
}

func (c Control) Processed(event string) bool {
	_, ok := c.ProcessedEvents[event]
	return ok
}

func (c *Control) MarkProcessed(binding string, revision int, receipts []DeliveryReceipt) {
	for _, receipt := range receipts {
		if receipt.Binding != binding || receipt.Revision != revision {
			continue
		}
		if c.ProcessedEvents == nil {
			c.ProcessedEvents = make(map[string]DeliveryReceipt)
		}
		c.ProcessedEvents[receipt.EventID] = receipt
	}
}

// Cover records verdict, recorded at at, as the latest ruling, on worker turn turn (its Session and Turn).
func (c *Control) Cover(turn Coverage, verdict string, at time.Time) {
	turn.Verdict, turn.At = verdict, at.UTC()
	c.Covered = turn
}

// specEditorKey carries, through a to-do edit, the supervisor reference of whoever writes its specification.
type specEditorKey struct{}

// WithSpecEditor marks ctx as an edit of a to-do's specification by ref (SpecReader); "" leaves ctx as it is.
func WithSpecEditor(ctx context.Context, ref string) context.Context {
	if ref == "" {
		return ctx
	}
	return context.WithValue(ctx, specEditorKey{}, ref)
}

// SpecEditor is the reference WithSpecEditor put on ctx, "" when none.
func SpecEditor(ctx context.Context) string {
	ref, _ := ctx.Value(specEditorKey{}).(string)
	return ref
}

// NoteSpecWrite is OwnSpecWrite for revision rev of a ledger supervised by supervisor, when ctx says that supervisor
// wrote it (WithSpecEditor).
func (c *Control) NoteSpecWrite(ctx context.Context, supervisor string, seen, rev int) bool {
	if by := SpecEditor(ctx); by == "" || by != supervisor {
		return false
	}
	return c.OwnSpecWrite(seen, rev)
}

// OwnSpecWrite records specification revision rev as written by the supervisor itself, and reports whether that
// changed the record. The revision is no news to the supervisor only when it had already read (seen) or written every
// revision before it. A revision someone else wrote that the supervisor has not read stays news, and so does every
// revision after it.
func (c *Control) OwnSpecWrite(seen, rev int) bool {
	if max(seen, c.OwnSpecRev) < rev-1 || c.OwnSpecRev >= rev {
		return false
	}
	c.OwnSpecRev = rev
	return true
}

// SpecNews reports whether specification revision rev is news to the supervisor: past the last revision it read
// (seen) and the last one it wrote itself (OwnSpecWrite).
func (c Control) SpecNews(rev, seen int) bool {
	return rev > max(seen, c.OwnSpecRev)
}

// ExecutionFor is Agent machine/session's execution pause, with a zero At while it is not paused.
func (c Control) ExecutionFor(machine, session string) assistantwire.ExecutionPause {
	return c.Execution[machine+"/"+session]
}

// Pauses are the Agents' execution pauses in force.
func (c Control) Pauses() []assistantwire.ExecutionPause {
	var pauses []assistantwire.ExecutionPause
	for _, p := range c.Execution {
		if !p.At.IsZero() {
			pauses = append(pauses, p)
		}
	}
	slices.SortFunc(pauses, func(a, b assistantwire.ExecutionPause) int {
		return cmp.Or(cmp.Compare(a.Machine, b.Machine), cmp.Compare(a.Session, b.Session))
	})
	return pauses
}

func (c *Control) SetExecution(p assistantwire.ExecutionPause) bool {
	key := p.Machine + "/" + p.Session
	if c.Execution[key] == p {
		return false
	}
	if c.Execution == nil {
		c.Execution = make(map[string]assistantwire.ExecutionPause)
	}
	c.Execution[key] = p
	return true
}

const (
	Running         = "running"
	WaitingHuman    = "waiting_human"
	WaitingExternal = "waiting_external"
	ReadyForReview  = "ready_for_review"
	Done            = "done"
)

// Control is persisted with the supervision ledger. A signal carries the epoch
// of the state that admitted it. A reopened task also fences its earlier work.
type Control struct {
	ReworkLimit     int                                     `json:"rework_limit,omitempty"` // last round authorized by an answer
	Closeout        *Closeout                               `json:"closeout,omitempty"`
	Epoch           uint64                                  `json:"epoch,omitempty"`
	ProcessedEvents map[string]DeliveryReceipt              `json:"processed_events,omitempty"`
	Execution       map[string]assistantwire.ExecutionPause `json:"execution,omitempty"`
	Liveness        *LivenessState                          `json:"liveness,omitempty"`
	Look            *CheckLook                              `json:"check_look,omitempty"`
	Readonly        bool                                    `json:"readonly,omitempty"`
	// Reported are the workers' done reports, by machine/session: a worker's exit after one is the end of its work.
	Reported map[string]DoneReport  `json:"reported,omitempty"`
	Inputs   map[string]WorkerInput `json:"worker_inputs,omitempty"`
	Answers  []WorkerAnswer         `json:"worker_answers,omitempty"`
	// OwnSpecRev is the latest specification revision the supervisor wrote itself after reading or writing every
	// revision before it (OwnSpecWrite): no news to it (SpecNews).
	OwnSpecRev int `json:"own_spec_rev,omitempty"`
	// Covered is the worker turn the latest verdict ruled on (Cover), also for a wait that leaves no review.
	Covered Coverage `json:"covered,omitzero"`
}

func (c Control) Clone() Control {
	c.Closeout = ClonePtr(c.Closeout)
	c.ProcessedEvents = maps.Clone(c.ProcessedEvents)
	c.Execution = maps.Clone(c.Execution)
	c.Reported = maps.Clone(c.Reported)
	c.Inputs = maps.Clone(c.Inputs)
	c.Answers = slices.Clone(c.Answers)
	if c.Look != nil {
		look := *c.Look
		look.Samples, look.Counts = maps.Clone(look.Samples), maps.Clone(look.Counts)
		c.Look = &look
	}
	if c.Liveness != nil {
		l := c.Liveness.Clone()
		c.Liveness = &l
	}
	return c
}
func (c Control) Current(reopened, closed *time.Time) uint64 {
	epoch := c.Epoch
	for _, at := range []*time.Time{reopened, closed} {
		if at != nil && at.UnixMicro() > 0 {
			epoch = max(epoch, uint64(at.UnixMicro()))
		}
	}
	return epoch
}

func (c *Control) Advance(after uint64, at time.Time) {
	c.Epoch = max(c.Epoch, after) + 1
	if at.UnixMicro() > 0 {
		c.Epoch = max(c.Epoch, uint64(at.UnixMicro()))
	}
}

func Quiescent(phase string) bool {
	return phase == WaitingHuman || phase == WaitingExternal
}
