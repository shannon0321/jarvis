package assistant

import (
	"cmp"
	"context"
)

// What supervision costs per accepted task (#5086, step K1 of docs/assistant/assistant.md;
// docs/assistant/assistant.md "Supervision by model"): per model and effort the reviewing conversation ran on, how
// many tasks it accepted, how many of those were reopened within a day and how many rework rounds they took; and per
// day and supervisor conversation, the tasks it accepted next to the output tokens it generated. Work events like the
// rest of availability.go, no new table: one per task_review, and the round event's own model, effort and output
// count.
//
// The tokens are not attributed to tasks: nothing recorded says which task a supervisor's turn was spent on (a
// supervision message gathers several tasks' signals, the token counts are per conversation or per machine), so the
// read puts a conversation's day of output next to that day's acceptances and leaves the division to the reader.
const (
	// taskReviewedEvent: a conversation or a task leader's agent gave a task_review. Detail: todo, verdict (as
	// written: a rework past its rounds is needs_user), round (the task's rework rounds so far in all, as its ledger
	// counts them), rework_rounds (those since the task was last accepted: what this acceptance took), conversation
	// (the reviewer), role (the supervisor* constants), model and effort (what the reviewer ran on, supervisorRuns;
	// absent when not known). An acceptance is recorded once it closed the task: not of a task that was closed
	// already, nor when the close failed or closed nothing (a concern).
	taskReviewedEvent = "task_reviewed"
)

// Which supervisor a reviewing conversation is.
const (
	supervisorMain       = "main"
	supervisorOther      = "conversation" // a side conversation reviewing what it handed out
	supervisorTaskLeader = "task_leader"  // a task leader's agent reviewing its workers (task_leader.go)
	supervisorHub        = "hub"          // the hub's own checks accepting: no conversation, no model
)

// supervisorRole is which supervisor conversation id is.
func (s *Service) supervisorRole(ctx context.Context, id string) string {
	if s.isMain(ctx, id) {
		return supervisorMain
	}
	return supervisorOther
}

// supervisorRuns reads a conversation's listed model and effort. Main can fall
// back to its configured model purpose when the node omits either value.
func (s *Service) supervisorRuns(ctx context.Context, id, role string) (model, effort string) {
	if c, ok := s.nodeSession(s.settings(ctx).MachineID, id); ok {
		model, effort = c.Model, c.Effort
	}
	if role == supervisorMain && (model == "" || effort == "") {
		if b, err := s.resolveModel(ctx, "assistant"); err == nil {
			model, effort = cmp.Or(model, b.Model), cmp.Or(effort, b.Effort)
		}
	}
	return model, effort
}

// reworkedSinceAccepted is how many times the task was sent back since it was last accepted (by anyone: a
// conversation, a task leader, the independent reviewer), the review just written counted when it is a rework and
// passed over when it is the acceptance being recorded. Out of the ledger's reviews, of which it keeps the last 20.
func reworkedSinceAccepted(v Supervision) int {
	n := 0
	for i := len(v.Reviews) - 1; i >= 0; i-- {
		switch r := v.Reviews[i]; {
		case r.Verdict == reviewRework:
			n++
		case r.Verdict == reviewAccepted && i < len(v.Reviews)-1:
			return n
		}
	}
	return n
}

// taskReviewed records conversation self's review of task todo: verdict as written, v the task's ledger after it.
func (s *Service) taskReviewed(ctx context.Context, self, todo, verdict string, v Supervision) {
	if hubActing(ctx) {
		s.reviewRecorded(todo, verdict, v, reviewerHub, supervisorHub, "", "")
		return
	}
	role := s.supervisorRole(ctx, self)
	model, effort := s.supervisorRuns(ctx, self, role)
	s.reviewRecorded(todo, verdict, v, self, role, model, effort)
}

// leaderTaskReviewed records task leader agent lead's review of its worker task todo, by what the agent's node lists
// it running on.
func (s *Service) leaderTaskReviewed(ctx context.Context, lead TodoAgent, todo, verdict string, v Supervision) {
	if hubActing(ctx) {
		s.reviewRecorded(todo, verdict, v, reviewerHub, supervisorHub, "", "")
		return
	}
	var model, effort string
	if c, ok := s.nodeSession(lead.MachineID, lead.SessionID); ok {
		model, effort = c.Model, c.Effort
	}
	s.reviewRecorded(todo, verdict, v, lead.SessionID, supervisorTaskLeader, model, effort)
}

func (s *Service) reviewRecorded(todo, verdict string, v Supervision, reviewer, role, model, effort string) {
	detail := map[string]any{"todo": todo, "verdict": verdict, "round": v.Round, "rework_rounds": reworkedSinceAccepted(v),
		"conversation": reviewer, "role": role}
	if model != "" {
		detail["model"] = model
	}
	if effort != "" {
		detail["effort"] = effort
	}
	s.workEvent("", "", taskReviewedEvent, detail)
}

// roundRan adds to a round event's detail what machine's conversation session ran on as the round ended, as its node
// lists it: model, effort, and output_tokens, the output it has generated so far in all (Session.OutputTokens; the
// read takes the difference between two rounds). Each is left out while not known.
func (s *Service) roundRan(machine, session string, detail map[string]any) map[string]any {
	c, ok := s.nodeSession(machine, session)
	if !ok {
		return detail
	}
	if c.Model != "" {
		detail["model"] = c.Model
	}
	if c.Effort != "" {
		detail["effort"] = c.Effort
	}
	if c.OutputTokens > 0 {
		detail["output_tokens"] = c.OutputTokens
	}
	return detail
}

type supervisorModel struct {
	// Model and Effort: what the reviewer ran on when it accepted; "" when not known (the launcher's own default).
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Accepted: the acceptances in the window: a task_review that accepted a task and closed it. A task accepted,
	// reopened and accepted again is two.
	Accepted int `json:"accepted"`
	// Settled: those of them made at least supervisionReopenWithin before the read, whose day to be reopened in is
	// over. Reopened: the settled ones whose task was reopened within supervisionReopenWithin of the acceptance,
	// whichever way. Reopened over Settled is the same rule for every row, however long ago its model was in use.
	Settled  int `json:"settled"`
	Reopened int `json:"reopened"`
	// ReworkRounds: the times the accepted tasks were sent back between their previous acceptance (or their start)
	// and this one, whoever sent them back; ReworkRoundsPerTask is that over Accepted.
	ReworkRounds        int     `json:"rework_rounds"`
	ReworkRoundsPerTask float64 `json:"rework_rounds_per_task"`
}

type supervisorDay struct {
	Day          string `json:"day"`
	Conversation string `json:"conversation"`
	// Role: main, background, leader or conversation (a side conversation reviewing what it handed out). A task
	// leader's agent has no day: its rounds are not an assistant conversation's, so there is no output to put here.
	Role string `json:"role"`
	// Model and Effort: what the conversation ran on at the day's last round, else at its last review; "" when not
	// known.
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Accepted: the tasks the conversation accepted that day.
	Accepted int `json:"accepted"`
	// OutputTokens: the output tokens the conversation generated in the rounds that ended that day, all of them: its
	// talk with the owner too, and no input or cached tokens. Not a cost of the day's accepted tasks alone.
	OutputTokens int `json:"output_tokens"`
}
