// Package projection works out the To-dos view (#10226): for each to-do its phase, section, reason, line 2, times,
// marks, asks and steps (assistantwire.TodoSummary), its rank in its section, and the list's counts and places, by the
// decision table of docs/assistant/todo-status-sop.md 6.3. The rules are pinned by the shared cases in
// spec/fixtures/todo-view and spec/fixtures/todo-counts, whose READMEs list every rule, line key and judgement call.
//
// It is pure: no IO and no clock (the caller passes now), and it imports only the standard library, proto (the
// sessions as the apps get them) and assistantwire (the wire types). Its input, Facts, is the to-do as GET
// /api/v1/todos lists it, decoded from the same JSON, plus what the row does not carry: the linked sessions, the steps
// and the owner's zone. The manager's adapter (internal/assistant/todo_projection.go) builds it.
package projection

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Facts is one to-do as the projection reads it. The JSON fields are the ones of a row of GET /api/v1/todos (the
// manager's listedTodo) that the rules read, under the same names, so a listed row decodes straight into it; the
// fields without JSON come from elsewhere.
type Facts struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	DoneAt        *time.Time `json:"done_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	Origin        string     `json:"origin,omitempty"`
	PlanID        string     `json:"plan_id,omitempty"`
	Brief         *Brief     `json:"brief,omitempty"`
	StartError    string     `json:"start_error,omitempty"`
	StartFailedAt *time.Time `json:"start_failed_at,omitempty"`
	// DoneBy as the list sends it: auto, review (also for a cancellation: the ledger's cancelled state tells them
	// apart), reported, superseded, or "" when the owner closed it.
	DoneBy          string       `json:"done_by,omitempty"`
	ReopenedAt      *time.Time   `json:"reopened_at,omitempty"`
	CancelledAt     *time.Time   `json:"cancelled_at,omitempty"`
	CancelledReason string       `json:"cancelled_reason,omitempty"`
	Agents          []Agent      `json:"agents"`
	Quiet           bool         `json:"quiet"`
	Supervision     *Supervision `json:"supervision,omitempty"`
	PRURL           string       `json:"pr_url,omitempty"`
	PRStatus        *PRStatus    `json:"pr_status,omitempty"`
	OtherPRs        []PRStatus   `json:"other_prs,omitempty"`
	Delivery        *Delivery    `json:"delivery,omitempty"`
	HasResponsible  bool         `json:"-"`
	RemindAt        *time.Time   `json:"remind_at,omitempty"`
	DueAt           *time.Time   `json:"due_at,omitempty"`
	DueDate         string       `json:"due_date,omitempty"`
	Priority        string       `json:"priority,omitempty"`
	Project         string       `json:"project,omitempty"`
	Kind            string       `json:"kind,omitempty"`
	SeenAt          *time.Time   `json:"seen_at,omitempty"`
	PartOf          string       `json:"part_of,omitempty"`

	WaitingOn []assistantwire.TodoDependency `json:"-"`
	Unblocks  []assistantwire.TodoDependency `json:"-"`
	Queued    bool                           `json:"-"`
	// Ask is the to-do's own currently actionable ask.
	Ask *Ask `json:"ask,omitempty"`
	// RestoredAt: the owner's latest restore from Inactive, which counts as activity; SomedayUntil: until when the owner
	// put it off (somedayNoDate and later: with no date), which counts as activity once it passed. The list carries both
	// once the hub keeps them (#10226).
	RestoredAt   *time.Time `json:"restored_at,omitempty"`
	SomedayUntil *time.Time `json:"someday_until,omitempty"`

	// Sessions are the to-do's linked runs' sessions, their state worked out but not whose question they wait on: the
	// rules say who holds it (heldAbove). A linked run whose session is not among them is offline.
	Sessions []proto.Session `json:"-"`
	// Interactions are the pending cards of its linked runs' sessions as the hub holds them, a health conversation's
	// marked Private (its push says nothing of what it asks, as a Just me card's); a run that asks is asked by one of
	// its own (asksBefore), which says what kind of ask it is and how risky answering it is.
	Interactions []proto.Interaction `json:"-"`
	// OwnerCards are the interactions Main explicitly raised or transferred for this to-do.
	OwnerCards  []proto.Interaction `json:"-"`
	MainPending time.Time           `json:"-"`
	// Handed: the owner gave the to-do to Main, which has yet to answer them.
	Handed Handed `json:"-"`
	// Unreached: a computer one of its active runs is on did not answer, so their sessions are unknown; it then gets no
	// Inactive mark, since a run there may be working on it (as the direction tree judges no task stuck then).
	Unreached bool `json:"-"`
	// Steps are the to-dos whose part_of names this one, oldest first (Views fills them from the list).
	Steps []Facts `json:"-"`
	// Closeout: where a parent whose steps are all closed stands (the hub closes it itself, "closing", or the owner's
	// conversation was asked to, "awaiting"); "" when nothing is arranged. The manager works it out (parentcloseout).
	Closeout string `json:"-"`
	// Superseded: a failed start whose work finished in a related to-do (Views works it out over the list); it reads as
	// closed.
	Superseded bool `json:"-"`
	// Loc is the owner's time zone, for a due day; nil is UTC.
	Loc *time.Location `json:"-"`
	// SupervisorGone: its supervisor is an Agent the stall watch reads as gone (supervision.SupervisorAlive).
	SupervisorGone bool `json:"-"`
	// SupervisingConversation identifies the Persona conversation assigned to supervise the work.
	SupervisingConversation *assistantwire.TodoConversationRef `json:"-"`
	// Recovery is who can recover each linked run's turn error (workerror.RecoverableBy), by session id; a run it does
	// not name is its supervisor's to recover.
	Recovery map[string]string `json:"-"`
	// Decisions counts the owner's pending queue decisions about it.
	Decisions int `json:"-"`
	// Watched: one of its Agents waits for a watch it registered or a lease it stands in line for; WatchedWhat names what
	// for, where the watch does.
	Watched     bool   `json:"-"`
	WatchedWhat string `json:"-"`
}

// Brief identifies the durable retry lineage shared by continuations of one assignment.
type Brief struct {
	ID string `json:"id"`
}

// Agent is one of the to-do's runs (an Agent session) as the list links it (agents[]).
type Agent struct {
	MachineID   string     `json:"machine_id"`
	SessionID   string     `json:"session_id"`
	ReleasedAt  *time.Time `json:"released_at,omitempty"`
	Title       string     `json:"title"`
	StartError  string     `json:"start_error,omitempty"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
	Source      string     `json:"source,omitempty"`
	// Assignment: the part of the to-do this run answers for when several share it; nil for the whole.
	Assignment *Assignment `json:"assignment,omitempty"`
}

// Assignment is the part of a to-do one of its runs answers for.
type Assignment struct {
	Title string `json:"title"`
}

// Handed is when the owner gave a to-do to Main. Until: when that is over if no turn of Main's has begun on it; zero while
// one runs, which ends it.
type Handed struct{ At, Until time.Time }

// sourceLeader marks a supervisor Agent's run: its turns are no work of the to-do.
const sourceLeader = "leader"

// sourceSpawned marks a helper that an Agent of the to-do started itself.
const sourceSpawned = "spawned"

// Ask is the to-do's own open ask (the list's ask): a conclusion's outcome (done, cannot, decide; "" a deployed task's
// Please verify), the round it was asked in, how risky answering it is, and a decision's question, options and deadline.
// Risk is the manager's rule (askRisk), which reads what the list does not carry (whether
// taking it at its deadline can be undone, also once that deadline passed): the view reads it as listed.
type Ask struct {
	Outcome   string                         `json:"outcome,omitempty"`
	Verdict   string                         `json:"verdict"`
	Recommend string                         `json:"recommend,omitempty"`
	AskedAt   time.Time                      `json:"asked_at"`
	Risk      string                         `json:"risk,omitempty"`
	Question  string                         `json:"question,omitempty"`
	Options   []assistantwire.OwnerAskOption `json:"options,omitempty"`
	Deadline  *time.Time                     `json:"deadline,omitempty"`
	Default   string                         `json:"default,omitempty"`
}

// Supervision is a supervised task's ledger: the review state, the park that holds it, the reviews (latest last) and
// the moments that count as activity.
type Supervision struct {
	// Supervisor is who supervises it: a conversation's id (Main's or the one that dispatched it), or a supervisor
	// Agent as machine/session.
	Supervisor   string     `json:"supervisor"`
	State        string     `json:"state"`
	Parked       *Parked    `json:"parked,omitempty"`
	Reviews      []Review   `json:"reviews"`
	PendingSince *time.Time `json:"pending_since,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	Progress     *Progress  `json:"progress,omitempty"`
	// Escalation: its supervisor Agent's open question or blocker to Main or the owner; it waits on them.
	Escalation *Escalation `json:"escalation,omitempty"`
	// NextCheckAt is when its supervisor looks at it again by itself.
	NextCheckAt *time.Time `json:"next_check_at,omitempty"`
}

// Escalation is what a supervisor Agent asked above (its report's text) and when.
type Escalation struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// Parked is what a parked task waits for: why, until when, on what kind of thing.
type Parked struct {
	Reason    string        `json:"reason"`
	Until     time.Time     `json:"until"`
	WaitingOn string        `json:"waiting_on"`
	Count     int           `json:"count,omitempty"`
	Evidence  *ParkEvidence `json:"evidence,omitempty"`
	// What it waits on outside, in the words of whoever parked it (todorecord.Gate); empty on older parks.
	Label   string `json:"label,omitempty"`
	Summary string `json:"summary,omitempty"`
	Actor   string `json:"actor,omitempty"`
	Link    string `json:"link,omitempty"`
	Watch   string `json:"watch,omitempty"`
}

// ParkEvidence carries only the owner-request link the projection reads; the other evidence stays on the listed to-do.
type ParkEvidence struct {
	Kind          string `json:"kind,omitempty"`
	InteractionID string `json:"interaction_id,omitempty"`
}

// Review is one review of the ledger: when, its verdict, its note (a cancellation's why), and a needs_user review's
// question and recommended option.
type Review struct {
	At        time.Time `json:"at"`
	Verdict   string    `json:"verdict"`
	Note      string    `json:"note,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Recommend string    `json:"recommend,omitempty"`
}

// Progress is the moment of the task's Agent's latest report.
type Progress struct {
	At time.Time `json:"at"`
}

// Delivery is how far the finished work went out (live: deployed) and when that was judged.
type Delivery struct {
	State string    `json:"state"`
	At    time.Time `json:"at"`
	Owner bool      `json:"owner,omitempty"` // an open delivery hold asks the owner to release it
	Gate  string    `json:"gate,omitempty"`
}

// PRStatus is an observation of one of the task's PRs.
type PRStatus struct {
	URL       string    `json:"url"`
	State     string    `json:"state"`
	Draft     bool      `json:"draft"`
	CheckedAt time.Time `json:"checked_at"`
}

// Values the rules compare, as the manager writes them.
const (
	kindConcern = "concern"

	doneByCancelled  = "cancelled" // the stored value; the list sends review, with the ledger cancelled
	doneByReview     = "review"
	doneByAuto       = "auto" // the hub's own completion judgment
	doneByReported   = "reported"
	doneBySuperseded = "superseded" // replaced by a to-do that took its work over (db.DoneBySuperseded)

	reviewPending   = "pending_review"
	reviewCancelled = "cancelled"
	reviewParked    = "parked"

	parkSomeoneElse   = "someone_else"
	parkExternalEvent = "external_event"
	parkDate          = "date" // nothing but the time

	outcomeDone   = "done"
	outcomeCannot = "cannot"
	outcomeDecide = "decide"
	defaultTaken  = "taken"

	deliveryLive   = "live"
	deliveryPR     = "pr"
	deliveryMerged = "merged"
	deliveryOff    = "off"
	prOpen         = "open"
	prClosed       = "closed"

	// closeoutHolding: a parent whose steps are all closed, one delivered short of live (parentcloseout.StateHolding).
	closeoutHolding = "holding"

	priorityHigh = "high"
	priorityLow  = "low"
)

// somedayNoDate is the someday_until of a to-do put off with no date: the hub stores Someday with no date as this
// moment, so "put off until" is one rule for both.
var somedayNoDate = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// heldDelivery: work that went out short of live: stopped at its pull request, merged but not live, or shipped off.
// "Stopped at its pull request" needs a pull request: a to-do that names none (only a branch was pushed, or the work went
// out some other way) or whose PR was closed unmerged stopped at nothing, so it is held by nothing.
func heldDelivery(f *Facts) bool {
	d := f.Delivery
	if d == nil {
		return false
	}
	switch d.State {
	case deliveryPR:
		return f.PRURL != "" && !(f.PRStatus != nil && f.PRStatus.URL == f.PRURL && f.PRStatus.State == prClosed)
	case deliveryMerged, deliveryOff:
		return true
	}
	return false
}

// closed: the to-do's lifecycle is closed, or it is a failed start whose work finished in a related to-do (6.2 invariant
// 1; #10226).
func (f *Facts) closed() bool {
	return f.DoneAt != nil || f.Superseded
}

// outsideDecisionRow has its own answer home: part_of associates it with
// existing work, but does not make the request a step of that work (#8235).
func outsideDecisionRow(f Facts) bool { return strings.HasPrefix(f.ID, "todo_od_") }

// relate fills in what a to-do's facts take from the rest of the list: its steps (the to-dos whose part_of names it,
// oldest first) and whether a failed start is superseded (a Superseded already set stays). It returns a new list; the
// steps it attaches include the group's leaves.
func relate(list []Facts) []Facts {
	out := slices.Clone(list)
	superseded := Superseded(list)
	steps := map[string][]Facts{}
	for _, f := range list {
		if f.PartOf != "" && f.PartOf != f.ID && !outsideDecisionRow(f) {
			f.Steps, f.Superseded = nil, f.Superseded || superseded[f.ID]
			steps[f.PartOf] = append(steps[f.PartOf], f)
		}
	}
	for i := range out {
		out[i].Superseded = out[i].Superseded || superseded[out[i].ID]
	}
	for _, children := range steps {
		slices.SortStableFunc(children, func(a, b Facts) int {
			return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
		})
	}
	for i := range out {
		out[i].Steps = slices.Clone(steps[out[i].ID])
		for j := range out[i].Steps {
			group := &out[i].Steps[j]
			for _, leaf := range steps[group.ID] {
				if leaf.ID != out[i].ID {
					group.Steps = append(group.Steps, leaf)
				}
			}
		}
	}
	return out
}

// Superseded returns failed starts whose own brief lineage later finished successfully.
func Superseded(list []Facts) map[string]bool {
	finished := map[string]bool{}
	for _, f := range list {
		if f.Brief != nil && f.Brief.ID != "" && f.DoneAt != nil && !cancelled(&f) {
			finished[f.Brief.ID] = true
		}
	}
	out := map[string]bool{}
	for _, f := range list {
		if f.Brief != nil && f.StartError != "" && finished[f.Brief.ID] {
			out[f.ID] = true
		}
	}
	return out
}

// AdjudicationCard reports whether the card carries a question or approval decision.
func AdjudicationCard(kind string) bool {
	switch kind {
	case proto.IxQuestion, proto.IxPermission, proto.IxPlan, proto.IxScreen:
		return true
	}
	return false
}
