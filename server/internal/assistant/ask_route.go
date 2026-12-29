package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

// A card belongs to its direct adjudicator until answered or reassigned.
type askRoute struct {
	todo, to string
}

func routable(ix proto.Interaction) bool {
	return askroute.Routable(ix, asksForInput)
}

// asksForInput: ix really asks something. An agent's own question waits for input by itself; a manager work card asks
// only when it contains a question mark or at least two non-canned options.
func asksForInput(ix proto.Interaction) bool {
	if ix.ToolName != workCardTool {
		return true
	}
	for _, q := range ix.Questions {
		if strings.ContainsAny(q.Question, "?？") { // i18n-ignore: question mark punctuation check
			return true
		}
		own := 0
		for _, o := range q.Options {
			if _, canned := answerKeys[canonicalAnswer(o.Label)]; !canned {
				own++
			}
		}
		if own >= 2 {
			return true
		}
	}
	return false
}

func (s *Service) questionRoute(ctx context.Context, ix proto.Interaction) string {
	switch hookwire.Action(ix.HookRoute) {
	case hookwire.AskOwner:
		return sessioncap.OwnerDirect
	case hookwire.AskSupervisor:
		return sessioncap.SupervisorFirst
	}
	switch ix.Kind {
	case proto.IxQuestion, proto.IxScreen, proto.IxPermission, proto.IxPlan:
		if profile, err := s.toolSession(ctx, ix.MachineID, ix.SessionID, s.ixInAssistant(ctx, ix), false); err == nil {
			return profile.Session.Policy.(sessioncap.Policy).QuestionRoute()
		}
	}
	return ""
}

// taskParent resolves the current assignment for questions, reports and replies.
// The supervisor role belongs to the session, including on a task it shares with its workers.
func (s *Service) taskParent(t Todo, machine, session string, cfg Settings) string {
	if isTodoSupervisorTurn(t, machine, session) {
		return sessioncap.KindSupervisor.Authority().Recipient(cfg.Main, "")
	}
	supervisor := t.Supervision.Supervisor
	if lead, _, ok := s.leaderSupervisor(t); ok {
		supervisor = leaderRef(lead.MachineID, lead.SessionID)
	}
	_, _, agent := parseLeaderRef(supervisor)
	// A scheduled conversation may itself own the direct assignment.
	conversation := cmp.Or(cfg.mainNow(supervisor), cfg.Main)
	return sessioncap.Member(true, agent).Recipient(conversation, supervisor)
}

func (s *Service) questionSupervisor(ctx context.Context, ix proto.Interaction) (todo, to string, ok bool) {
	cfg := s.settings(ctx)
	main := cfg.Main
	if ix.SessionID == main && s.sameMachine(ix.MachineID, cfg.mainRouteMachine()) || s.ensureTodosLoaded(ctx) != nil {
		return "", "", false
	}
	machine := s.canonical(ix.MachineID)
	if root, _, ok := s.leaderTask(ctx, machine, ix.SessionID); ok {
		return root.ID, sessioncap.KindSupervisor.Authority().Recipient(main, ""), true
	}
	t, ok := s.openTodoOfAgent(machine, ix.SessionID)
	if !ok || t.Cancelled() || t.Supervision == nil {
		return "", "", false
	}
	return t.ID, s.taskParent(t, machine, ix.SessionID, cfg), true
}

func (s *Service) routeAsk(ctx context.Context, ix proto.Interaction) bool {
	s.fleet.mu.Lock()
	p := s.fleet.interactions[ix.ID]
	reserved := p != nil && (p.prepared != nil || p.managerOwned)
	s.fleet.mu.Unlock()
	if reserved || reservedCard(ix) || !routable(ix) {
		return false
	}
	s.supervise.routingMu.Lock()
	defer s.supervise.routingMu.Unlock()
	todo, to, ok := s.questionSupervisor(ctx, ix)
	if !ok {
		return false
	}
	s.fleet.mu.Lock()
	p = s.fleet.interactions[ix.ID]
	if p == nil || p.claimed || p.told || !p.ix.CreatedAt.Equal(ix.CreatedAt) {
		s.fleet.mu.Unlock()
		return false
	}
	p.route = &askRoute{todo: todo, to: to}
	p.ix.Delegating, p.ix.SupervisorPending = true, true
	shown := p.ix
	s.fleet.mu.Unlock()
	s.show(shown)
	s.signal(s.askSignal(todo, to, ix))
	return true
}

func (s *Service) askSignal(todo, to string, ix proto.Interaction) superviseSignal {
	return superviseSignal{Todo: todo, Kind: sigWorkerInput, To: to, SupervisorUp: s.isLeaderSession(ix.MachineID, ix.SessionID),
		Machine: ix.MachineID, Session: ix.SessionID, Key: ix.ID}
}

// heldAsks are the cards of task todo waiting with conversation to, oldest first, as a supervision entry lists them.
func (s *Service) heldAsks(todo, to string) []prompts.SuperviseAsk {
	var list []proto.Interaction
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if r := p.route; r != nil && !p.claimed && r.todo == todo && r.to == to {
			list = append(list, p.ix)
		}
	}
	s.fleet.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	out := make([]prompts.SuperviseAsk, 0, len(list))
	for _, ix := range list {
		out = append(out, prompts.SuperviseAsk{ID: ix.ID, Kind: ix.Kind, Machine: s.machineName(ix.MachineID),
			Session: ix.SessionID, Text: noticeAsk(ix)})
	}
	return out
}

// routedTo returns the current task only to the holder of this card.
func (s *Service) routedTo(id, self string) (string, bool) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[id]
	if p == nil || p.route == nil || p.claimed || p.route.to != self {
		return "", false
	}
	return p.route.todo, true
}

// waitingCards selects cards held by the specified supervisor.
func (s *Service) waitingCards(todo, recipient string) []string {
	var ids []string
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	for id, p := range s.fleet.interactions {
		if r := p.route; r != nil && r.todo == todo && (recipient == "" || r.to == recipient) && !p.claimed && !p.told {
			ids = append(ids, id)
		}
	}
	return ids
}

// toolAskEscalate retains Main's standing-grant check and the fenced rework
// budget decision. Neither operation releases an Agent's card to the owner.
func (s *Service) toolAskEscalate(ctx context.Context, self string, args json.RawMessage) (string, error) {
	if !s.isMain(ctx, self) {
		return "", errLeaderScope
	}
	a, err := hookengine.ReadEscalation(args)
	if err != nil {
		return "", err
	}
	t, ok, err := s.todo(ctx, strings.TrimSpace(a.TodoID))
	if err != nil {
		return "", err
	}
	if !ok || t.DoneAt != nil || t.Supervision == nil {
		return "", fmt.Errorf("no open supervised task %s", a.TodoID)
	}
	ids := s.waitingCards(t.ID, self)
	intents, err := standingIntents(args, true, ids)
	if err != nil {
		return "", err
	}
	_, result := s.hooks(ctx).Escalation(ctx, hookwire.SessionContext{SessionID: self, TodoID: t.ID}, a)
	if err := result.Err(); err != nil {
		return "", err
	}
	if len(intents) != 0 {
		answered := s.standingAnswered(ids, intents)
		if len(answered) != 0 {
			return fmt.Sprintf("The user's standing authorization answered card(s) %s of task %s.", strings.Join(answered, ", "), t.ID), nil
		}
	}
	if open, _ := openTodoEscalation(t); open != nil && open.ReworkRound != 0 && len(ids) == 0 {
		return s.askReworkOwner(ctx, t.ID, open)
	}
	return "", fmt.Errorf("task %s: use decision_request with todo_id to ask the owner, then answer your direct report", t.ID)
}

// escalateWorkerAsk reports the supervisor's question to Main. The worker
// keeps waiting on that same supervisor, including after Main replies.
func (s *Service) escalateWorkerAsk(ctx context.Context, lead TodoAgent, t Todo, args json.RawMessage) (string, error) {
	a, err := hookengine.ReadEscalation(args)
	if err != nil {
		return "", err
	}
	self := leaderRef(lead.MachineID, lead.SessionID)
	if len(s.waitingCards(t.ID, self)) == 0 {
		return "", fmt.Errorf("task %s has no card waiting with you", t.ID)
	}
	a, result := s.hooks(ctx).Escalation(ctx, hookwire.SessionContext{SessionID: self, TodoID: t.ID}, a)
	if err := result.Err(); err != nil {
		return "", err
	}
	var evidence []string
	if a.Recommend != "" {
		evidence = []string{a.Recommend}
	}
	return s.reportToOrigin(ctx, lead.MachineID, lead.SessionID, t.ID, upReportQuestion, a.Reason, evidence, time.Now())
}

// ---- the answers, as the task's decisions ----

// A delivered reply has one excerpt for the timeline and one decision per question.
type supervisorReply struct {
	supervision.WorkerAnswer
	source, reason string
	pairs          []proto.QuestionAnswer
}

func newSupervisorReply(by, to, source string, pairs []proto.QuestionAnswer, reason string) supervisorReply {
	reason = redact.Strict(reason, redactedMark)
	choices := make([]string, 0, len(pairs))
	for i := range pairs {
		pairs[i].Question = redact.Strict(pairs[i].Question, redactedMark)
		pairs[i].Answer = redact.Strict(pairs[i].Answer, redactedMark)
		choices = append(choices, pairs[i].Answer)
	}
	detail := strings.Join(choices, " · ")
	if why := oneLine(reason); detail != "" && why != "" {
		detail += " — " + why
	}
	return supervisorReply{WorkerAnswer: supervision.Answer(by, to, detail, time.Now().UTC()), source: source, pairs: pairs, reason: reason}
}

func reportReply(by, to, source, question, text string) supervisorReply {
	return newSupervisorReply(by, to, source, []proto.QuestionAnswer{{Question: question, Answer: text}}, "")
}

func (r supervisorReply) keep(c *supervision.Control) {
	c.Answers = supervision.KeepAnswer(c.Answers, r.WorkerAnswer)
}

func (s *Service) askAnswered(ctx context.Context, todo, self string, ix proto.Interaction, answers map[string]string, reason string) {
	pairs := proto.QuestionAnswers(ix, proto.Resolution{Answers: answers})
	reply := newSupervisorReply(self, leaderRef(ix.MachineID, ix.SessionID), ix.ID, pairs, reason)
	if reply.Detail == "" {
		return
	}
	s.changeReports(ctx, todo, func(_ Todo, c *supervision.Control) bool {
		reply.keep(c)
		return true
	})
	s.supervisorDecisions(ctx, todo, reply)
}

func (s *Service) supervisorDecisions(ctx context.Context, todo string, reply supervisorReply) {
	st := s.todoDB()
	if st == nil {
		return
	}
	at := decisionNow()
	wrote := false
	for i, q := range reply.pairs {
		c := decisionText(q.Answer)
		if c == "" {
			continue
		}
		ok, err := s.insertDecision(ctx, st, managerstore.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: todo,
			Question: decisionText(q.Question), Choice: c, Reason: decisionText(reply.reason), Source: managerstore.DecisionSupervisor,
			SourceSession: reply.By, SourceMessage: reply.source, CreatedAt: at.Add(time.Duration(i) * time.Microsecond)})
		if err != nil {
			s.logf("decisions: todo %s, answer %s: %v", todo, reply.source, err)
			return
		}
		wrote = wrote || ok
	}
	if wrote {
		s.decisionsChanged(ctx, todo, at)
	}
}

// escalatedResolved keeps the user's answer to an approval or plan they got through an escalation as the task's
// decision (a question's answer is kept as every card's is, cardDecisions), so a later card cannot quietly go the other way.
func (s *Service) escalatedResolved(ctx context.Context, ix proto.Interaction, r proto.Resolution, status string) {
	if status == "failed" {
		return // a Codex card the node could not answer is open again: its next answer counts
	}
	card, ok := s.askUp.Take(ix.ID)
	todo := card.Todo
	st := s.todoDB()
	if !ok || status != "resolved" || r.Dismiss || r.AnsweredBy != "" {
		return
	}
	if ix.Kind == proto.IxQuestion {
		return
	}
	if st == nil {
		return
	}
	l := s.lang(ctx)
	q, c := decisionText(interactionQuestion(l, ix)), decisionText(resolutionText(l, ix, r))
	if q == "" || c == "" {
		return
	}
	at := decisionNow()
	wrote, err := s.insertDecision(ctx, st, managerstore.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: todo, Question: q, Choice: c,
		Source: managerstore.DecisionCard, SourceMachine: ix.MachineID, SourceSession: ix.SessionID, SourceMessage: ix.ID, CreatedAt: at})
	if err != nil {
		s.logf("decisions: todo %s, card %s: %v", todo, ix.ID, err)
		return
	}
	if wrote {
		s.decisionsChanged(ctx, todo, at)
	}
}
