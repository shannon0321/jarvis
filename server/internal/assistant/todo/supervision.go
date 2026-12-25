package todo

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Supervision is a supervised task's ledger, as the apps get it on the todo (supervision).
type Supervision struct {
	Control           todorecord.Control                `json:"-"`
	ExecutionPauses   []assistantwire.ExecutionPause    `json:"execution_pauses,omitempty"`
	ControlPhase      string                            `json:"control_phase,omitempty"`
	NextCheckAt       *time.Time                        `json:"next_check_at,omitempty"`
	CheckNote         string                            `json:"check_note,omitempty"`
	Supervisor        string                            `json:"supervisor"`                  // the conversation currently supervising it
	SupervisorSource  string                            `json:"supervisor_source,omitempty"` // "plan" for a planned leader assignment; "explicit" after a move; "auto" for a supervisor Agent the hub attached
	AutoSupervisor    bool                              `json:"auto_supervisor,omitempty"`   // the task asked for a supervisor Agent (supervisor: true)
	DoneWhen          []string                          `json:"done_when"`
	Criteria          []db.TodoCriterion                `json:"criteria"`
	CriterionEvidence []assistantwire.CriterionEvidence `json:"-"`
	ExpectMinutes     int                               `json:"expect_minutes,omitempty"`
	State             string                            `json:"state"` // "" going on, or one of review*
	// Parked: what a parked task waits for (parked.go); nil unless State is parked. Read off its latest review each time
	// the ledger is copied, not kept on its own.
	Parked              *Parked                 `json:"parked,omitempty"`
	Round               int                     `json:"round"`                           // total reworks so far
	StalledReworkRounds int                     `json:"stalled_rework_rounds,omitempty"` // consecutive stalled/low-ROI reworks
	Reviews             []todorecord.TaskReview `json:"reviews"`
	Runs                []todorecord.Run        `json:"runs,omitempty"`
	RunStartedAt        *time.Time              `json:"run_started_at,omitempty"`
	RunStartedSignals   []string                `json:"run_started_signals,omitempty"`
	// Escalation: its supervisor Agent's open question or blocker to the conversation above (todorecord.Escalation).
	Escalation *todorecord.Escalation `json:"escalation,omitempty"`
	// PendingSince: when the task entered pending_review (updateSupervision keeps it: set on the way in, kept while the
	// review waits, gone on the way out). The apps list a review younger than an hour with the tasks in progress, as
	// its supervisor's to do, and an older one under Needs you (docs/assistant/unified-entry.md "Needs you and In
	// progress"). nil in every other state, and for a task that waited for review before the hub kept the time.
	PendingSince *time.Time `json:"pending_since,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// Progress: what its agent last reported to the supervisor (report_to_supervisor, agent_control.go). A live
	// reading kept in memory only (the next report brings it back after a restart), and apart from UpdatedAt, which
	// names the review a task waits for.
	Progress *todorecord.TaskProgress `json:"progress,omitempty"`
	// Above is the conversation that supervised the to-do before a supervisor Agent took it over: where that Agent's
	// decisions go (conversationAbove). Omitted when no Agent took it.
	Above string `json:"above,omitempty"`
	// OnDone "wake": the acceptance sends the conversation above one supervision message (task_plan on_done, uplink).
	OnDone string `json:"on_done,omitempty"`
	// Checks are the typed checks declared on the criteria, by the criterion's exact text, that the hub runs itself.
	Checks []todorecord.Check `json:"checks,omitempty"`
	// Revision is the existing supervisor launch epoch.
	Revision      int        `json:"revision,omitempty"`
	SpecRev       int        `json:"-"`
	SpecUpdatedAt *time.Time `json:"-"`
	SeenSpecRev   int        `json:"-"`
}

// Parked is what a parked task waits for, as the apps get it on the to-do (supervision.parked): the reason in one
// sentence, until when, what kind of thing it waits on, and how many times in a row it was parked with no agent turn
// in between (1: parked once).
type Parked struct {
	Reason    string                        `json:"reason"`
	Until     time.Time                     `json:"until"`
	WaitingOn string                        `json:"waiting_on"`
	Count     int                           `json:"count"`
	Evidence  *todorecord.ParkEvidence      `json:"evidence,omitempty"`
	Handoff   *todorecord.TaskHandoffTarget `json:"handoff,omitempty"`
	After     []string                      `json:"-"` // task_review wait.after on its way to the ledger
	// Gate: what it waits on outside, as the park said it (label, summary, actor, link, watch); none on older parks.
	todorecord.Gate
}

const MainCloseout = todorecord.MainCloseout
const (
	ReviewPending     = "pending_review"
	ReviewAccepted    = "accepted"
	ReviewRework      = "rework"
	ReviewCancelled   = "cancelled"
	ReviewParked      = "parked"
	ParkOwnerPriority = "owner_priority"
	DeliveryLive      = "live"
	DeliveryPR        = "pr"
	DeliveryMerged    = "merged"
	DeliveryOff       = "off"
	DeliveryNone      = "none"
	UnblockUser       = "user"
)

// assigned records a current ownership decision, rather than a pre-policy legacy ledger.
func (v *Supervision) Assigned() bool {
	return v != nil && v.Supervisor != "" && v.SupervisorSource != ""
}

// Supervise gives v to supervisor: a supervisor Agent ("machine/session") with the conversation above it, or a
// conversation, above "". Nothing else writes who supervises a to-do that has one. Work that was verified and waits for
// Main stays verified, and what the one before asked above is asked no more.
func (v *Supervision) Supervise(supervisor, source, above string) {
	v.Supervisor, v.SupervisorSource, v.Above, v.Escalation = supervisor, source, above, nil
	if c := v.Control.Closeout; c != nil {
		c.Supervisor = supervisor
	}
}

// LookedSince reports whether the supervisor took a turn on the task, or ruled on it, after at.
func (v *Supervision) LookedSince(at time.Time) bool {
	last := v.LastReview()
	return v.RunStartedAt != nil && v.RunStartedAt.After(at) || last != nil && last.At.After(at) ||
		slices.ContainsFunc(v.Runs, func(r todorecord.Run) bool { return r.At.After(at) })
}

func (v *Supervision) Clone() *Supervision {
	if v == nil {
		return nil
	}
	out := *v
	out.Control = v.Control.Clone()
	out.CheckCloseoutSpec()
	out.DoneWhen = slices.Clone(v.DoneWhen)
	out.Runs = slices.Clone(v.Runs)
	out.Criteria, out.Checks = db.AlignTodoCriteria(v.DoneWhen, v.Criteria), todorecord.AlignChecks(v.DoneWhen, v.Checks)
	out.CriterionEvidence = todorecord.AlignEvidence(v.DoneWhen, v.CriterionEvidence)
	out.Reviews = todorecord.CloneReviews(v.Reviews)
	if out.DoneWhen == nil {
		out.DoneWhen = []string{}
	}
	out.Progress, out.Escalation = todorecord.ClonePtr(v.Progress), todorecord.ClonePtr(v.Escalation)
	out.PendingSince = todorecord.ClonePtr(v.PendingSince)
	out.Parked = out.ParkedState()
	return &out
}

// SpecRevision is the specification revision a reader of the to-do sees (0: unsupervised).
func (v *Supervision) SpecRevision() int {
	if v == nil {
		return 0
	}
	return v.SpecRev
}

// scopeSig is the scope a reviewer reads off the ledger; "" while the ledger has no supervisor (its first writes are no change).
func (v *Supervision) ScopeSignature() string {
	if v.Supervisor == "" {
		return ""
	}
	return fmt.Sprintf("%q|%v|%d", v.DoneWhen, v.Checks, v.ExpectMinutes)
}

// checkCloseoutSpec covers title and notes edits that update the specification outside a ledger write.
func (v *Supervision) CheckCloseoutSpec() {
	if c := v.Control.Closeout; v.State == MainCloseout && c != nil && (c.SpecRev != v.SpecRev || c.Supervisor != v.Supervisor) {
		v.State, v.Control.Closeout = todorecord.ResumedState(v.Round), nil
	}
}

// lastReview is the newest review of the ledger (nil: none, or no ledger).
func (v *Supervision) LastReview() *todorecord.TaskReview {
	if v == nil || len(v.Reviews) == 0 {
		return nil
	}
	return &v.Reviews[len(v.Reviews)-1]
}

func (v *Supervision) Row(todoID string) db.TodoSupervisionRow {
	raw, _ := json.Marshal(v.Reviews)
	var runs json.RawMessage
	if len(v.Runs) > 0 {
		runs, _ = json.Marshal(v.Runs)
	}
	checks, _ := json.Marshal(v.Checks)
	control, _ := json.Marshal(v.Control)
	return db.TodoSupervisionRow{TodoID: todoID, Control: control, NextCheckAt: v.NextCheckAt, CheckNote: v.CheckNote, Revision: v.Revision, SpecRev: v.SpecRev, SpecUpdatedAt: v.SpecUpdatedAt, SeenSpecRev: v.SeenSpecRev, Supervisor: v.Supervisor, SupervisorSource: v.SupervisorSource, AutoSupervisor: v.AutoSupervisor, Above: v.Above, OnDone: v.OnDone, DoneWhen: v.DoneWhen, Criteria: v.Criteria, Checks: checks, ExpectMinutes: v.ExpectMinutes,
		State: v.State, Round: v.Round, Reviews: raw, Runs: runs, PendingSince: v.PendingSince, UpdatedAt: v.UpdatedAt, Escalation: v.Escalation.Record(), CriterionEvidence: v.CriterionEvidence}
}

// parking is what holds v parked now: its latest review, when the ledger's state is parked and that review parked it.
// nil when it is not parked.
func (v *Supervision) Parking() *todorecord.TaskReview {
	if v == nil || v.State != ReviewParked || len(v.Reviews) == 0 {
		return nil
	}
	if r := &v.Reviews[len(v.Reviews)-1]; r.Verdict == ReviewParked {
		return r
	}
	return nil
}

func (v *Supervision) ParkedState() *Parked {
	r := v.Parking()
	if r == nil {
		return nil
	}
	p := &Parked{Reason: r.Reason, Until: r.Until, WaitingOn: r.WaitingOn, Count: max(1, r.Parks), Evidence: r.Evidence.Clone()}
	if r.Gate != nil {
		p.Gate = *r.Gate
	}
	if r.Handoff != nil {
		target := r.Handoff.Target
		p.Handoff = &target
	}
	return p
}

// legacyOwnerPriorityReview is the latest review's old owner-priority park, not a new question or owner consent.
// Keep identifying it after reconciliation or an answer: its old recommendation must not become a default.
func (v *Supervision) LegacyOwnerPriorityReview() *todorecord.TaskReview {
	if v == nil || len(v.Reviews) == 0 {
		return nil
	}
	r := &v.Reviews[len(v.Reviews)-1]
	if r.Verdict == ReviewParked && r.WaitingOn == ParkOwnerPriority {
		return r
	}
	return nil
}

func (v *Supervision) Epoch(t Todo) uint64 {
	return v.Control.Current(t.ReopenedAt, t.DoneAt)
}

func (v *Supervision) HandoffResult() *todorecord.TaskHandoff {
	if v == nil || v.State != ReviewPending || len(v.Reviews) == 0 {
		return nil
	}
	h := v.Reviews[len(v.Reviews)-1].Handoff
	if h != nil && h.Round == v.Round && h.Result != "" {
		return h
	}
	return nil
}
