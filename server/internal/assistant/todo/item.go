package todo

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type TodoSpace struct {
	MachineID string    `json:"machine_id"`
	Space     string    `json:"space"`
	LinkedAt  time.Time `json:"linked_at"`
}

type Todo struct {
	Conditions *assistantwire.TaskConditions `json:"conditions,omitempty"`
	ID         string                        `json:"id"`
	Title      string                        `json:"title"`
	Notes      string                        `json:"notes"`
	DoneAt     *time.Time                    `json:"done_at"`
	CreatedAt  time.Time                     `json:"created_at"`
	UpdatedAt  time.Time                     `json:"updated_at"`
	PinnedAt   *time.Time                    `json:"pinned_at"` // present even when unpinned, absent from older managers
	// Origin: the assistant conversation that opened it as a task; PlanID: the plan it came from (#930,
	// docs/assistant/unified-entry.md). Empty for a todo made by hand.
	Origin string `json:"origin,omitempty"`
	PlanID string `json:"plan_id,omitempty"`
	// StartError: the task's agent did not start, and why, at StartFailedAt. It is open and waits on the owner; a retry, a
	// plan that takes it up, an Agent put on it and a close clear both.
	StartError    string     `json:"start_error,omitempty"`
	StartFailedAt *time.Time `json:"start_failed_at,omitempty"`
	// DoneBy is "auto" for the hub's completion judgment, "review" for supervisor acceptance, or "cancelled" for
	// cancellation, with DoneReason; ReopenedAt: when it was last reopened after it was done.
	DoneBy     string     `json:"done_by,omitempty"`
	DoneReason string     `json:"done_reason,omitempty"`
	ReopenedAt *time.Time `json:"reopened_at,omitempty"`
	// CancelledAt: when the task was cancelled; CancelledReason: why it was cancelled (#2272).
	CancelledAt     *time.Time  `json:"cancelled_at,omitempty"`
	CancelledReason string      `json:"cancelled_reason,omitempty"`
	Spaces          []TodoSpace `json:"spaces"`
	Agents          []TodoAgent `json:"agents"`
	// Quiet: a task from the main conversation while assistant.main_tasks_quiet was on (#1731,
	// docs/assistant/unified-entry.md "Quiet tasks"): no pushes, Persona Link alerts or task badges for its agents; the main
	// conversation is told instead (quiet.go). Set when it is made, never changed.
	Quiet bool `json:"quiet"`
	// Supervision: the task's ledger when the main conversation handed it out and follows it up (#3124,
	// supervise.go); nil for any other todo. Clients that do not know it show the todo as ever.
	Supervision *Supervision `json:"supervision,omitempty"`
	// SupervisorPending is projected for a Main-routed task awaiting automatic attachment.
	SupervisorPending bool `json:"supervisor_pending,omitempty"`
	// Stage is how far its work got (plan, develop, review, merge, deploy, verify; "" not known) and PRURL the PR it
	// named, read off its agents' replies (reports.go, #2768); the apps draw the stage bar from them.
	Stage    string        `json:"stage,omitempty"`
	PRURL    string        `json:"pr_url,omitempty"`
	PRStatus *TodoPRStatus `json:"pr_status,omitempty"`
	// OtherPRs: the observed facts of its earlier PRs (PRs), newest first (#7935); the apps show each open one.
	OtherPRs      []TodoPRStatus `json:"other_prs,omitempty"`
	StageKind     string         `json:"stage_kind,omitempty"` // code or general; absent on older hubs
	StageDone     bool           `json:"stage_done,omitempty"` // closed, nothing left to deploy: Done ends the strip (stageDone, set by formatTodo, #11590)
	StageVerified bool           `json:"-"`                    // explicit acceptance, kept with the stage setting
	PlanPending   bool           `json:"-"`                    // a live plan-approval card; never persisted as progress
	// PRs are the earlier PRs its agents named before PRURL, newest last (reports.go todoStage.PRs): the Inbox links
	// a comment on any of them to the task (inbox_task_links.go, #6507). Not sent to the apps.
	PRs []string `json:"-"`
	// Delivery: how far its finished work went out, and while short of live where it is held and who can unhold it
	// (delivery.go, #3306); nil until judged.
	Delivery *TodoDelivery `json:"delivery,omitempty"`
	// Check: the hub's latest automatic completion judgment of its work, while still current (task_check.go, #3180); nil
	// until judged, and again once it is reopened or one of its agents starts a new turn. Clients that do not know it
	// show the todo as ever.
	Check *TodoCheck `json:"check,omitempty"`
	// Thread: the chat thread the todo is bound to (#5279, todo_thread.go); nil while it has none.
	Thread *TodoThread `json:"thread,omitempty"`
	// Source: where the todo was asked for when that is another chat (#6146, todo_source.go): the outcome is told
	// there once; nil for any other todo.
	Source *TodoSource `json:"source,omitempty"`
	// Responsible: an external responsible party that is not a Persona-started agent (#12712, todo_responsible.go):
	// a long-running session or a person; nil while none is set.
	Responsible *TodoResponsible `json:"responsible,omitempty"`
	// RoomID is the chat shared with a colleague that it is for and PublicTitle what the others there read about it
	// (assistant/rooms/roomagent); empty for any other to-do. Clients that do not know them show it as ever.
	RoomID      string `json:"room_id,omitempty"`
	PublicTitle string `json:"public_title,omitempty"`
	// When it is due (DueAt a moment, DueDate a day "2006-01-02" in the user's time zone; at most one), when the phone
	// is reminded of it and whether it was, and its priority ("" normal, high, low): #1683, todo_plan.go. Clients that do
	// not know them show the todo as ever.
	DueAt      *time.Time `json:"due_at,omitempty"`
	DueDate    string     `json:"due_date,omitempty"`
	RemindAt   *time.Time `json:"remind_at,omitempty"`
	RemindedAt *time.Time `json:"reminded_at,omitempty"`
	Priority   string     `json:"priority,omitempty"`
	// Project: the slug of the knowledge-base project it belongs to (#2581, todo_project.go); the apps group open
	// todos by it. Clients that do not know it show the todo as ever.
	Project string `json:"project,omitempty"`
	// Kind: "concern" for something the owner raised in the main conversation (#3561, concerns.go), which closes only
	// once its outcome was reported to them; left out for a to-do or a task. Set when it is made, never changed.
	Kind string `json:"kind,omitempty"`
	// SeenAt: when the owner last looked at it in Just finished, by Got it or by opening it (#5707, todo_seen.go); a to-do
	// seen since it got there is filed under Done (todo/projection). Absent when never seen.
	SeenAt *time.Time `json:"seen_at,omitempty"`
	// RestoredAt: when the owner last brought it back from Inactive; SomedayUntil: when a to-do the owner put off to
	// Someday comes back, the year 9999 for no date (#10226). Absent when never restored, and while not
	// put off. Clients that do not know them show the to-do as ever.
	RestoredAt   *time.Time `json:"restored_at,omitempty"`
	SomedayUntil *time.Time `json:"someday_until,omitempty"`
	// InboxItem is the Inbox row it was made from (#6480); the to-do's page opens that row. Empty for any other to-do.
	InboxItem string `json:"inbox_item,omitempty"`
	// PartOf: the to-do whose request this one is a piece of; After: the pieces of that request it waits for
	// (todo_pieces.go). Both empty for a to-do that is no piece. Clients
	// that do not know them show the to-do as ever.
	PartOf               string   `json:"part_of,omitempty"`
	After                []string `json:"after,omitempty"`
	RelatedIDs           []string `json:"related_ids,omitempty"`
	RequireAcceptedAfter bool     `json:"require_accepted_after,omitempty"`
	// SupervisorChoice: who the owner or the main conversation chose to supervise it (taskleader.Choice): "agent", a
	// supervisor Agent its parts share, or "main"; empty follows the to-do it is a part of. Who does so now is in
	// Supervision.Supervisor of each to-do.
	SupervisorChoice string `json:"supervisor_choice,omitempty"`
	// Brief: what was asked when the work was handed out, with its log, and Lineage: the to-dos that carried the work
	// (#3822, task_brief.go). Filled in where the apps read the to-dos (withBrief); absent for a to-do with no brief.
	Brief   *TaskBrief    `json:"brief,omitempty"`
	Lineage []LineageStep `json:"lineage,omitempty"`
	// Images are metadata and private media URLs only. The storeless service keeps their bytes separately; a database
	// reload reconstructs the same metadata without reading those bytes in the to-do list.
	Images    []TodoImage       `json:"images,omitempty"`
	ImageData map[string][]byte `json:"-"`
	// Holds are what its Agents wait on in the books that own it; read with each copy, never stored.
	Holds Holds `json:"-"`
}

// TodoDelivery is where a finished task's work is held short of live (Todo.Delivery): State one of pr, merged, off
// (live and none are kept too, so a later judgment replaces an earlier hold), Gate what holds it in a line, Unblock
// who can unhold it (user, agent, other; the apps also get supervisor, currentDelivery).
type TodoDelivery struct {
	State   string    `json:"state"`
	Gate    string    `json:"gate,omitempty"`
	Unblock string    `json:"unblock,omitempty"`
	At      time.Time `json:"at"`
	// SupervisorTold: when the hub handed this unreviewed owner hold to the task's supervisor (deliveryHoldSignal),
	// kept with the hold so a restart does not tell it again. Stored only: currentDelivery leaves it off the wire.
	SupervisorTold time.Time `json:"supervisor_told,omitzero"`
}

// TodoCheck is the hub's latest automatic completion judgment of a task (Todo.Check): Verdict one of done, not_done,
// waiting, needs_user, undelivered, unsure; Reason the judge's one line ("" when it gave none); At when it was judged;
// WorkSince the start of the stretch of work it judged.
type TodoCheck struct {
	Verdict   string    `json:"verdict"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
	WorkSince time.Time `json:"work_since"`
}

// TodoImage is the metadata an app needs to draw a to-do's picture and fetch its bytes privately. In particular it
// never carries Data or a path on the manager or target machine.
type TodoImage struct {
	ID     string `json:"id"`
	Mime   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
	Name   string `json:"name,omitempty"`
	Size   int    `json:"size,omitempty"`
}

// otherPRFacts are st's facts for its earlier PRs, newest first: what Todo.OtherPRs carries.
// TodoPRStatus is a historical forge observation saved by older managers.
type TodoPRStatus struct {
	URL                string     `json:"url"`
	HeadOID            string     `json:"head_oid,omitempty"`
	State              string     `json:"state"`
	Draft              bool       `json:"draft"`
	Own                bool       `json:"own,omitempty"`
	Review             string     `json:"review"`
	ChangesRequestedAt *time.Time `json:"changes_requested_at,omitempty"`
	Checks             string     `json:"checks"`
	Conflicts          bool       `json:"conflicts"`
	CheckedAt          time.Time  `json:"checked_at"`
}

type TodoThread = managerstore.TodoThread
type TodoSource = managerstore.TodoSource
type TodoResponsible = managerstore.TodoResponsible
type TaskBrief = todorecord.TaskBrief
type LineageStep = todorecord.LineageStep

const taskStageOrder = "plan develop review merge deploy verify"

// StageIndex gives the index used for the forward-only stage order.
func StageIndex(stage string) int {
	i := 0
	for name := range strings.FieldsSeq(taskStageOrder) {
		if name == stage {
			return i
		}
		i++
	}
	return -1
}

// Cancelled reports whether the task is cancelled (by review, cancellation marker, or interaction).
func (t Todo) Cancelled() bool {
	if t.CancelledAt != nil {
		return true
	}
	if t.DoneBy == managerstore.DoneByCancelled {
		return true
	}
	if t.DoneBy == managerstore.DoneByReview && t.ReviewState() == ReviewCancelled {
		return true // legacy cancellation: the compatible review marker plus its supervision verdict (#5732)
	}
	return false
}

// FailedStart: its agent did not start, and it waits on the owner: a retry, a plan's todo_id or an Agent put on it starts it
// again, a close settles it.
func (t Todo) FailedStart() bool { return t.DoneAt == nil && t.StartError != "" && !t.Cancelled() }

// InPlay reports whether t's work is on or still to come: it is open and its start did not fail.
func (t Todo) InPlay() bool { return !t.ClosedForGood() && !t.FailedStart() }

// ClosedForGood reports whether t is closed.
func (t Todo) ClosedForGood() bool { return t.Cancelled() || t.DoneAt != nil }

// AgentAborted reports whether the agent (machineID, sessionID) was let go, replaced or reassigned.
func (t Todo) AgentAborted(machineID, sessionID string) bool {
	for _, a := range t.Agents {
		if a.MachineID == machineID && a.SessionID == sessionID {
			return a.ReleasedAt != nil || a.DismissedAt != nil
		}
	}
	return false
}

// NeedsAcceptance reports whether t's open work closes only by an acceptance: it was handed out, planned or given
// criteria, or an Agent works or worked on it. A ledger alone (a wait on a personal to-do) is no such work.
func (t Todo) NeedsAcceptance() bool {
	if t.DoneAt != nil {
		return false
	}
	if _, seated := t.SupervisorAgent(); seated {
		return true
	}
	return t.Supervision != nil && (t.Origin != "" || t.PlanID != "" || len(t.Supervision.DoneWhen) > 0 ||
		slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.DismissedAt == nil }))
}

// isConcern: t is a concern.
func (t Todo) IsConcern() bool { return t.Kind == managerstore.KindConcern }

// setPlan takes the plan of row (a stored todo, or one made in memory), the project it is in (todo_project.go), when
// the owner last saw it (todo_seen.go) and their restore and Someday.
func (t *Todo) SetPlan(row managerstore.TodoRow) {
	t.DueAt, t.DueDate = row.DueAt, ""
	if row.DueDate != nil {
		t.DueDate = row.DueDate.UTC().Format(DueDateLayout)
	}
	t.RemindAt, t.RemindedAt, t.Priority = row.RemindAt, row.RemindedAt, row.Priority
	t.Project = row.Project
	t.Kind = row.Kind
	t.SeenAt, t.PinnedAt = row.SeenAt, row.PinnedAt
	t.RestoredAt, t.SomedayUntil = row.RestoredAt, row.SomedayUntil
	t.InboxItem = row.InboxItem
	t.PartOf, t.After = row.PartOf, slices.Clone(row.After)
	t.RequireAcceptedAfter, t.SupervisorChoice = row.RequireAcceptedAfter, row.SupervisorChoice
	t.Responsible = todorecord.ClonePtr(row.Responsible)
	t.RoomID, t.PublicTitle = row.RoomID, row.PublicTitle
}

// keepPlan writes t's plan, project and the owner's marks (seen, restored, Someday) into row: a row made in memory for a
// change that is not to them keeps them.
func (t *Todo) KeepPlan(row *managerstore.TodoRow) {
	row.DueAt, row.DueDate = t.DueAt, nil
	if d, err := time.Parse(DueDateLayout, t.DueDate); err == nil {
		row.DueDate = &d
	}
	row.RemindAt, row.RemindedAt, row.Priority = t.RemindAt, t.RemindedAt, t.Priority
	row.Project = t.Project
	row.Kind = t.Kind
	row.SeenAt, row.PinnedAt = t.SeenAt, t.PinnedAt
	row.RestoredAt, row.SomedayUntil = t.RestoredAt, t.SomedayUntil
	row.InboxItem = t.InboxItem
	row.PartOf, row.After = t.PartOf, slices.Clone(t.After)
	row.RequireAcceptedAfter, row.SupervisorChoice = t.RequireAcceptedAfter, t.SupervisorChoice
	row.Responsible = todorecord.ClonePtr(t.Responsible)
	row.RoomID, row.PublicTitle = t.RoomID, t.PublicTitle
}

func (t Todo) AwaitingMain() bool {
	v := t.Supervision
	r := v.LastReview()
	return t.DoneAt == nil && r != nil && v.State == MainCloseout && r.Verdict == v.State &&
		v.Control.Closeout != nil && (t.ReopenedAt == nil || r.At.After(*t.ReopenedAt))
}

// held: the work is finished as asked but not out yet.
func (d *TodoDelivery) Held() bool {
	return d != nil && (d.State == DeliveryPR || d.State == DeliveryMerged || d.State == DeliveryOff)
}

func (d *TodoDelivery) WaitsForOwner() bool {
	return d.Held() && d.Unblock == UnblockUser
}

func Snapshot(t *Todo) Todo {
	out := *t
	if t.PlanPending && t.DoneAt == nil && !t.StageVerified && StageIndex(t.Stage) <= StageIndex("develop") {
		out.Stage = "plan" // approval is current, not a rollback of the stored forward-only stage
	}
	if t.DoneAt != nil {
		da := *t.DoneAt
		out.DoneAt = &da
	}
	if t.ReopenedAt != nil {
		ra := *t.ReopenedAt
		out.ReopenedAt = &ra
	}
	if t.CancelledAt != nil {
		ca := *t.CancelledAt
		out.CancelledAt = &ca
	}
	if t.RestoredAt != nil {
		ra := *t.RestoredAt
		out.RestoredAt = &ra
	}
	if t.SomedayUntil != nil {
		su := *t.SomedayUntil
		out.SomedayUntil = &su
	}
	out.Spaces = make([]TodoSpace, len(t.Spaces))
	copy(out.Spaces, t.Spaces)
	out.After = slices.Clone(t.After)
	out.RelatedIDs = slices.Clone(t.RelatedIDs)
	out.Images = slices.Clone(t.Images)
	out.Agents = make([]TodoAgent, len(t.Agents))
	for i, a := range t.Agents {
		out.Agents[i] = a
		if a.ReleasedAt != nil {
			ra := *a.ReleasedAt
			out.Agents[i].ReleasedAt = &ra
		}
		if a.DismissedAt != nil {
			da := *a.DismissedAt
			out.Agents[i].DismissedAt = &da
		}
		out.Agents[i].Assignment = a.Assignment.Clone()
	}
	out.Supervision = t.Supervision.Clone()
	if t.Thread != nil {
		th := *t.Thread
		out.Thread = &th
	}
	if t.Source != nil {
		src := *t.Source
		out.Source = &src
	}
	out.Responsible = todorecord.ClonePtr(t.Responsible)
	out.fenceHolds()
	return out
}
