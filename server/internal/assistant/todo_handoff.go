package assistant

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A handoff park has its own source. In particular, the PR and external-reply
// observers must never treat its title or check as external wait evidence.
const (
	parkTodoHandoff = "todo_handoff"
)

type taskHandoffRequest struct {
	TodoID          string `json:"todo_id"`
	ReceivingTodoID string `json:"receiving_todo_id"`
	Head            string `json:"head"`
	Check           string `json:"check"`
	Until           string `json:"until"`
}

type taskHandoffTarget = supervision.TaskHandoffTarget
type taskHandoff = supervision.TaskHandoff

type preparedHandoff struct {
	taskHandoff
	origin   string
	reviewAt time.Time
	working  time.Time
	until    time.Time
}

type agentSendReply struct {
	Input            proto.InputReceipt `json:"input_receipt"`
	InteractionHeld  bool               `json:"held_for_interaction"`
	OK               bool               `json:"ok"`
	Queued           bool               `json:"queued"`
	CompactAfterTurn bool               `json:"compact_after_turn"`
	Compacted        bool               `json:"compacted"`
}

func (s *Service) handoffOwnerWait(t Todo) bool {
	a, ok := s.askCopy(t.ID)
	return ok && !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() && !acceptAskStale(&a, t) && !acceptAskEnded(&a, t)
}

func (s *Service) handoffWork(id string) time.Time {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	return s.tasks.working[id]
}

func (s *Service) prepareTaskHandoff(ctx context.Context, self, machine, session string, req taskHandoffRequest) (*preparedHandoff, error) {
	req.TodoID, req.ReceivingTodoID = strings.TrimSpace(req.TodoID), strings.TrimSpace(req.ReceivingTodoID)
	req.Head, req.Check = strings.ToLower(strings.TrimSpace(req.Head)), strings.TrimSpace(req.Check)
	if _, err := hex.DecodeString(req.Head); err != nil || len(req.Head) != 40 && len(req.Head) != 64 {
		return nil, fmt.Errorf("handoff head must be a full commit ID")
	}
	if req.TodoID == "" || req.ReceivingTodoID == "" || req.TodoID == req.ReceivingTodoID ||
		req.Check == "" || len([]rune(req.Check)) > 200 || strings.TrimSpace(req.Until) == "" {
		return nil, fmt.Errorf("handoff requires two distinct to-dos, a check of up to 200 characters and a deadline")
	}
	until, err := parseParkUntil(req.Until, time.Now())
	if err != nil {
		return nil, err
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	origin, ok := s.todoNow(req.TodoID)
	if !ok || origin.DoneAt != nil || origin.Supervision == nil || self == "" || origin.Supervision.Supervisor != self {
		return nil, fmt.Errorf("handoff requires an open to-do that this conversation supervises")
	}
	if s.handoffOwnerWait(origin) {
		return nil, fmt.Errorf("the originating to-do already has a decision or review in progress")
	}
	working := s.handoffWork(origin.ID)
	runs, reached := s.taskAgentsReached(ctx, origin)
	runs = currentTaskAgents(runs, supersededAgents(origin, runs))
	if !reached || len(runs) == 0 {
		return nil, fmt.Errorf("could not confirm that the originating to-do has a stopped Agent")
	}
	for _, run := range runs {
		if run.State == proto.StateWorking || run.Status == proto.StatusWorking || run.State == proto.StateNeedsYou || run.PendingInteractions > 0 {
			return nil, fmt.Errorf("the originating to-do has an Agent working or waiting for an answer")
		}
	}
	receiving, ok := s.taskOf(ctx, machine, session)
	if !ok || receiving.ID != req.ReceivingTodoID || receiving.Cancelled() || receiving.Supervision == nil ||
		receiving.AgentAborted(machine, session) {
		return nil, fmt.Errorf("the receiving Agent must belong to the named open supervised to-do")
	}
	return &preparedHandoff{
		taskHandoff: taskHandoff{ID: "handoff_" + randomHex(16), Machine: machine, Session: session,
			Target: taskHandoffTarget{TodoID: receiving.ID, Title: clip(oneLine(receiving.Title), 120), Check: req.Check},
			Head:   req.Head, Round: origin.Supervision.Round},
		origin: origin.ID, reviewAt: origin.Supervision.UpdatedAt, working: working, until: until,
	}, nil
}

func (s *Service) sendTaskHandoff(ctx context.Context, reviewer string, h *preparedHandoff, params map[string]any, sent *agentSendReply) error {
	// A receiving Agent can report as soon as its input starts. Let its receipt
	// wait for the send acknowledgement and ledger write for this origin.
	s.tasks.reviews.acquire(h.origin)
	defer s.tasks.reviews.release(h.origin)
	if !s.handoffStillCurrent(h) {
		return fmt.Errorf("the originating to-do changed; nothing was sent")
	}
	receiving, ok := s.taskOf(ctx, h.Machine, h.Session)
	if !ok || receiving.ID != h.Target.TodoID || receiving.Cancelled() || receiving.AgentAborted(h.Machine, h.Session) {
		return fmt.Errorf("the receiving Agent no longer belongs to the named to-do; nothing was sent")
	}
	if err := s.call(ctx, h.Machine, DeviceSessionSend, params, sent); err != nil {
		if sendUnknown(err) {
			return fmt.Errorf("%w (handoff delivery is unconfirmed; no wait was recorded)", err)
		}
		return err
	}
	if !sent.OK {
		return fmt.Errorf("the node did not confirm the send; no handoff was recorded")
	}
	// Once acknowledged, persist even if the supervisor stopped waiting for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.recordTaskHandoff(ctx, reviewer, h); err != nil {
		return fmt.Errorf("the node accepted the message, but the wait could not be confirmed: %w", err)
	}
	return nil
}

func (s *Service) handoffStillCurrent(h *preparedHandoff) bool {
	t, ok := s.todoNow(h.origin)
	return ok && t.DoneAt == nil && t.Supervision != nil && t.Supervision.UpdatedAt.Equal(h.reviewAt) &&
		h.working.Equal(s.handoffWork(h.origin)) && !s.handoffOwnerWait(t) && time.Now().Before(h.until)
}

func (s *Service) recordTaskHandoff(ctx context.Context, reviewer string, h *preparedHandoff) error {
	s.tasks.completionMu.Lock()
	defer s.tasks.completionMu.Unlock()
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	receiving, ok := s.taskOf(ctx, h.Machine, h.Session)
	if !ok || receiving.ID != h.Target.TodoID || receiving.Cancelled() || receiving.AgentAborted(h.Machine, h.Session) {
		return fmt.Errorf("the receiving Agent no longer belongs to the named to-do")
	}
	recordedAt := time.Now().UTC()
	reason := i18n.T(s.lang(ctx), "assistant-tasks.handoff_wait", i18n.Args{"task": h.Target.Title, "check": h.Target.Check})
	_, changed, err := s.updateSupervision(ctx, h.origin, func(v *Supervision) bool {
		if !s.handoffStillCurrent(h) {
			return false
		}
		r := TaskReview{At: recordedAt, Verdict: reviewParked, WaitingOn: parkTodoHandoff, Reason: reason,
			Until: h.until, Parks: 1, Handoff: &h.taskHandoff, Reviewer: reviewer}
		v.State = reviewParked
		v.Reviews = append(v.Reviews, r)
		if len(v.Reviews) > 20 {
			v.Reviews = v.Reviews[len(v.Reviews)-20:]
		}
		return true
	})
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("the originating to-do or review changed")
	}
	s.logf("task %s: handoff %s confirmed for task %s", h.origin, h.ID, h.Target.TodoID)
	return nil
}

// handoffAnswered finds the handoff that machine/session's report answers: one addressed to this session, on a to-do
// whose supervisor still waits for it, whose full head commit the report names (in its text or evidence). h is nil when
// there is none; waiting is then the head of a handoff that waits on this session ("" when none does).
func (s *Service) handoffAnswered(ctx context.Context, machine, session, text string, evidence []string) (origin Todo, h *taskHandoff, waiting string, err error) {
	if err = s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, nil, "", err
	}
	words := hexWords.FindAllString(strings.ToLower(text+"\n"+strings.Join(evidence, "\n")), -1)
	var found []Todo
	for _, t := range s.todosWhere(ctx, "*", func(t *Todo) bool {
		return t.DoneAt == nil && t.Supervision != nil && handoffAddressed(t.Supervision, machine, session) != nil
	}) {
		cur := handoffAddressed(t.Supervision, machine, session)
		if t.Supervision.Parking() != nil {
			waiting = cur.Head
		}
		if slices.Contains(words, cur.Head) {
			found = append(found, t)
		}
	}
	if len(found) > 1 {
		return Todo{}, nil, "", fmt.Errorf("more than one to-do handoff to you names this head; report each in its own report")
	} else if len(found) == 0 {
		return Todo{}, nil, waiting, nil
	}
	return found[0], handoffAddressed(found[0].Supervision, machine, session), "", nil
}

var hexWords = lazyre.New(`[0-9a-f]{40,}`)

// handoffAddressed is the handoff v waits on or just got the result of, when it is addressed to machine/session.
func handoffAddressed(v *Supervision, machine, session string) *taskHandoff {
	h := v.HandoffResult()
	if p := v.Parking(); p != nil {
		h = p.Handoff
	}
	if h == nil || h.Machine != machine || h.Session != session {
		return nil
	}
	return h
}

// reportTaskHandoff records the receiving Agent's report as the result of handoff want of origin: done is received,
// blocked failed. Only the addressed Agent, still on the receiving to-do, before the deadline, for the exact head.
func (s *Service) reportTaskHandoff(ctx context.Context, machine, session string, origin Todo, want *taskHandoff, kind, text string, evidence []string, now time.Time) (string, error) {
	s.tasks.reviews.acquire(origin.ID)
	defer s.tasks.reviews.release(origin.ID)
	origin, ok := s.todoNow(origin.ID)
	if !ok || origin.DoneAt != nil {
		return "", fmt.Errorf("no current handoff for that to-do")
	}
	receiving, owns := s.taskOf(ctx, machine, session)
	matches := func(h *taskHandoff) bool {
		return h != nil && owns && !receiving.Cancelled() && !receiving.AgentAborted(machine, session) &&
			h.Target.TodoID == receiving.ID && h.Machine == machine && h.Session == session && h.ID == want.ID && h.Head == want.Head
	}
	if h := origin.Supervision.HandoffResult(); matches(h) {
		if h.Result != "received" && h.Result != "failed" {
			return "", fmt.Errorf("the handoff already ended (%s)", h.Result)
		}
		return "That handoff result is already recorded.", nil
	}
	p := origin.Supervision.Parking()
	if p == nil || !matches(p.Handoff) || !now.Before(p.Until) {
		return "", fmt.Errorf("no matching confirmed handoff; check the head you checked and that the to-do still waits for it")
	}
	outcome := "received"
	if kind == upReportBlocked {
		outcome = "failed"
	}
	for _, item := range evidence[:min(8, len(evidence))] {
		if item = clip(strings.TrimSpace(item), 300); item != "" {
			text += "\n" + item
		}
	}
	changed, err := s.finishTaskHandoff(ctx, origin.ID, p.Handoff.ID, outcome, clip(text, 3000), now)
	if err != nil {
		return "", err
	}
	if !changed {
		return "", fmt.Errorf("the originating to-do no longer waits for this handoff")
	}
	return "Handoff result recorded for the originating to-do's supervisor.", nil
}

// finishTaskHandoff rechecks the exact park while holding the lock shared
// with to-do completion and Agent reassignment. Only a current park can move.
func (s *Service) finishTaskHandoff(ctx context.Context, id, handoffID, result, detail string, now time.Time) (bool, error) {
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	v, changed, err := s.updateSupervision(ctx, id, func(v *Supervision) bool {
		p := v.Parking()
		t, ok := s.todoNow(id)
		if !ok || t.DoneAt != nil || p == nil || p.Handoff == nil || p.Handoff.ID != handoffID ||
			p.Handoff.Round != v.Round || s.handoffOwnerWait(t) {
			return false
		}
		h := p.Handoff
		target, exists := s.todoNow(h.Target.TodoID)
		switch {
		case !exists || target.Cancelled():
			result, detail = "cancelled", ""
		case target.StartError != "":
			result, detail = "failed", target.StartError
		case !now.Before(p.Until):
			result, detail = "expired", ""
		case result == "":
			return false // the receiving task still has time to reply
		default:
			bound, ok := s.taskOf(ctx, h.Machine, h.Session)
			if !ok || bound.ID != target.ID || bound.AgentAborted(h.Machine, h.Session) {
				return false // the caller no longer works on the receiving task
			}
		}
		h.Result, h.Detail = result, detail
		v.State = reviewPending
		return true
	})
	if changed {
		s.signal(handoffResultSignal(id, v.HandoffResult()))
		s.logf("task %s: handoff %s result %s", id, handoffID, result)
	}
	return changed, err
}

func (s *Service) checkTaskHandoff(ctx context.Context, t Todo, now time.Time) Todo {
	p := t.Supervision.Parking()
	if p == nil || p.Handoff == nil {
		return t
	}
	target, exists := s.todoNow(p.Handoff.Target.TodoID)
	if exists && !target.Cancelled() && target.StartError == "" && now.Before(p.Until) {
		return t
	}
	changed, err := s.finishTaskHandoff(ctx, t.ID, p.Handoff.ID, "", "", now)
	if err != nil {
		s.logf("task %s: handoff %s: %v", t.ID, p.Handoff.ID, err)
	}
	if changed {
		if cur, ok := s.todoNow(t.ID); ok {
			return cur
		}
	}
	return t
}

func handoffResultSignal(id string, h *taskHandoff) superviseSignal {
	return superviseSignal{Todo: id, Kind: sigWorkerStopped, Key: h.ID, Handoff: true}
}

func (s *Service) handoffResultsTold(ctx context.Context, signals []superviseSignal) {
	for _, g := range signals {
		if g.Kind != sigWorkerStopped || !g.Handoff {
			continue
		}
		if _, _, err := s.updateSupervision(ctx, g.Todo, func(v *Supervision) bool {
			h := v.HandoffResult()
			if h == nil || h.ID != g.Key || !h.ToldAt.IsZero() {
				return false
			}
			h.ToldAt = time.Now().UTC()
			return true
		}); err != nil {
			s.logf("task %s: recording handoff result delivery: %v", g.Todo, err)
		}
	}
}

func handoffResultDetail(h *taskHandoff) string {
	return prompts.RenderTodoHandoffResult(prompts.TodoHandoffResult{
		Todo: h.Target.TodoID, Title: h.Target.Title, Head: h.Head, Check: h.Target.Check, Result: h.Result, Detail: h.Detail,
	})
}
