package assistant

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
)

// Delivery records how far a finished task shipped. The live delivery gate holds
// completion until the work is live and checked.

// Deliveries: how far a task's work went out.
const (
	deliveryLive   = todo.DeliveryLive   // live and checked
	deliveryPR     = todo.DeliveryPR     // stopped at a PR
	deliveryMerged = todo.DeliveryMerged // merged, not deployed (or not checked)
	deliveryOff    = todo.DeliveryOff    // deployed, off by default
	deliveryNone   = todo.DeliveryNone   // nothing to ship
)

// Who can unhold a delivery.
const (
	unblockUser  = todo.UnblockUser
	unblockAgent = "agent"
	unblockOther = "other"
	// unblockSupervisor: an owner hold an Agent (or the done judge) reported on a supervised task that its supervisor
	// has not reviewed yet (#13191). It is read, never stored: currentDelivery derives it from a recorded user hold.
	// Clients that do not know it treat it as not the owner's, as for agent and other.
	unblockSupervisor = "supervisor"
)

type TodoDelivery = todo.TodoDelivery

// deliveryClosable: a task delivered so far may be closed.
func deliveryClosable(state string) bool { return state == deliveryLive || state == deliveryNone }

// deliveryStates are the states an Agent may report (report_to_supervisor's delivery).
var deliveryStates = []string{deliveryLive, deliveryPR, deliveryMerged, deliveryOff, deliveryNone}

// reportedDelivery is the delivery of task t's finished stretch of work: what its Agent reported
// (report_to_supervisor's delivery, kept on the to-do), else nothing to ship. No reply's words are read.
func reportedDelivery(t Todo) TodoDelivery {
	d := TodoDelivery{State: deliveryNone}
	if t.Delivery != nil && slices.Contains(deliveryStates, t.Delivery.State) {
		d = *t.Delivery
	}
	if deliveryClosable(d.State) {
		d.Gate, d.Unblock = "", ""
	}
	return d
}

// deliveryStage is the stage bar's step a delivery shows at least (reports.go).
func deliveryStage(state string) string {
	switch state {
	case deliveryPR:
		return "review"
	case deliveryMerged:
		return "merge"
	case deliveryOff, deliveryLive:
		return "deploy"
	}
	return ""
}

// setTaskDelivery keeps d as task id's delivery, with its stages (the same setting), and on the todo.
// False leaves the previous state intact so deterministic supervision cannot consume a failed write.
func (s *Service) setTaskDelivery(ctx context.Context, id string, d TodoDelivery) bool {
	var reviewedAt time.Time // the latest review: a hold told to the supervisor before it is told again (#13191)
	if t, ok := s.todoNow(id); ok {
		if r := t.Supervision.LastReview(); r != nil {
			reviewedAt = r.At
		}
	}
	b := &s.reports
	b.stageWriting.Lock()
	defer b.stageWriting.Unlock()
	b.mu.Lock()
	if !s.loadStagesLocked(ctx) {
		b.mu.Unlock()
		s.logf("task %s: delivery %s not kept: the stages could not be read", id, d.State)
		return false
	}
	cur := b.stages[id]
	// A later owner hold can ask for the same action again after a review cleared it.
	if dd := cur.Delivery; dd != nil && dd.State == d.State && dd.Gate == d.Gate && dd.Unblock == d.Unblock &&
		(d.Unblock != unblockUser || !d.At.After(dd.At)) {
		b.mu.Unlock()
		return true
	}
	if dd := cur.Delivery; dd != nil && dd.State == d.State && dd.Gate == d.Gate && dd.Unblock == d.Unblock &&
		!dd.SupervisorTold.IsZero() && reviewedAt.Before(dd.SupervisorTold) {
		// The same owner hold again with no review since its supervisor was told: not news for the supervisor.
		d.SupervisorTold = dd.SupervisorTold
	}
	cur.Delivery = &d
	if stage := deliveryStage(d.State); stageIndex(stage) > stageIndex(cur.Stage) {
		cur.Stage = stage
	}
	next := maps.Clone(b.stages)
	next[id] = cur
	if st := s.store(); st != nil {
		if err := st.PutSetting(ctx, reportStagesKey, next); err != nil {
			s.logf("task %s: delivery: %v", id, err)
			b.mu.Unlock()
			return false
		}
	}
	b.stages = next
	b.mu.Unlock()
	todoEdit := s.todos.Edit()
	if t := todoEdit.Item(id); t != nil {
		t.Delivery, t.Stage = &d, cur.Stage
	}
	todoEdit.Close()
	s.todosChanged(ctx)
	return true
}

// Delivery gate tiers (assistant.delivery_gate): how far a PR/Issue-backed task must go before task_review accepted
// closes it. "merged" is the default; "live" matches legacy assistant.done_needs_delivery=true; "off" disables the
// gate (legacy assistant.done_needs_delivery=false).
const (
	deliveryGateOff    = "off"
	deliveryGateMerged = "merged"
	deliveryGateLive   = "live"
)

var deliveryGates = []string{deliveryGateOff, deliveryGateMerged, deliveryGateLive}

// deliveryGateOf resolves the effective delivery tier from v, preserving backward compatibility with the
// legacy boolean done_needs_delivery setting (true -> live, explicit false -> off, both unset -> merged).
func deliveryGateOf(v Settings) string {
	if v.DeliveryGate != nil && slices.Contains(deliveryGates, *v.DeliveryGate) {
		return *v.DeliveryGate
	}
	if v.DoneNeedsDelivery != nil {
		if *v.DoneNeedsDelivery {
			return deliveryGateLive
		}
		return deliveryGateOff
	}
	return deliveryGateMerged
}

// deliveryGate is the effective delivery gate (off, merged or live; merged by default).
func (s *Service) deliveryGate(ctx context.Context) string {
	return deliveryGateOf(s.settings(ctx))
}

// doneNeedsDelivery: a finished task closes only once live and checked (delivery_gate == live, or legacy
// assistant.done_needs_delivery == true; false by default).
func (s *Service) doneNeedsDelivery(ctx context.Context) bool {
	return s.deliveryGate(ctx) == deliveryGateLive
}

var deliveryLabels = map[string]string{deliveryPR: "stopped at the PR", deliveryMerged: "merged but not live", deliveryOff: "shipped off by default, awaiting enablement"}

var unblockLabels = map[string]string{unblockUser: "needs the user's nod", unblockAgent: "the Agent can carry on by itself", unblockOther: "waiting on someone else / CI / environment",
	unblockSupervisor: "the Agent says it needs the user's nod; the supervisor has not judged yet and no card was opened for the user"}

// currentDelivery combines the recorded delivery hold with the latest supervision review.
func currentDelivery(t Todo) *TodoDelivery {
	if !t.Delivery.Held() {
		return t.Delivery
	}
	d := *t.Delivery
	if t.DoneAt != nil {
		d.Gate, d.Unblock = "", ""
		return &d
	}
	d.SupervisorTold = time.Time{}
	v := t.Supervision
	r := v.LastReview()
	if r != nil {
		switch {
		case v.Parking() != nil && slices.Contains(parkWaitingOn, r.WaitingOn):
			d.Gate, d.Unblock = r.Reason, unblockOther
		case d.Unblock == unblockUser && !r.At.Before(d.At) &&
			(r.Verdict == verdictNeedsUser || r.Verdict == reviewParked || r.Verdict == reviewRework):
			// Rework or an ended wait supersedes the earlier owner gate until a new judgment supplies one.
			d.Gate, d.Unblock = "", unblockAgent
		}
	}
	if d.Unblock == unblockUser && supervisedHold(t, r) {
		d.Unblock = unblockSupervisor
	}
	return &d
}

// supervisedHold: task t has a supervisor and its latest review r (nil for none) came before its recorded delivery
// hold. A hold an Agent or the done judge reported goes to the supervisor first, which can forward an interaction,
// report the question to its parent, park the task or send the work on (#13191).
// An unsupervised task keeps its owner hold (#10787).
func supervisedHold(t Todo, r *TaskReview) bool {
	return t.Supervision != nil && t.Supervision.Supervisor != "" && t.Delivery != nil &&
		(r == nil || r.At.Before(t.Delivery.At))
}

// namesPR: the to-do agent machine/session works on already names a pull or merge request, so a report may say its work
// stopped at it without giving the URL again. A session with no to-do (nothing records its delivery) passes.
func (s *Service) namesPR(machine, session string) bool {
	id := s.activeTodoOf(machine, session)
	if id == "" {
		return true
	}
	t, ok := s.todoNow(id)
	return !ok || t.PRURL != ""
}

// deliveryUnfiled: a closed to-do whose delivery stopped short of live and that the owner has not yet filed under Done
// (seen since it closed): the list keeps it as waiting on that delivery (todo/projection delivering).
func deliveryUnfiled(t Todo) bool {
	d := t.Delivery
	if d == nil || t.DoneAt == nil || t.SeenAt != nil && !t.SeenAt.Before(*t.DoneAt) {
		return false
	}
	return d.State == deliveryMerged || d.State == deliveryOff || d.State == deliveryPR && t.PRURL != ""
}
