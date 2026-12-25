package todorecord

import "time"

// BriefRequest is the owner's message that led to a task: its words as they wrote them (cut at briefRequestMax, then
// Truncated), when, and where the whole of it is (the conversation and the message's id in its transcript).
type BriefRequest struct {
	Text         string    `json:"text"`
	Truncated    bool      `json:"truncated,omitempty"`
	Part         bool      `json:"part,omitempty"` // a quoted passage from the source message
	At           time.Time `json:"at"`
	Conversation string    `json:"conversation,omitempty"`
	MessageID    string    `json:"message_id,omitempty"`
	// Via: the conversations that passed it on with agent_send / conversation_new before the work was handed
	// out (the first is where the owner wrote it), oldest first; empty when the owner spoke in the conversation that
	// handed it out (relay_quote.go, #3822). Relayed words are the owner's request, never their approval of a step.
	Via []string `json:"via,omitempty"`
}

// BriefEvent is one entry of a brief's log. A scope change says what changed and the criteria/estimate it left;
// dispatch starts one automatic task_plan round; completion records that round's first active completion and actual
// minutes; estimate_due and overdue record accepted supervisor delivery. A scope change's Effects are declared by the
// task from then on (todo_update's effects); Approval belongs only to one that added an effect the task had not declared.
type BriefEvent struct {
	At               time.Time             `json:"at"`
	Kind             string                `json:"kind"`
	Todo             string                `json:"todo_id,omitempty"`
	By               string                `json:"by,omitempty"` // the conversation that changed it
	Change           string                `json:"change,omitempty"`
	Why              string                `json:"why,omitempty"`
	DoneWhen         []string              `json:"done_when,omitempty"`
	ExpectMinutes    int                   `json:"expect_minutes,omitempty"`
	EstimateSource   string                `json:"estimate_source,omitempty"`
	EstimateEvidence *TaskEstimateEvidence `json:"estimate_evidence,omitempty"`
	// Dispatch records one task_plan round (source is task_plan; round_id names it); completion records its first
	// active completion report (source is report_to_supervisor, task_review or judge) and wall-clock actual_minutes.
	Source        string        `json:"source,omitempty"`
	PlanID        string        `json:"plan_id,omitempty"`
	RoundID       string        `json:"round_id,omitempty"`
	ActualMinutes int           `json:"actual_minutes,omitempty"`
	Added         []string      `json:"added,omitempty"`
	Dropped       []string      `json:"dropped,omitempty"`
	Effects       []string      `json:"effects,omitempty"` // a scope change's: the irreversible actions its criteria have the task take
	Approval      *BriefRequest `json:"approval,omitempty"`
	// Auto marks an estimate the hub extended on its own because the Agent was making progress (extendEstimate); it
	// keeps the clock where it was, and an estimate a supervisor or the owner sets starts the count again.
	Auto bool `json:"auto,omitempty"`
	// A supervision entry's (kind supervision, uplink): Act (send, rework, answer, attach, detach, move), the member's
	// session, Change the message's first 200 characters, and a rework's round and kind. By is the supervisor Agent.
	Act        string `json:"act,omitempty"`
	Member     string `json:"member,omitempty"`
	Round      int    `json:"round,omitempty"`
	ReworkKind string `json:"rework_kind,omitempty"`
}

// BriefCriterion is one criterion's result when the work ended: met, not_met, unchecked (nobody checked it), or dropped
// by a scope change (Change says which, ChangedAt when).
type BriefCriterion struct {
	Criterion string     `json:"criterion"`
	State     string     `json:"state"`
	Evidence  string     `json:"evidence,omitempty"`
	Change    string     `json:"change,omitempty"`
	ChangedAt *time.Time `json:"changed_at,omitempty"`
}

// BriefResult is how the work ended against its brief: each criterion, then what was done beyond it.
type BriefResult struct {
	At       time.Time        `json:"at"`
	Todo     string           `json:"todo_id,omitempty"`
	By       string           `json:"by,omitempty"` // "judge": the done judge's own acceptance; "" the supervisor's review
	Verdict  string           `json:"verdict,omitempty"`
	Criteria []BriefCriterion `json:"criteria"`
	AlsoDone []string         `json:"also_done,omitempty"`
}

// BriefRecord is the part of a brief written once (the brief column): nothing changes it afterwards.
type BriefRecord struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	// Request: the owner's message, nil when the work was not started on one (StartedBy says by whom) or it could not
	// be read. Trigger is what the turn that handed the work out followed instead (supervision, followup, routine,
	// conversation, notice, meeting, wake), TriggerTitle its one line.
	Request          *BriefRequest         `json:"request,omitempty"`
	StartedBy        string                `json:"started_by"`
	Trigger          string                `json:"trigger,omitempty"`
	TriggerTitle     string                `json:"trigger_title,omitempty"`
	Conversation     string                `json:"conversation,omitempty"` // where it was handed out
	Goal             string                `json:"goal"`
	DoneWhen         []string              `json:"done_when"`
	ExpectMinutes    int                   `json:"expect_minutes,omitempty"`
	EstimateSource   string                `json:"estimate_source,omitempty"`
	EstimateEvidence *TaskEstimateEvidence `json:"estimate_evidence,omitempty"`
	// Reconstructed: made later from what the to-do still had (a task from before briefs): Handover is the prompt its
	// agent was handed, which is not the owner's words, and nothing else was invented.
	Reconstructed bool   `json:"reconstructed,omitempty"`
	Handover      string `json:"handover,omitempty"`
}

// TaskBrief is a brief as the apps get it on a to-do (brief) and on a plan's task before it starts: the record, its
// log, and what is in effect now.
type TaskBrief struct {
	BriefRecord
	Log    []BriefEvent `json:"log"`
	Result *BriefResult `json:"result,omitempty"`
	// Criteria and ExpectNow are done_when and expect_minutes as the scope changes left them; ClockAt is when its
	// clock last started (the hand-out, or the latest scope change) and DueAt when it runs out; Overdue: it ran out
	// and the supervisor was told.
	Criteria  []string `json:"criteria"`
	ExpectNow int      `json:"expect_minutes_now,omitempty"`
	// EstimateSourceNow, EstimateClockAt and EstimateDueAt describe the automatic review clock, not the older
	// overdue clock below. Empty for manual or pre-feature work until a task_plan dispatch makes it eligible.
	EstimateSourceNow   string                `json:"estimate_source_now,omitempty"`
	EstimateEvidenceNow *TaskEstimateEvidence `json:"estimate_evidence_now,omitempty"`
	EstimateClockAt     time.Time             `json:"estimate_clock_at,omitzero"`
	EstimateDueAt       time.Time             `json:"estimate_due_at,omitzero"`
	EstimateDueToldAt   *time.Time            `json:"estimate_due_told_at,omitempty"`
	// EstimateAutoExtended: how often the hub extended the estimate on its own since a supervisor or the owner last set it.
	EstimateAutoExtended int        `json:"estimate_auto_extended,omitempty"`
	ActualMinutes        int        `json:"actual_minutes,omitempty"`
	CompletionReported   *time.Time `json:"completion_reported_at,omitempty"`
	ClockAt              time.Time  `json:"clock_at"`
	DueAt                time.Time  `json:"due_at"`
	Overdue              *time.Time `json:"overdue_at,omitempty"`
}

// LineageStep is one to-do of a brief's lineage: who worked on it, from when to when, and why it stopped ("" while it
// goes on). Continues is the to-do it took the work over from.
type LineageStep struct {
	TodoID    string     `json:"todo_id"`
	Title     string     `json:"title,omitempty"`
	Agent     string     `json:"agent,omitempty"`
	Machine   string     `json:"machine,omitempty"`
	Session   string     `json:"session_id,omitempty"`
	Started   time.Time  `json:"started"`
	Ended     *time.Time `json:"ended,omitempty"`
	Why       string     `json:"why,omitempty"`
	Continues string     `json:"continues,omitempty"`
	// SupersededBy: the to-do that took its work over (Why is then the reason that one gave); it may still be open,
	// when the other was split off it.
	SupersededBy string `json:"superseded_by,omitempty"`
	Current      bool   `json:"current,omitempty"` // the to-do this lineage was asked for
}

type TaskEstimateEvidence struct {
	Minutes     int    `json:"minutes"`
	SampleCount int    `json:"sample_count"`
	Cohort      string `json:"cohort"`
}
