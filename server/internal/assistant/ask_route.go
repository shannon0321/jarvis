package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

// A managed question stays with the AI that can answer it or pass it up, for askroute.HolderWait at most
// (escalateHeldAsks).
type askRoute struct {
	todo, to string
	since    time.Time // when to got it
}

func (r *askRoute) at() string {
	if r == nil {
		return ""
	}
	return r.to
}

// routable: ix is a question a supervisor can answer or pass up. Approvals, plans, terminal dialogs, forms, secrets and
// the assistant's own questions are the user's at once.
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

// questionSupervisor resolves the next AI in the task's current chain.
func (s *Service) questionSupervisor(ctx context.Context, ix proto.Interaction) (todo, to string, ok bool) {
	cfg := s.settings(ctx)
	if ix.SessionID == cfg.Main || s.ensureTodosLoaded(ctx) != nil {
		return "", "", false
	}
	if root, _, ok := s.leaderTask(ctx, ix.MachineID, ix.SessionID); ok {
		to = s.conversationAbove(ctx, root)
		return root.ID, to, to != ""
	}
	t, ok := s.openTodoOfAgent(s.canonical(ix.MachineID), ix.SessionID)
	if !ok || t.Supervision == nil || t.Cancelled() {
		return "", "", false
	}
	if lead, _, reachable := s.leaderSupervisor(t); reachable {
		return t.ID, leaderRef(lead.MachineID, lead.SessionID), true
	}
	if s.agentSupervised(t) {
		to, _ = s.supervisorAboveTask(ctx, t)
	} else {
		to = s.effectiveSupervisor(ctx, cfg, t)
	}
	return t.ID, to, to != ""
}

func (s *Service) routeAsk(ctx context.Context, ix proto.Interaction) bool {
	s.fleet.mu.Lock()
	p := s.fleet.interactions[ix.ID]
	brokered := p != nil && p.mcpWorker
	s.fleet.mu.Unlock()
	if !brokered && !routable(ix) {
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
	p.route = &askRoute{todo: todo, to: to, since: time.Now()}
	p.ix.Delegating, p.ix.SupervisorPending = true, true
	shown := p.ix
	s.fleet.mu.Unlock()
	s.show(shown)
	s.signalAsk(todo, to, ix)
	return true
}

// escalateHeldAsks hands the owner the questions their holder has left unanswered for askroute.HolderWait at now, so
// that none runs out without the owner having seen it.
func (s *Service) escalateHeldAsks(now time.Time) {
	due := map[string][]string{}
	s.fleet.mu.Lock()
	for id, p := range s.fleet.interactions {
		if r := p.route; r != nil && !p.claimed && !p.told && now.Sub(r.since) >= askroute.HolderWait {
			due[r.todo] = append(due[r.todo], id)
		}
	}
	s.fleet.mu.Unlock()
	for todo, ids := range due {
		for _, ix := range s.ringAsks(todo, ids, nil, escalation{}) {
			s.logf("question %s of task %s (session %s): unanswered for %s, handed to the user", ix.ID, todo, ix.SessionID, askroute.HolderWait)
			s.workEvent(ix.MachineID, ix.SessionID, "ask_escalated", map[string]any{"by": "timeout", "todo": todo, "card": ix.ID, "kind": ix.Kind})
		}
	}
}

func (s *Service) signalAsk(todo, to string, ix proto.Interaction) {
	s.signal(superviseSignal{Todo: todo, Kind: sigWorkerInput, To: to, Machine: ix.MachineID,
		Session: ix.SessionID, Key: ix.ID})
}

// heldAsks are the cards of task todo waiting with conversation to, oldest first, as a supervision entry lists them.
func (s *Service) heldAsks(todo, to string) []prompts.SuperviseAsk {
	var list []proto.Interaction
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if r := p.route; r != nil && !p.claimed && r.todo == todo && r.at() == to {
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

// routedTo: pending card id is on its way up and with conversation self now, or with one below it (the main
// conversation answering what its leader still holds); its task. Main may answer any card still on its way up.
func (s *Service) routedTo(id, self string, main bool) (string, bool) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[id]
	if p == nil || p.route == nil || p.claimed || !main && p.route.to != self {
		return "", false
	}
	return p.route.todo, true
}

func (s *Service) ringAsks(todo string, ids []string, d *proto.Delegate, esc escalation) []proto.Interaction {
	var list []proto.Interaction
	cfg := s.settings(context.Background())
	main := SessionRef{MachineID: s.canonical(cfg.mainRouteMachine()), SessionID: cfg.Main}
	s.fleet.mu.Lock()
	for _, id := range ids {
		p := s.fleet.interactions[id]
		if p == nil || p.claimed || p.told || d != nil && p.route == nil {
			continue
		}
		if d != nil {
			p.ownerTodo = todo
			if p.route != nil && !p.ix.Private && identity.SpaceOf(p.ix.Cwd) == "" {
				p.ownerMain = main
			}
		}
		p.route = nil
		p.ix.Delegating, p.ix.SupervisorPending = false, false
		if esc.level != "" {
			p.ix.PushLevel = esc.level
		}
		if d != nil {
			c := *d
			p.ix.Delegate = &c
		}
		list = append(list, p.ix)
	}
	s.fleet.mu.Unlock()
	if len(list) > 0 {
		s.todosPushSoon()
	}
	for _, ix := range list {
		s.askUp.Escalate(todo, []string{ix.ID}, time.Now()) // kept over a restart (askroute)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	pushed := false
	for _, ix := range list {
		ix = s.ownerCard(s.tellApps(ix))
		if ix.SessionID == main.SessionID && main.MachineID != "" {
			s.publishSessions(main.MachineID)
		}
		if d == nil && s.quietSession(ix.MachineID, ix.SessionID) {
			continue // a question that may have rung before, or a quiet task's: the apps, no second push
		}
		switch {
		case esc.held:
			s.recordConfirmationNotification(ix)
			s.heldAnnounced(ix.ID) // no Feishu card or channel message, now or when the channels catch up
			if !pushed {
				s.notifyInteractionAt(ix, s.machineName(ix.MachineID), false, esc.level, esc.key)
			}
		case esc.level != "":
			s.recordConfirmationNotification(ix)
			if !pushed && !s.muted(ix.MachineID, ix.SessionID) {
				s.notifyInteractionAt(ix, s.machineName(ix.MachineID), s.linkCovers(ix), esc.level, esc.key)
			}
			s.InteractionAnnounced(context.Background(), InteractionAnnounced{Interaction: ix})
		default:
			s.tellUser(ix, !pushed)
		}
		pushed = true
	}
	return list
}

// waitingCards selects the cards still on the AI side of the gate.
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

// ---- ask_escalate (prompts/mcp/agents) ----

// escalation is how an escalated card rings (ringAsks): its push level and related key, and whether low-distraction mode holds it
// back from the phone. The zero value is a timeout's: the level the hub derives, as before.
type escalation struct {
	level, key string
	held       bool
}

// forwardAsks moves the original cards to the next adjudicator without publishing an owner interaction.
func (s *Service) forwardAsks(todo, from, to string, ids []string, reason, recommend string) string {
	s.supervise.routingMu.Lock()
	defer s.supervise.routingMu.Unlock()
	forwarded := 0
	for _, id := range ids {
		s.fleet.mu.Lock()
		p := s.fleet.interactions[id]
		if p == nil || p.claimed || p.told || p.route.at() != from {
			s.fleet.mu.Unlock()
			continue
		}
		p.route.to, p.route.since = to, time.Now()
		ix := p.ix
		s.fleet.mu.Unlock()
		s.signal(superviseSignal{Todo: todo, Kind: sigWorkerInput, To: to, SupervisorUp: true, Key: id,
			Machine: ix.MachineID, Session: ix.SessionID, Detail: reason, Evidence: []string{recommend}})
		forwarded++
	}
	if forwarded > 0 {
		s.todosPushSoon()
	}
	return fmt.Sprintf("Forwarded %d card(s) of task %s to the main conversation for review.", forwarded, todo)
}

// toolAskEscalate forwards held cards; Main can hand them to the owner. A question that went out is the run's effect.
func (s *Service) toolAskEscalate(ctx context.Context, self string, args json.RawMessage) (string, error) {
	res, err := s.escalateToolAsk(ctx, self, args, nil)
	if a, readErr := hookengine.ReadEscalation(args); err == nil && readErr == nil {
		s.supervise.runs.NoteEffect(self, strings.TrimSpace(a.TodoID), supervision.RunSummary{Action: supervision.EffectQuestion, Detail: a.Reason}, time.Now())
	}
	return res, err
}

func (s *Service) escalateToolAsk(ctx context.Context, self string, args json.RawMessage, worker func(string, string) bool) (string, error) {
	a, err := hookengine.ReadEscalation(args)
	if err != nil {
		return "", err
	}
	if s.ensureTodosLoaded(ctx) != nil {
		return "", errTodosUnavailable
	}
	t, ok := s.todoNow(strings.TrimSpace(a.TodoID))
	if !ok || t.DoneAt != nil || t.Supervision == nil {
		return "", fmt.Errorf("no open supervised task %s", a.TodoID)
	}
	main := s.isMain(ctx, self)
	if worker == nil && !main && t.Supervision.Supervisor != self {
		above, _ := s.supervisorAboveTask(ctx, t)
		if above == "" || above != self {
			return "", fmt.Errorf("task %s is not yours to supervise: its supervisor or the main conversation escalates its cards", t.ID)
		}
	}
	ids := s.waitingCards(t.ID, self)
	if worker != nil {
		ids = slices.DeleteFunc(ids, func(id string) bool {
			ix, ok := s.pendingIx(id)
			return !ok || !worker(ix.MachineID, ix.SessionID)
		})
	}
	open, _ := openTodoEscalation(t)
	if len(ids) == 0 && (open == nil || !main || worker != nil) {
		return "", fmt.Errorf("task %s has no card waiting that the user has not been told of", t.ID)
	}
	intents, err := standingIntents(args, main, ids)
	if err != nil {
		return "", err
	}
	a, result := s.hooks(ctx).Escalation(ctx, hookwire.SessionContext{SessionID: self, TodoID: t.ID}, a)
	if err := result.Err(); err != nil {
		return "", err
	}
	if len(ids) == 0 { // the question reached Main as a report, which no card carries: the owner's queue holds it
		s.taskActions.acquire(t.ID)
		defer s.taskActions.release(t.ID)
		current, _ := s.todoNow(t.ID)
		q, _ := openTodoEscalation(current)
		if q == nil || !q.At.Equal(open.At) {
			return "", fmt.Errorf("the question for task %s changed; read todo_get again", t.ID)
		}
		open = q
		if open.ReworkRound != 0 {
			return s.askReworkOwner(ctx, t.ID, open)
		}
		res, err := s.decisions.Ask(ctx, decisions.OpenQuestion(t.ID, open.At, cmp.Or(open.Body, open.Text), a.Reason, a.Recommend, a.Options))
		if err != nil {
			return "", err
		}
		return prompts.RenderDecisionQueued(prompts.DecisionQueued{ID: res.Decision.ID, Todo: t.ID, Created: res.Created}), nil
	}
	if !main {
		to := s.settings(ctx).Main
		if to == "" {
			return "", fmt.Errorf("task %s has no main conversation to review its cards", t.ID)
		}
		return s.forwardAsks(t.ID, self, to, ids, a.Reason, a.Recommend), nil
	}
	reason, recommend := a.Reason, a.Recommend
	// A card is the owner's to decide now when going ahead on it takes an effect past its task's checkout, as Main
	// declared it in standing; Main's urgent pushes any other.
	why := whyOnlyOwnerKnow
	for _, intent := range intents {
		if slices.ContainsFunc(intent.Actions, effectgate.IsEffect) {
			why = whyIrreversible
		}
	}
	esc := escalation{level: supervision.EscalationLevel(why == whyIrreversible, a.Urgent)}
	esc.held = esc.level != assistantwire.LevelP0 && s.quietModeOn(ctx)
	answered := s.standingAnswered(ids, intents)
	ids = slices.DeleteFunc(ids, func(id string) bool { return slices.Contains(answered, id) })
	var rung []proto.Interaction
	if len(ids) > 0 {
		rung = s.ringAsks(t.ID, ids, &proto.Delegate{Reason: reason, Recommend: recommend}, esc)
	}
	standing := ""
	if len(answered) > 0 {
		standing = fmt.Sprintf("The user's standing authorization answered card(s) %s of task %s: their agents go ahead. ", strings.Join(answered, ", "), t.ID)
	}
	if len(rung) == 0 {
		if standing != "" {
			return strings.TrimSpace(standing), nil
		}
		return "", fmt.Errorf("task %s has no card waiting any more", t.ID)
	}
	if esc.held {
		s.logf("ask_escalate of task %s by %s: low-distraction mode, why_owner %q: %d card(s) to the Needs you list, not pushed", t.ID, self, why, len(rung))
	}
	for _, ix := range rung {
		// card, kind and recommend: what a suggested rule counts the owner's answer against (rule_suggest.go).
		s.workEvent(ix.MachineID, ix.SessionID, "ask_escalated", map[string]any{"by": self, "todo": t.ID, "card": ix.ID, "kind": ix.Kind, "recommend": recommend,
			"why_owner": why, "level": esc.level, "held": esc.held})
	}
	if esc.held {
		return standing + fmt.Sprintf("Low-distraction mode is on and this is not the user's alone (why_owner %q, not urgent): %d card(s) of task %s "+
			"went to their Needs you list and briefing without a push, with your reason and recommendation. Their answers go to the "+
			"agents and are kept as the task's decisions; don't ask them the same again. These cards cannot be escalated again: "+
			"next time, when the user must act on it themselves now, escalate with urgent from the start.",
			why, len(rung), t.ID), nil
	}
	return standing + fmt.Sprintf("The user is asked now: %d card(s) of task %s went to them as one, with your reason and "+
		"recommendation. Their answers go to the agents and are kept as the task's decisions; don't ask them the same again.", len(rung), t.ID), nil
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
	if !ok || status != "resolved" || r.Dismiss {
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
