package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

// turnInputKey carries what a send is to the turn it starts or joins, from a sender that knows better than the
// message's source: an owner's start, a relay carrying the owner's words. s.call notes it in the turn book.
type turnInputKey struct{}

func withTurnInput(ctx context.Context, in turnctx.Input) context.Context {
	return context.WithValue(ctx, turnInputKey{}, in)
}

// withTurn is ctx carrying the turn conversation is on (assistant/turnctx), unless it carries one already.
func (s *Service) withTurn(ctx context.Context, conversation string) context.Context {
	if _, known := turnctx.From(ctx); known {
		return ctx
	}
	if t, ok := s.turnCtx.Current(conversation); ok {
		return turnctx.With(ctx, t)
	}
	return ctx
}

// newTurnID is a fresh intent id for a message of Persona's (proto.MessageSource.TurnID).
func newTurnID() string { return "in_" + randomHex(8) }

// turnDelivered: in opened the conversation whose id the answer res brings, and it is what it is to that one's turn.
// An input into a conversation known before the send is noted before the node has it (s.call).
func (s *Service) turnDelivered(params any, res json.RawMessage, in *turnctx.Input) {
	if in == nil {
		return
	}
	p, _ := params.(map[string]any)
	id, _ := p["session_id"].(string)
	if id == "" {
		var out struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(res, &out) != nil {
			return
		}
		id = out.SessionID
	}
	s.turnMoved(id, func() { s.turnCtx.Delivered(id, *in) })
}

// roundsSeen takes a node's session list (setSessions).
func (s *Service) roundsSeen(list []proto.Session) { s.preempt.Seen(list, time.Now()) }

func (s *Service) ownerPreempts(id string) bool {
	return s.preempt.Preempts(id, time.Now()) != ""
}

func (s *Service) ownerSent(id string) { s.preempt.OwnerSent(id) }

// seenWorking: machine's last session list showed conversation id working.
func (s *Service) seenWorking(machine, id string) bool {
	if s.devs != nil {
		machine = s.devs.Canonical(machine)
	}
	return s.fleetPrevious(machine)[id].Status == proto.StatusWorking
}

func (s *Service) ownerInputRef(machine, session string) ownerfence.Ref {
	if s.devs != nil {
		machine = s.devs.Canonical(machine)
	}
	return ownerfence.Ref{Machine: machine, Session: session}
}

// ownerWords is the owner's typed text as the fence keeps it and a supervisor Agent is told it: secrets left out, clipped.
const redactedMark = "[redacted]"

func ownerWords(text string) string { return clip(redact.Strict(text, redactedMark), 1200) }

func (s *Service) recordDirectOwnerInput(p assistantwire.UserSpokeParams) {
	if p.MachineID == "" || p.SessionID == "" || strings.TrimSpace(p.Text) == "" {
		return
	}
	inputAt := time.Now()
	s.ownerInputs.Record(s.ownerInputRef(p.MachineID, p.SessionID), ownerfence.Input{
		At: inputAt, Text: ownerWords(p.Text), ClientMsgID: p.ClientMsgID, ByOwner: true,
	})
	in := turnctx.OfOwner(p.ClientMsgID, p.Text)
	if in.ID == "" {
		in.ID = newTurnID()
	}
	s.noteCausalInput(context.Background(), p.MachineID, p.SessionID, in)
	s.turnMoved(p.SessionID, func() { s.turnCtx.Delivered(p.SessionID, in) })
	if s.isMain(context.Background(), p.SessionID) {
		s.knowledge.OwnerTyped(context.Background(), p.Text) // a rule's quote is looked for in it
	}
	s.escalationAnswered(context.Background(), p.MachineID, p.SessionID, inputAt)
}

func (s *Service) reviewOwnerInput(ctx context.Context, t Todo, reviewer ownerfence.Ref) error {
	if hubActing(ctx) {
		return nil
	}
	for _, member := range todoWorkingMembers(t) {
		target := s.ownerInputRef(member.Machine, member.Session)
		action := s.ownerInputs.Action(reviewer, target)
		if input := s.ownerInputs.Check(action); input.ByOwner && input.RelayOf == 0 {
			return ownerfence.Refusal(input)
		}
	}
	return nil
}

// mainOwnerInput grants proxy authority only after the current main turn can read the exact authenticated input.
// A message still waiting in the main conversation's outbox does not give the earlier turn new authority.
func (s *Service) mainOwnerInput(ctx context.Context, supervisor ownerfence.Ref) ownerfence.Input {
	input := s.ownerInputs.Latest(supervisor)
	if input.Seq == 0 || !s.isMain(ctx, supervisor.Session) {
		return ownerfence.Input{}
	}
	// This is a dispatch preflight, not an interactive history read. Bound the
	// logical and durable history paths too, which can bypass the tool RPC limit.
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var page historyPage
	p := map[string]any{
		"session_id": supervisor.Session, "turns": 1, "lazy_images": true,
	}
	var err error
	if caller, ok := ctx.Value(logicalAuthenticatedKey{}).(logicalAuthenticated); ok &&
		caller.Machine == supervisor.Machine && caller.Session == supervisor.Session && caller.Lease != nil && caller.Lease.Load() {
		// The active physical segment is already authenticated by the held
		// epoch lease. The owner-input proof only needs that segment's tail.
		p["session_id"] = caller.PhysicalSession
		err = s.physicalHistoryCall(ctx, caller.PhysicalMachine, DeviceSessionItems, p, &page)
	} else {
		err = s.call(ctx, supervisor.Machine, DeviceSessionItems, p, &page)
	}
	if err != nil || page.Partial { // rows stored before say nothing of the current turn
		return ownerfence.Input{}
	}
	if ownerfence.MatchesOwnerInput(page.Items, input, ownerWords) {
		return input
	}
	return ownerfence.Input{}
}

func (s *Service) supervisoryAction(ctx context.Context, machine, self, targetMachine, targetSession string, askedAt ...time.Time) (context.Context, error) {
	a, err := s.ownerAction(ctx, machine, self, targetMachine, targetSession, askedAt...)
	if err == nil && len(askedAt) == 0 {
		err = s.workerQuestionAuthority(ctx, a)
	}
	return ownerfence.WithAction(ctx, a), err
}

func (s *Service) ownerAction(ctx context.Context, machine, self, targetMachine, targetSession string, askedAt ...time.Time) (ownerfence.Action, error) {
	supervisor := s.ownerInputRef(machine, self)
	a := s.ownerInputs.Action(supervisor, s.ownerInputRef(targetMachine, targetSession), askedAt...)
	a.StartedAt = time.Now()
	a.Owner = s.mainOwnerInput(ctx, supervisor)
	if input := s.ownerInputs.Check(a); input.Seq != 0 {
		return a, ownerfence.Refusal(input)
	}
	return a, nil
}

// admitSupervisedWrite rechecks after all confirmations, task lookups and resume preparation, at the node write.
// The same context survives offline task sends, compaction and interrupt-with-follow-up.
func (s *Service) admitSupervisedWrite(ctx context.Context, machine, method string, params any) error {
	a, ok := ownerfence.ActionOf(ctx)
	if !ok {
		return nil
	}
	session, text := ownerfence.WriteTarget(method, params)
	if session == "" || s.ownerInputRef(machine, session) != a.Target {
		return nil
	}
	if err := s.ownerInputs.CheckContext(ctx); err != nil {
		return err
	}
	if err := s.workerQuestionAuthority(ctx, a); err != nil {
		return err
	}
	var relayed ownerfence.Input
	if a.Owner.Seq != 0 && strings.TrimSpace(text) != "" && !exitText(text) {
		relayed = ownerfence.Input{At: time.Now(), Text: a.Owner.Text, ByOwner: true, RelayOf: a.Owner.Seq}
	}
	if input := s.ownerInputs.Admit(a, relayed); input.Seq != 0 {
		return ownerfence.Refusal(input)
	}
	return nil
}

func (r *askRoute) heldBy(cfg Settings, caller ownerfence.Ref) bool {
	return r.to != "" && cfg.mainNow(r.to) == r.to && (r.to == caller.Session || r.to == leaderRef(caller.Machine, caller.Session))
}

// A message carrying the owner's words follows the same edge as a card answer.
func (s *Service) workerQuestionAuthority(ctx context.Context, a ownerfence.Action) error {
	if a.Supervisor.Session == "" {
		return nil
	}
	cfg := s.settings(ctx)
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if !p.claimed && p.route != nil && p.ix.MachineID == a.Target.Machine && p.ix.SessionID == a.Target.Session && !p.route.heldBy(cfg, a.Supervisor) {
			s.fleet.mu.Unlock()
			return ownerfence.RoutedQuestionError(false)
		}
	}
	s.fleet.mu.Unlock()
	t, ok := s.taskOf(ctx, a.Target.Machine, a.Target.Session)
	if !ok || t.Supervision == nil {
		return nil
	}
	// Review and lifecycle operations have their own authority. An unrelated
	// side conversation cannot settle a report that waits for the parent.
	_, sending := ctx.Value(agentSendTextKey{}).(string)
	_, asked := t.Supervision.Control.Inputs[s.sessionKey(a.Target.Machine, a.Target.Session)]
	if !sending || !asked && !s.agentSupervised(t) && !isTodoSupervisorTurn(t, a.Target.Machine, a.Target.Session) {
		return nil
	}
	parent := askRoute{to: s.taskParent(t, a.Target.Machine, a.Target.Session, cfg)}
	if !parent.heldBy(cfg, a.Supervisor) {
		return ownerfence.RoutedQuestionError(false)
	}
	return nil
}

type agentSendTextKey struct{}

// withAgentSend carries only the sender's own words through delivery. A generated review instruction
// uses the same transport but is not a reply to an open question.
func withAgentSend(ctx context.Context, text string) context.Context {
	return context.WithValue(ctx, agentSendTextKey{}, text)
}

func (s *Service) supervisedWriteDelivered(ctx context.Context, machine, method string, params any) {
	a, ok := ownerfence.ActionOf(ctx)
	if !ok || s.canonical(machine) != a.Target.Machine {
		return
	}
	session, payload := ownerfence.WriteTarget(method, params)
	if session != a.Target.Session || strings.TrimSpace(payload) == "" || exitText(payload) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	// A supervisor can sit on a hand-made goal with only its parts under supervision.
	t, ok := s.todoOfSession(ctx, a.Target.Machine, session)
	if !ok {
		return
	}
	to := leaderRef(a.Target.Machine, session)
	s.supervise.runs.NoteEffect(a.Supervisor.Session, t.ID, supervision.RunSummary{Action: supervision.EffectWorkerMessage, To: to}, time.Now())
	s.supervise.toldTurns.Answered(t.ID, a.Supervisor.Session)
	text, sent := ctx.Value(agentSendTextKey{}).(string)
	if !sent {
		return
	}
	if isTodoSupervisorTurn(t, a.Target.Machine, session) {
		s.mainAnswered(ctx, a, to, text)
		return
	}
	s.mainAdvancedTask(ctx, a.Supervisor.Session, t, a.StartedAt)
	s.answerWorkerInput(ctx, t, a, to, text)
}

func (s *Service) answerWorkerInput(ctx context.Context, t Todo, a ownerfence.Action, to, text string) {
	if t.Supervision == nil {
		return
	}
	q, ok := t.Supervision.Control.Inputs[to]
	if !ok || q.At.After(a.StartedAt) {
		return
	}
	by := a.Supervisor.Session
	if supervisorOf(t) == leaderRef(a.Supervisor.Machine, by) {
		by = supervisorOf(t)
	} else if !supervision.AssignedToConversation(supervisorOf(t), by) && !s.isMain(ctx, by) {
		return
	}
	reply := reportReply(by, to, q.ID, q.Text, text)
	if s.changeReports(ctx, t.ID, func(current Todo, c *supervision.Control) bool {
		if c.Inputs[to] != q || !current.HeldBy(a.Target.Machine, a.Target.Session, q.At) || supervisorOf(current) != supervisorOf(t) {
			return false
		}
		delete(c.Inputs, to)
		reply.keep(c)
		return true
	}) {
		s.supervisorDecisions(ctx, t.ID, reply)
	}
}

func (s *Service) workerAnswerApplied(machine, session, client string) {
	if client == "" {
		return
	}
	answer, ok := s.ownerInputs.TakeAnswer(s.ownerInputRef(machine, session), client)
	if !ok {
		return
	}
	s.inOrder(func() {
		ctx := withAgentSend(ownerfence.WithAction(context.Background(), answer.Action), answer.Text)
		s.supervisedWriteDelivered(ctx, machine, DeviceSessionSend, map[string]any{"session_id": session, "text": answer.Text})
	})
}
