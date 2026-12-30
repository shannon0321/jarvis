package todorecord

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connectorwire"
)

// TaskReview is one review: the assistant's verdict, with each criterion's evidence or gap.
type TaskReview struct {
	At         time.Time                   `json:"at"`
	Verdict    string                      `json:"verdict"`
	By         string                      `json:"by,omitempty"`          // "reviewer": the independent reviewer's rework (#2173); "judge": the done judge's own acceptance (#3128); "" the supervisor's
	Reviewer   string                      `json:"reviewer,omitempty"`    // who reviewed: a conversation's id, or a supervisor Agent's ref (not set for the hub's)
	WorkerTurn string                      `json:"worker_turn,omitempty"` // the worker turn it ruled on (CausalTurn; "" with no single worker)
	Round      int                         `json:"round,omitempty"`       // the total rework round it started (rework)
	Checks     []assistantwire.ReviewCheck `json:"checks,omitempty"`
	Note       string                      `json:"note,omitempty"`
	// UserCheck: an acceptance of an older build that still wanted the owner to look themselves (#3240).
	UserCheck bool `json:"user_check,omitempty"`
	// The decision of an older build's needs_user review (#3804): why only the owner can decide, what is to be decided, the
	// option recommended, the options (the recommended first) and what waiting costs.
	WhyOwner      string           `json:"why_owner,omitempty"`
	Reason        string           `json:"reason,omitempty"`
	Recommend     string           `json:"recommend,omitempty"`
	Options       []DecisionOption `json:"options,omitempty"`
	CostOfWaiting string           `json:"cost_of_waiting,omitempty"`
	// Deadline and Reversible: the needs_user decision's deadline and whether its recommendation can be undone, as the
	// supervisor's task_review said them (decision_deadline.go); absent when it gave none, and on reviews from before
	// they were kept.
	Deadline   *time.Time `json:"deadline,omitempty"`
	Reversible *bool      `json:"reversible,omitempty"`
	// A parked review's (parked.go): until when it waits, what kind of thing it waits on (Reason says what), how many
	// parks in a row this one is with no agent turn in between, and when a supervision message carried its parked_due.
	Until     time.Time `json:"until,omitzero"`
	WaitingOn string    `json:"waiting_on,omitempty"`
	// After: the predecessor to-dos whose completion brings this park due early (task_review wait.after).
	After []string `json:"after,omitempty"`
	// Gate: what the outside wait is, in the words of whoever parked it (task_review wait); absent when it said none.
	Gate  *Gate     `json:"gate,omitempty"`
	Parks int       `json:"parks,omitempty"`
	DueAt time.Time `json:"due_at,omitzero"`
	// ParkEndedAt is recorded when this wait is replaced or resolved, so its time is excluded from stalled checks.
	ParkEndedAt time.Time `json:"park_ended_at,omitzero"`
	// Evidence is absent on legacy parks. A new park records its external wait, inspected source receipt and
	// recording conversation here, in the existing Reviews JSON; it needs no new state store.
	Evidence *ParkEvidence `json:"evidence,omitempty"`
	// Automatic is the stored receipt on a park admitted by an older build.
	Automatic *json.RawMessage `json:"automatic,omitempty"`
	// Reply is the source receipt that ended this exact park, committed with the pending-review transition.
	Reply *connectorwire.LarkReplyObservation `json:"reply,omitempty"`
	// Decided: the owner's decision (its id) that ended this park before its time (parkDecided, parked.go), and
	// DecidedTold: when a supervision message carried that to the supervisor.
	Decided     string    `json:"decided,omitempty"`
	DecidedTold time.Time `json:"decided_told,omitzero"`
	// RestateAt: when the hub handed this needs_user back to its supervisor because the owner could not answer it
	// (undecidable, or owner_cannot_answer): told once.
	RestateAt time.Time `json:"restate_at,omitzero"`
	// RecheckAt: when this decision went back to its supervisor to confirm stale facts. While it is the latest review,
	// the old round is neither shown nor answerable; a fresh needs_user review starts a new round (decision.go).
	RecheckAt time.Time `json:"recheck_at,omitzero"`
	// OwnerResponse: the fixed answer the owner gave its decision (decide_yourself, not_what_i_asked, explain_first)
	// and when; HoldReleased: after not_what_i_asked, the supervisor sent the task's agent on again.
	OwnerResponse   string    `json:"owner_response,omitempty"`
	OwnerResponseAt time.Time `json:"owner_response_at,omitzero"`
	HoldReleased    bool      `json:"hold_released,omitempty"`
	// Handoff is an internal wait recorded after session.send was acknowledged.
	Handoff *TaskHandoff `json:"handoff,omitempty"`
	// SupersededReason records the supervisor's natural-language reason when this task_review superseded an earlier
	// pending needs_user decision without fabricating an owner selection (#13112).
	SupersededReason string `json:"superseded_reason,omitempty"`
}

type TaskHandoffTarget struct {
	TodoID string `json:"todo_id"`
	Title  string `json:"title"`
	Check  string `json:"check"`
}

// TaskHandoff lives on the originating task's review ledger. Its ID is the
// client message ID of a node-confirmed send. The result, when present, moved
// that same review to pending_review in the same ledger write.
type TaskHandoff struct {
	ID      string            `json:"id"`
	Target  TaskHandoffTarget `json:"target"`
	Head    string            `json:"head"`
	Round   int               `json:"round"`
	Machine string            `json:"machine"`
	Session string            `json:"session"`
	Result  string            `json:"result,omitempty"`
	Detail  string            `json:"detail,omitempty"`
	ToldAt  time.Time         `json:"told_at,omitzero"`
}

// DecisionOption is one option of a decision: its label, and what choosing it leads to.
type DecisionOption struct {
	Label   string `json:"label"`
	LeadsTo string `json:"leads_to"`
}

// TaskProgress is a supervised task's agent's latest report: its kind, what it said in a line, and when. Line and Detail are for the apps only (#3181): no prompt, supervision message,
// briefing, card or push reads them.
type TaskProgress struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	// Line: the report paraphrased in one sentence in the user's language (report_line.go), for the Progress row; ""
	// until the model wrote it, and for good when there is no model or it failed (the apps show Text).
	Line string `json:"line,omitempty"`
	// Detail: the report as the agent wrote it (Markdown, at most 2000 characters), for the task's details; "" when it
	// is Text (one line of at most 200 characters).
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

// Run is the elapsed time of a supervision turn, measured from its observed start to its end. Actor is the
// supervising session (machine/session) whose turn it was.
type Run struct {
	At         time.Time  `json:"at"`
	DurationMs int64      `json:"duration_ms"`
	Signals    []string   `json:"signals,omitempty"`
	Summary    RunSummary `json:"summary,omitzero"`
	Actor      string     `json:"actor,omitempty"`
	// Look is the next look the supervisor set at Agents that are still at work, which no review records. It is for the
	// owner: Summary, which schedules (supervision.Breaker, TrailingNoEffect), says as before that nothing changed.
	Look *Look `json:"look,omitempty"`
}

// Look is when a supervisor looks at a task again, and its sentence on what it found this time.
type Look struct {
	Says  string    `json:"says,omitempty"`
	Until time.Time `json:"until"`
}

// Escalation is an open task question or blocker, raised to the conversation above with
// report_to_supervisor (kind question or blocked): what it said and when. While it is open the to-do waits on Main or
// the owner, not on anything outside, so task_review wait is refused (WaitRefused). It ends when the owner or Main
// writes into the supervisor's session, an owner's decision is recorded on the to-do, or the to-do is closed or sent
// back for rework. An open question blocks acceptance.
type Escalation struct {
	Kind        string    `json:"kind"`
	Text        string    `json:"text"`
	At          time.Time `json:"at"`
	From        string    `json:"-"`
	Body        string    `json:"-"`
	ReworkRound int       `json:"-"`
	ReplyTo     string    `json:"-"`
}

// OwnerReworkQuestion belongs to the task until the owner's decision is applied.
func (e *Escalation) OwnerReworkQuestion() bool {
	return e != nil && e.ReworkRound != 0 && e.ReplyTo == ""
}

// QuestionKey identifies one question across the supervision outbox and the owner's queue.
func QuestionKey(todo string, at time.Time) string {
	return TaskQuestionPrefix + todo + "/" + at.UTC().Format(time.RFC3339Nano)
}

const TaskQuestionPrefix = "question/"

// escalationRecord stores the report's body and the source assignment alongside the existing summary.
type escalationRecord struct {
	*Escalation
	From        string `json:"from,omitempty"`
	Body        string `json:"body,omitempty"`
	ReworkRound int    `json:"rework_round,omitempty"`
	ReplyTo     string `json:"reply_to,omitempty"`
}

func (e *Escalation) Record() json.RawMessage {
	if e == nil {
		return nil
	}
	raw, _ := json.Marshal(escalationRecord{Escalation: e, From: e.From, Body: e.Body, ReworkRound: e.ReworkRound, ReplyTo: e.ReplyTo})
	return raw
}

func ReadEscalation(raw json.RawMessage) *Escalation {
	var r escalationRecord
	if json.Unmarshal(raw, &r) != nil || r.Escalation == nil {
		return nil
	}
	r.Escalation.From, r.Escalation.Body = r.From, r.Body
	r.Escalation.ReworkRound, r.Escalation.ReplyTo = r.ReworkRound, r.ReplyTo
	return r.Escalation
}

// Current scopes a report to the supervisor assignment that made it, including legacy records.
func (e *Escalation) Current(from string, linkedAt time.Time) bool {
	return e != nil && !e.At.Before(linkedAt) && (e.From == "" || e.From == from)
}

func (e *Escalation) ToolLine(todo, from string) string {
	return fmt.Sprintf("open_question: open (%s), task %s, from %s at %s\n%s\n",
		e.Kind, todo, from, e.At.Format(time.RFC3339Nano), cmp.Or(e.Body, e.Text))
}

// CloneReviews copies the supervision history for a snapshot.
func CloneReviews(reviews []TaskReview) []TaskReview {
	out := make([]TaskReview, len(reviews))
	for i, r := range reviews {
		out[i] = r
		if r.Handoff != nil {
			handoff := *r.Handoff
			out[i].Handoff = &handoff
		}
		out[i].Checks = slices.Clone(r.Checks)
		out[i].Options = slices.Clone(r.Options)
		out[i].Evidence = r.Evidence.Clone()
		out[i].Gate = ClonePtr(r.Gate)
		if r.Automatic != nil {
			a := slices.Clone(*r.Automatic)
			out[i].Automatic = &a
		}
		if r.Reply != nil {
			receipt := *r.Reply
			out[i].Reply = &receipt
		}
	}
	return out
}

// ClonePtr returns a shallow copy of *p, or nil when p is nil.
func ClonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// LegacyState maps a review state only older builds stored to one that still exists: an open to-do goes back to its
// supervisor for a look, a closed one keeps its acceptance. ok is false for a state that still exists.
func LegacyState(state string, done bool) (current string, ok bool) {
	switch state {
	case "needs_user", "user_check", "timed_out", "timeout_closing":
	default:
		return state, false
	}
	switch {
	case !done:
		return "pending_review", true
	case state == "user_check":
		return "accepted", true
	}
	return "", true
}

// ResumedState is a ledger's review state once what held it ends: rework after a rework round, else none.
func ResumedState(round int) string {
	if round > 0 {
		return "rework"
	}
	return ""
}

type ParkEvidence struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	URL    string `json:"url,omitempty"`
	Wake   string `json:"wake"`
	// NextActor is required on admission. Old reviews can have typed evidence without it.
	NextActor string `json:"next_actor,omitempty"`
	// InteractionID is an external_event's existing pending owner request, verified against this task's worker.
	InteractionID string                        `json:"interaction_id,omitempty"`
	PREvent       string                        `json:"pr_event,omitempty"`
	Contact       *ParkContact                  `json:"contact,omitempty"`
	Ready         bool                          `json:"ready,omitempty"`
	RecordedBy    string                        `json:"recorded_by,omitempty"`
	Reply         *connectorwire.LarkReplyWatch `json:"reply,omitempty"`
}

// Gate is what an outside wait is, as whoever parked the task described it: a short label, the condition that ends
// it, who or what holds it, a link to it, and Watch, the condition watch (watch_register) that probes it. Each is free
// text the hub stores and shows but never reads a kind from: what a task waits on is the Agent's to say.
type Gate struct {
	Label   string `json:"label,omitempty"`
	Summary string `json:"summary,omitempty"`
	Actor   string `json:"actor,omitempty"`
	Link    string `json:"link,omitempty"`
	Watch   string `json:"watch,omitempty"`
	// A private wait observes the room after this sequence without making the task a room task.
	RoomID   string `json:"room_id,omitempty"`
	RoomSeq  int64  `json:"room_seq,omitempty"`
	RoomLine string `json:"room_line,omitempty"`
}

// RoomWait returns the private room cursor of a linked wait.
func (r *TaskReview) RoomWait() *Gate {
	if r == nil || r.Gate == nil || r.Gate.RoomID == "" {
		return nil
	}
	return r.Gate
}

// Named reports whether g says anything.
func (g Gate) Named() bool { return g != Gate{} }

// ParkContact names an already sent request, not a draft, a proposed reminder or a send whose outcome is unknown.
type ParkContact struct {
	Channel string    `json:"channel"`
	URL     string    `json:"url"`
	Sender  string    `json:"sender"`
	SentAt  time.Time `json:"sent_at"`
	Request string    `json:"request"`
	Status  string    `json:"status"`
}

func (e *ParkEvidence) Clone() *ParkEvidence {
	if e == nil {
		return nil
	}
	out := *e
	if e.Contact != nil {
		c := *e.Contact
		out.Contact = &c
	}
	if e.Reply != nil {
		w := *e.Reply
		out.Reply = &w
	}
	return &out
}

// RunSummary describes an effect recorded on this task during the supervision run.
type RunSummary struct {
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
	// To is the Agent (machine/session) a message went to. A reply to a worker input carries its excerpt in Detail.
	To string `json:"to,omitempty"`
}

const MainCloseout = "ready_for_main_closeout"
