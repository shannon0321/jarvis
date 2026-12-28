package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Agent tools identify the calling session on the node.
var agentToolNames = assistantwire.AgentToolNames

// AgentTools are the agents' own tools (mcpTools for an agent).
func (s *Service) AgentTools() []proto.Tool { return toolsNamed(agentToolNames) }

// interruptSettleWait is how long agent_send with interrupt waits for a stopped turn to end before saying it has not yet;
// interruptSettleEvery how often it looks meanwhile (tests shorten both).
var (
	interruptSettleWait  = 15 * time.Second
	interruptSettleEvery = 500 * time.Millisecond
)

// stopCards are the pending cards agent_send's interrupt turns down before it stops a turn (agentguard.Cards).
type stopCards struct {
	s     *Service
	cards map[string]*pending
}

func (c stopCards) Blocking(machine, session string) []proto.Interaction {
	var out []proto.Interaction
	c.s.fleet.mu.Lock()
	for _, p := range c.s.fleet.interactions {
		if !p.claimed && p.ix.SessionID == session && (c.cards == nil || c.cards[p.ix.ID] == p) {
			out = append(out, p.ix)
		}
	}
	c.s.fleet.mu.Unlock()
	return slices.DeleteFunc(out, func(ix proto.Interaction) bool { return c.s.canonical(ix.MachineID) != c.s.canonical(machine) })
}

func (c stopCards) Answer(id string, r proto.Resolution) error {
	return c.s.resolveRemembered(id, r, false)
}

func (c stopCards) Settle(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(interruptSettleEvery):
		return true
	}
}

// interruptSendGuarded stops agent c's turn (session.interrupt) and, with text, sends it the new instruction right after:
// A follow-up can queue after an owner interaction. A stop is confirmed once the turn has ended.
func (s *Service) interruptSendGuarded(ctx context.Context, machine, self string, am Device, c proto.Session, text string, args json.RawMessage, inScope func() bool) (result proto.ToolResult, sendErr error) {
	ctx, err := s.supervisoryAction(ctx, machine, self, am.ID, c.SessionID)
	if err != nil {
		return proto.ToolResult{}, err
	}
	then := strings.TrimSpace(text)
	if c.SourceKind != "" && (c.Capabilities == nil || !c.Capabilities.Interrupt || then != "" && !c.Capabilities.Send) {
		return proto.ToolResult{}, fmt.Errorf("this agent can only be read: %s", c.ReadOnlyReason)
	}
	if stoppedAgent(c) { // read-only (#4754): nothing runs to stop; a resume is agent_send's (#8099)
		return proto.ToolResult{}, fmt.Errorf("%s has already stopped: nothing to interrupt, and nothing was sent. To go on with it and its "+
			"context, agent_send without interrupt resumes it; otherwise %s", agentLabel(c), agentguard.Replacement)
	}
	if err := s.exitAllowed(ctx, self, am, c, then, 0); err != nil { // refused before the turn is stopped or the user asked
		return proto.ToolResult{}, err
	}
	summary := i18n.T(s.lang(ctx), "assistant-tasks.interrupt_summary", i18n.Args{"agent": agentLabel(c), "machine": am.Name})
	if then != "" {
		summary += "\n\n" + then
	}
	if ok, err := s.confirmOutbound(ctx, machine, self, "agent_send", then, summary, args); err != nil {
		return proto.ToolResult{}, err
	} else if !ok {
		return proto.TextResult("The user declined on the phone: the agent goes on as it was.", false), nil
	}
	// Again after the phone: the agent may have become another conversation's task while the user was asked.
	if err := s.exitAllowed(ctx, self, am, c, then, 0); err != nil {
		return proto.ToolResult{}, err
	}
	if inScope != nil && !inScope() {
		return proto.ToolResult{}, errLeaderScope
	}
	// Only a turn under way is stopped: an agent still starting has none yet (then is queued for it, as agent_send does).
	working := agentguard.TurnActive(c)
	stopped := false // its turn is known to have ended
	over := false    // Background work may outlive the foreground turn.
	if err := s.admitSupervisedWrite(ctx, am.ID, "session.interrupt", map[string]any{"session_id": c.SessionID}); err != nil {
		return proto.ToolResult{}, err
	}
	devices := s.physicalDevices()
	node, ok := devices.(nodeAnnouncer)
	pending, _ := devices.(agentguard.PendingSends)
	res, err := agentguard.Interrupt(ctx, s.call, am.ID, c, ok && node.NodeAnnounced(am.ID, nodeproto.InterruptQueue), pending, stopCards{s: s})
	defer func() { result, sendErr = res.Note(result, sendErr) }()
	if working || len(c.Queued) > 0 || err != nil {
		var re *rpc.Error
		over = errors.As(err, &re) && re.Code == proto.CodeTurnOverBackground // its turn ended while the phone was asked
		switch {
		case re != nil && re.Code == proto.CodeInteractionPending && then != "":
			working = false // Send the follow-up through protected admission.
		case err != nil && !over:
			return proto.ToolResult{}, fmt.Errorf("stop: %w", err)
		default:
			s.logf("agent_send interrupt %s on %s (from %s)", short(c.SessionID), am.ID, short(self))
			stopped = !over && (res.Settled || s.interruptLanded(ctx, am.ID, c.SessionID))
		}
	}
	if then == "" {
		if !over {
			s.retireTodoWork([2]string{am.ID, c.SessionID})
			if t, ok := s.openTodoOfAgent(am.ID, c.SessionID); ok && (stopped || !working) {
				s.supervise.stalls.InvalidateLive(t.ID, supervision.CountActive(t.Agents, TodoAgent.Active) == 1)
			}
		}
		return proto.TextResult(agentguard.InterruptReceipt(agentLabel(c), am.Name, interruptSettleWait, working, over, stopped, false, false), false), nil
	}
	if inScope != nil && !inScope() {
		return proto.ToolResult{}, errLeaderScope
	}
	// The stop takes a moment to land; session.send queues the text if the agent still reads as working, and a
	// closed agent is resumed first (as agent_send does), which can take minutes.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	var sent agentSendReply
	params := sendParams(c.SessionID, then, false)
	inputID := ""
	if !exitText(then) {
		inputID = "agent-send-" + randomHex(16)
		params["client_msg_id"] = inputID
	}
	c.MachineID = am.ID
	note, err := s.noteAgentSend(sctx, self, am.ID, c.SessionID, "", then) // more from its task's conversation reopens an accepted task (#6726, #7539)
	if err == nil {
		err = s.call(sctx, am.ID, DeviceSessionSend, params, &sent)
	}
	note.sent(sctx, err, sent) // an unknown answer counts for the agent's next turn: it may still arrive
	if err != nil {
		failure := err
		if working && !over {
			failure = fmt.Errorf("stopped it, but sending the new instruction failed: %w", err)
		}
		return agentSendFailure(c, inputID, err, failure)
	}
	if t, ok := s.taskOf(ctx, am.ID, c.SessionID); ok && (t.Origin == self || t.Supervision != nil && t.Supervision.Supervisor == self) {
		// The conversation shows what it told its task, as for agent_send to a task (routed); marked when it cut in, and
		// naming the run it told (#10465).
		if _, err := s.appendFeed(ctx, self, feedRouted, t.ID, map[string]any{"text": then, "interrupted": working && !over, "from": routedFromAssistant,
			"machine_id": am.ID, "session_id": c.SessionID}); err != nil {
			s.logf("task %s: routed feed: %v", t.ID, err)
		}
	}
	answer := agentguard.InterruptReceipt(agentLabel(c), am.Name, interruptSettleWait, working, over, stopped, true, sent.Queued)
	if sent.InteractionHeld {
		answer = fmt.Sprintf("Queued for %s on %s until the owner answers or closes the open request.", agentLabel(c), am.Name)
	}
	delivery := "delivered"
	if sent.Queued {
		delivery = "waiting"
	}
	return toolreg.WorkResult(answer, agents.AgentSendReceipt(c, inputID, delivery, ""), nil)
}

// interruptLanded waits up to interruptSettleWait for the agent's session to stop reading as working, after it was asked
// to stop: true once it does (or the session is gone), false when it still works at the end.
func (s *Service) interruptLanded(ctx context.Context, machine, id string) bool {
	deadline := time.Now().Add(interruptSettleWait)
	for {
		if c, ok, err := s.sessionNow(ctx, machine, id); err == nil && (!ok || !agentguard.TurnActive(c) && len(c.Queued) == 0) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(interruptSettleEvery):
		}
	}
}

type adoptionOptions struct {
	checkAt          *time.Time
	via              string // a worker of the supervisor of to-do via (attachWorker): linked as a task leader's worker
	partOf           string // the request the new to-do is made a piece of, in the write that makes it (agent_send's task.part_of)
	autoSupervisor   bool
	supervisorSource string
	todo             string // the to-do a queued task was made with: the Agent takes it instead of a new one (task_queue.go)
}

// adoptAgentFor puts an unassigned Agent under supervision. If linking fails, it removes the new assignment.
// A side conversation keeps its dispatch origin while the main conversation supervises the new task.
func (s *Service) adoptAgentFor(ctx context.Context, self, supervisor string, am Device, c proto.Session, title, prompt, notes string, doneWhen []string,
	expect int, opts adoptionOptions) (Todo, error) {
	if s.assistantsConversation(ctx, am.ID, c) {
		return Todo{}, errors.New("that is an assistant conversation, not a coding agent")
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, err
	}
	// One adoption at a time: two at once would both find the agent on no task and make two.
	s.adoptMu.Lock()
	defer s.adoptMu.Unlock()
	doneWhen, expect = cleanDoneWhen(doneWhen), max(0, min(expect, 24*60))
	if t, ok := s.openTodoOfAgent(am.ID, c.SessionID); ok {
		return Todo{}, agentAlreadyAssigned(c, t, self)
	}
	title = s.adoptedTitle(ctx, c, title, prompt)
	var todo Todo
	var err error
	if opts.todo != "" {
		t, ok := s.todoNow(opts.todo)
		if !ok || t.DoneAt != nil {
			return Todo{}, fmt.Errorf("queued to-do %s is closed", opts.todo)
		}
		todo = t
	} else if opts.partOf != "" {
		todo, err = s.createPieceTodo(ctx, self, title, notes, db.TodoEdit{PartOf: &opts.partOf})
	} else {
		todo, err = s.newTodo(ctx, title, notes, self, "", s.quietTask(ctx, self))
	}
	if err != nil {
		return Todo{}, err
	}
	snap := c
	snap.MachineID = am.ID
	v, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Supervisor, v.SupervisorSource, v.DoneWhen, v.ExpectMinutes, v.AutoSupervisor = supervisor, opts.supervisorSource, doneWhen, expect, opts.autoSupervisor
		at := time.Now().UTC().Add(20 * time.Minute)
		v.NextCheckAt = opts.checkAt
		if v.NextCheckAt == nil {
			v.NextCheckAt = &at
		}
		v.Control.ResetLiveness([]proto.Session{snap}, time.Now().UTC())
		return true
	})
	if err != nil {
		s.dropAdoption(ctx, todo.ID, err)
		return Todo{}, fmt.Errorf("supervise it: %w", err)
	}
	s.briefFor(ctx, s.callerOrigin(ctx, self), todo, doneWhen, expect) // before its agent is linked (task_brief.go)
	s.restage(ctx, todo.ID, nil)
	todo.Supervision = &v
	source, via := (PlanTask{Parent: opts.via}).linkSource()
	if err := s.linkTodoAgentWithSource(ctx, todo.ID, am.ID, c.SessionID, title, c.Cwd, c.Agent, "", source, via); err != nil {
		s.dropAdoption(ctx, todo.ID, err)
		return Todo{}, fmt.Errorf("link the agent: %w", err)
	}
	s.logf("adopt %s on %s → task %s", short(c.SessionID), am.ID, todo.ID)
	return todo, nil
}

// othersTask refuses an open todo t of agent c that is not conversation self's to supervise: the user's own todo, or
// another conversation's task; nil when it is self's.
func othersTask(c proto.Session, t Todo, self string) error {
	switch {
	case t.Origin == "":
		return fmt.Errorf("%s is on the user's own todo %q (%s): it stays theirs", agentLabel(c), t.Title, t.ID)
	case t.Origin != self && (t.Supervision == nil || t.Supervision.Supervisor != self && t.Supervision.Above != self):
		return fmt.Errorf("%s works for task %q (%s) of another conversation: it stays that conversation's", agentLabel(c), t.Title, t.ID)
	}
	return nil
}

type sendTask = agentguard.SendTask

var givenTask = agentguard.GivenTask

// handedTask tracks the assignment made by agent_send for delivery and rollback.
type handedTask struct {
	todo       Todo
	made       bool
	self       string
	supervisor string
	// wake: its card's (taskCard), wakeResumed when the agent was closed and the message resumes it
	wake string
	run  SessionRef // the agent the text goes to, which its routed line names (#10465)
	// attached: the to-do its supervisor Agent runs that the agent joined as a worker (attachWorker): no card goes to
	// the caller's conversation, and what it was told is kept on the worker's page.
	attached Todo
	// member: the agent joined the to-do as a member (attachMember); brief is what it is told before the text, startError the
	// failed start its joining ended (undoJoin).
	member      bool
	brief       string
	startError  string
	replacement bool
	// repeat: the call named again the to-do the Agent already works on and changed nothing (repeatedTask): the text
	// goes as a plain message, no card and no assignment in its receipt; checkAt, when given, becomes the to-do's next
	// check once it went (repeatSent).
	repeat  bool
	checkAt *time.Time
	// queued: the to-do was made when the task was queued; a send that cannot go leaves it for the queue to close.
	queued bool
}

// repeatedTask is agent_send's task when it names again, by task.todo_id, the open to-do agent c already works on for
// this conversation and changes nothing agreed for it (agentguard SendTask.Repeats documents the rule): the send is
// then a plain message to c. nil and no error: no such repeat, which the hand-off checks take or refuse as before (a
// different to-do, another conversation's, an exit command). An error: it names that to-do but would change it, or its
// check_in is no time; nothing was sent.
func (s *Service) repeatedTask(ctx context.Context, self string, am Device, c proto.Session, task sendTask, text string) (*handedTask, error) {
	if exitText(text) || strings.TrimSpace(task.TodoID) == "" {
		return nil, nil
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	t, ok := s.openTodoOfAgent(am.ID, c.SessionID)
	if !ok || t.ID != strings.TrimSpace(task.TodoID) || othersTask(c, t, self) != nil {
		return nil, nil
	}
	repeat, err := task.Repeats(s.agreedOf(t, am.ID, c.SessionID), s.taskTitle(ctx, task.Title, ""), cleanDoneWhen(task.DoneWhen))
	if err != nil {
		return nil, fmt.Errorf("%s already works on to-do %s: %w; nothing was sent", agentLabel(c), t.ID, err)
	}
	if !repeat {
		return nil, nil
	}
	h := &handedTask{todo: t, self: self, repeat: true, run: SessionRef{MachineID: am.ID, SessionID: c.SessionID}}
	if task.CheckIn != "" {
		at, err := parseParkUntil(task.CheckIn, time.Now())
		if err != nil {
			return nil, fmt.Errorf("task.check_in: %w; nothing was sent", err)
		}
		h.checkAt = &at
	}
	return h, nil
}

// agreedOf is what to-do t holds for its Agent machine/session that agent_send's task may name again.
func (s *Service) agreedOf(t Todo, machine, session string) agentguard.Agreed {
	a := agentguard.Agreed{TodoID: t.ID, Titles: []string{t.Title}, PartOf: t.PartOf, Supervisor: s.agentSupervised(t) || s.seatOf(t) != "", Ledger: t.Supervision != nil}
	if t.Supervision != nil {
		a.DoneWhen = t.Supervision.DoneWhen
	}
	machine = s.canonical(machine)
	if i := slices.IndexFunc(t.Agents, func(x TodoAgent) bool {
		return x.MachineID == machine && x.SessionID == session && x.Active() && x.Assignment != nil
	}); i >= 0 {
		a.Titles, a.DoneWhen = append(a.Titles, t.Agents[i].Assignment.Title), t.Agents[i].Assignment.Criteria
	}
	return a
}

// repeatSent is handedTask.sent for a repeat: the conversation shows what it told its task, and checkAt becomes the
// to-do's next check with a fresh liveness look, as a check_in or next_check_in sets it elsewhere. A to-do that closed,
// changed supervisor, is parked or waits for an answer meanwhile keeps its check: those own their deadline.
func (s *Service) repeatSent(ctx context.Context, h *handedTask, text string) string {
	if _, err := s.appendFeed(ctx, h.self, feedRouted, h.todo.ID, map[string]string{"text": text, "from": routedFromAssistant,
		"machine_id": h.run.MachineID, "session_id": h.run.SessionID}); err != nil {
		s.logf("task %s: routed feed: %v", h.todo.ID, err)
	}
	said := fmt.Sprintf(" It already works on to-do %s (%q), which this call named again: it went as a plain message and the to-do is unchanged.",
		h.todo.ID, h.todo.Title)
	if h.checkAt == nil {
		return said
	}
	supervisor := ""
	if h.todo.Supervision != nil {
		supervisor = h.todo.Supervision.Supervisor
	}
	agents := s.cachedCheckWorkers(h.todo)
	_, moved, err := s.updateSupervisionGuarded(ctx, h.todo.ID, func(cur Todo) bool {
		v := cur.Supervision
		return cur.DoneAt == nil && v != nil && v.Supervisor == supervisor && v.Parking() == nil
	}, func(v *Supervision) bool {
		v.NextCheckAt, v.CheckNote = h.checkAt, ""
		v.Control.ResetLiveness(agents, time.Now().UTC())
		return true
	})
	switch {
	case err != nil:
		s.logf("task %s: check_in of a repeated send: %v", h.todo.ID, err)
		return said + fmt.Sprintf(" Its next check could not be moved: %v.", err)
	case !moved:
		return said + " Its next check was not moved: the to-do closed, changed supervisor, is parked or waits for an answer."
	}
	return said + " Its next check is at " + h.checkAt.In(s.location(ctx)).Format("01-02 15:04") + "."
}

// sendTaskAllowed validates a new assignment before asking for confirmation or sending.
func (s *Service) sendTaskAllowed(ctx context.Context, self string, am Device, c proto.Session, task sendTask, text string, queues bool) error {
	if exitText(text) {
		return fmt.Errorf("%s closes the agent, it hands it no work: send it without task", strings.TrimSpace(text))
	}
	if err := criteria.ValidateAssignment("task.done_when", task.DoneWhen); err != nil {
		return err
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(task.ReplaceLeader) != "" && strings.TrimSpace(task.TodoID) == "" {
		return errors.New("replace_leader requires task.todo_id")
	}
	if task.PartOf = strings.TrimSpace(task.PartOf); task.PartOf != "" && task.TodoID != "" {
		return errors.New("part_of places a new to-do; todo_id joins an Agent to an open to-do: not both. Nothing was sent")
	}
	if err := s.checkTaskMode(task); err != nil {
		return err
	}
	t, ok := s.openTodoOfAgent(am.ID, c.SessionID)
	if !ok || queues { // a task that waits behind the Agent's current one (queueBehind)
		return nil
	}
	// Its own open to-do named again is a plain message (repeatedTask); another open to-do is a second assignment.
	if id := strings.TrimSpace(task.TodoID); id != "" && id != t.ID && othersTask(c, t, self) == nil {
		return proto.RefuseWork(proto.WorkErrorAgentBusy, fmt.Errorf("%s already works on to-do %s (%q) and does not move to to-do %s while that is open: give %s another Agent, "+
			"or close %s with task_review first. Send plain text with agent_send to steer it; nothing was sent", agentLabel(c), t.ID, t.Title, id, id, t.ID))
	}
	return fmt.Errorf("%w; nothing was sent", agentAlreadyAssigned(c, t, self))
}

// exitText: text is only the agents' own command to quit, which the node runs by closing the agent (node exitCommand).
func exitText(text string) bool {
	t := strings.TrimSpace(text)
	return t == "/exit" || t == "/quit"
}

// supervisedElsewhere is the task agent c works for when a conversation other than self supervises it: a reply to it
// goes as a side conversation, and /exit to it is refused (exitAllowed). Ownership that cannot be read is an error, so
// a reply never goes without its provenance.
func (s *Service) supervisedElsewhere(ctx context.Context, self string, am Device, c proto.Session) (Todo, bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, false, err
	}
	t, ok := s.taskOf(ctx, am.ID, c.SessionID)
	return t, ok && t.Supervision != nil && t.Supervision.Supervisor != self, nil
}

// exitAllowed refuses /exit or /quit to an agent on a task another conversation supervises (#3537): a plain
// agent_send of it, or an interrupt's text, before anything is stopped, sent or confirmed on the phone. The node
// closes an agent only for the bare command without attachments (node send.go), so wrapped as a side conversation it
// would be typed in as a prompt while the tool said it went; and closing the agent that conversation's task runs on is
// not this conversation's to do. With attachments the text is no command, and goes as any reply does.
func (s *Service) exitAllowed(ctx context.Context, self string, am Device, c proto.Session, text string, attachments int) error {
	if !exitText(text) || attachments > 0 {
		return nil
	}
	t, theirs, err := s.supervisedElsewhere(ctx, self, am, c)
	if err != nil || !theirs {
		return err
	}
	return exitRefused(c, t, text, attachments)
}

// exitRefused is exitAllowed's answer once c is known to work for t, a task another conversation supervises: the
// refusal for a bare /exit or /quit, nil for any other text. A tool that asked the phone first reads the task again
// after the answer and checks with it, since the agent may have become that task's while the user was asked.
func exitRefused(c proto.Session, t Todo, text string, attachments int) error {
	if !exitText(text) || attachments > 0 {
		return nil
	}
	return fmt.Errorf("%s works for task %q (%s) of another conversation: %s asks to close the agent that task runs on, which is "+
		"not this conversation's to do; nothing was sent or stopped. The user can close it in the app, or with agent_archive "+
		"and close once it is idle and they confirm on the phone", agentLabel(c), t.Title, t.ID, strings.TrimSpace(text))
}

func agentAlreadyAssigned(c proto.Session, t Todo, self string) error {
	return proto.RefuseWork(proto.WorkErrorAgentBusy, assignedReason(c, t, self))
}

func assignedReason(c proto.Session, t Todo, self string) error {
	if err := othersTask(c, t, self); err != nil {
		return fmt.Errorf("%w. Send plain text with agent_send to message it", err)
	}
	if t.Supervision == nil {
		return fmt.Errorf("%s already works on to-do %s. Send plain text with agent_send to steer it", agentLabel(c), t.ID)
	}
	return fmt.Errorf("%s already works on supervised task %s. Use todo_update with its id, done_when and why to change the criteria. Send plain text with agent_send to steer it", agentLabel(c), t.ID)
}

// adoptedTitle names the todo of an agent adopted as a task (#3020), as task_plan names its tasks (taskTitle): the
// assistant's title when it is a real one, else it or the instruction (prompt) cleaned deterministically. The session's
// title or label only when neither leaves anything.
func (s *Service) adoptedTitle(ctx context.Context, c proto.Session, given, prompt string) string {
	if strings.TrimSpace(given) != "" || strings.TrimSpace(prompt) != "" {
		if title := s.taskTitle(ctx, given, prompt); title != "" {
			return title
		}
	}
	return cutRunes(oneLine(cmp.Or(strings.TrimSpace(c.Title), agentLabel(c))), todoTitleMax(s.hello(ctx).Locale))
}

// checkTaskMode: on an existing to-do supervisor: true is an assertion, never a change (todo_update chooses).
func (s *Service) checkTaskMode(task sendTask) error {
	if id := strings.TrimSpace(task.TodoID); id != "" && task.Supervisor != nil && *task.Supervisor {
		if t, ok := s.todoNow(id); ok && t.DoneAt == nil && !s.agentSupervised(t) && s.seatOf(t) == "" {
			return fmt.Errorf("%w. Nothing was sent", agentguard.NoSupervisorAgent(id))
		}
	}
	return nil
}

// handTask assigns an unassigned Agent before sending the first message for that task.
func (s *Service) handTask(ctx context.Context, self string, am Device, c proto.Session, task sendTask, text string) (*handedTask, error) {
	// Decided under adoptMu (adoptAgent): another hand-off may have put the agent on a task since sendTaskAllowed.
	if err := s.checkTaskMode(task); err != nil {
		return nil, err
	}
	if strings.TrimSpace(task.ReplaceLeader) != "" {
		return s.replaceTodoLeader(ctx, self, am, c, task)
	}
	if strings.TrimSpace(task.TodoID) != "" {
		return s.attachWorker(ctx, self, am, c, task, text)
	}
	_, isReporter := s.reporterOf(ctx, self)
	supervisor, supSource := supervision.ResolveNewTaskSupervisor(self, s.settings(ctx).Main, s.supervisionOwner(ctx, self, true), isReporter)
	var checkAt *time.Time
	if task.CheckIn != "" {
		at, err := parseParkUntil(task.CheckIn, time.Now())
		if err != nil {
			return nil, fmt.Errorf("task.check_in: %w", err)
		}
		checkAt = &at
	}
	todo, err := s.adoptAgentFor(ctx, self, supervisor, am, c, task.Title, text, text, task.DoneWhen, 0,
		adoptionOptions{partOf: strings.TrimSpace(task.PartOf), checkAt: checkAt, autoSupervisor: task.Supervisor != nil && *task.Supervisor, supervisorSource: supSource, todo: queuedTodo(ctx)})
	if err != nil {
		return nil, fmt.Errorf("%w; nothing was sent", err)
	}
	if todo.PartOf != "" {
		if err := s.reopenTaskParent(ctx, todo.PartOf); err != nil {
			if queuedTodo(ctx) == "" {
				err = s.discardUnstartedSubtask(ctx, todo.ID, err)
			}
			return nil, err
		}
	}
	wake := wakeActive
	if c.Status == proto.StatusOffline || stoppedAgent(c) {
		wake = wakeResumed
	}
	return &handedTask{todo: todo, made: true, queued: queuedTodo(ctx) != "", self: self, supervisor: supervisor, wake: wake, run: SessionRef{MachineID: am.ID, SessionID: c.SessionID}}, nil
}

// receiptTodoID is the assignment a send's receipt names: none for a plain message or a repeat.
func (h *handedTask) receiptTodoID() string {
	if h == nil || h.repeat {
		return ""
	}
	return h.todo.ID
}

// todoID is the to-do the send is for, a repeat's too; "" for a plain message.
func (h *handedTask) todoID() string {
	if h == nil {
		return ""
	}
	return h.todo.ID
}

// assigns: the send made or changed an assignment, which a failed send takes back (sendFailed).
func (h *handedTask) assigns() bool { return h != nil && !h.repeat }

// sent records the instruction under the task and adds a card for a new assignment. Its answer names the task (id,
// title, state) and how many criteria it has, never their text again.
func (h *handedTask) sent(ctx context.Context, s *Service, text string) string {
	if h == nil {
		return ""
	}
	if h.repeat {
		return s.repeatSent(ctx, h, text)
	}
	named := s.todoLine(h.todo, s.location(ctx)) + " (done_when: " + criteriaCount(h.todo.Supervision) + ")"
	if h.attached.ID != "" || h.member {
		if _, err := s.appendFeed(ctx, h.supervisor, feedRouted, h.todo.ID, map[string]string{"text": text, "from": routedFromAssistant,
			"machine_id": h.run.MachineID, "session_id": h.run.SessionID}); err != nil {
			s.logf("task %s: routed feed: %v", h.todo.ID, err)
		}
		if h.member {
			said := fmt.Sprintf(" It is now a member of to-do %s (%q), with %d working on it; the Agents there were not touched.", h.todo.ID, h.todo.Title, len(todoWorkingMembers(h.todo)))
			if h.supervisor != h.self { // the supervisor Agent that supervises the members
				said += " Tell the supervisor with agent_send (no task) that it has a new member and why."
			}
			return said
		}
		return fmt.Sprintf(" It is now worker %s of to-do %s, supervised by its supervisor Agent. "+
			"Tell the supervisor with agent_send (no task) that it has a new worker and why.", named, h.attached.ID)
	}
	if h.made {
		s.seatTask(ctx, h.todo, h.todo.Supervision != nil && h.todo.Supervision.AutoSupervisor, h.self)
		s.taskCard(ctx, h.self, h.todo.ID, h.wake)
		if h.todo.Supervision != nil && h.todo.Supervision.Supervisor != "" && h.todo.Supervision.Supervisor != h.self {
			s.taskCard(ctx, h.todo.Supervision.Supervisor, h.todo.ID, h.wake)
		}
	}
	if _, err := s.appendFeed(ctx, h.self, feedRouted, h.todo.ID, map[string]string{"text": text, "from": routedFromAssistant,
		"machine_id": h.run.MachineID, "session_id": h.run.SessionID}); err != nil {
		s.logf("task %s: routed feed: %v", h.todo.ID, err)
	}
	if h.replacement {
		return fmt.Sprintf(" This Agent took over to-do %s as its executor.", named)
	}
	followup := "the task's Supervisor Agent follows up when the workers need review"
	if cur, _ := s.todoNow(h.todo.ID); s.seatOf(cur) == "" {
		if h.supervisor != "" && h.supervisor != h.self {
			followup = "the main conversation gets a supervision message (📋) when it needs review, and closes it with task_review"
		} else {
			followup = "you get a supervision message (📋) when it needs you, and close it with task_review"
		}
	}
	return fmt.Sprintf(" It is now your task %s, its card is in the conversation: %s.", named, followup) + s.taskParentReceipt(h.todo.ID)
}

// sendFailed: the send did not go, so a task made for it is taken back (deleted, its link with it: a closed task's
// agent would be closed after a while, tasks_close.go). When it may have gone through, keep its task and tell the
// caller to check the agent before sending the same words again.
func (h *handedTask) sendFailed(ctx context.Context, s *Service, err error) error {
	if h != nil && h.replacement {
		return fmt.Errorf("%w (to-do %s remains assigned to the replacement Agent; check delivery before sending again)", err, h.todo.ID)
	}
	if sendUnknown(err) {
		if h != nil && h.made && h.attached.ID == "" { // an attached worker's page is its supervisor's (attachWorker)
			s.taskCard(ctx, h.self, h.todo.ID, h.wake)
			return fmt.Errorf("%w (task %s stays: the message may have arrived or may still arrive; check with agent_read before sending again)", err, h.todo.ID)
		}
		return fmt.Errorf("%w (the message may have arrived or may still arrive; check with agent_read before sending again)", err)
	}
	if errCode(err) == "unavailable" && nodeDelivered(err) == "none" {
		err = fmt.Errorf("%w. Check the Agent's runtime status with agent_read and send again only once it shows idle", err)
	}
	if h != nil && h.member { // a member whose first message did not go leaves the to-do again
		if t, ok := s.todoNow(h.todo.ID); ok {
			if i := slices.IndexFunc(t.Agents, func(a TodoAgent) bool {
				return a.MachineID == h.run.MachineID && a.SessionID == h.run.SessionID && a.Active()
			}); i >= 0 {
				if uerr := s.undoJoin(context.WithoutCancel(ctx), t.ID, t.Agents[i], h.startError); uerr != nil {
					s.logf("task %s: member %s: undo: %v", t.ID, short(h.run.SessionID), uerr)
				}
			}
		}
		return fmt.Errorf("%w (it did not join the to-do)", err)
	}
	if h == nil || !h.made || h.queued {
		return err
	}
	if rerr := s.removeTodo(context.WithoutCancel(ctx), h.todo.ID); rerr != nil {
		s.logf("agent_send: take back task %s: %v", h.todo.ID, rerr)
		s.dropAdoption(ctx, h.todo.ID, err)
		return fmt.Errorf("%w (task %s was closed again)", err, h.todo.ID)
	}
	return fmt.Errorf("%w (no task was made)", err)
}

// taskCard puts task id's card into conversation self. wake says how the task came to its Agent when it did not start
// it (#5096, the clients' hand-off badge): wakeActive for an Agent that was running already (agent_send with a task,
// an Agent that became a task at its turn's end, a task moved to another conversation),
// wakeResumed for a closed one the hand-off's message resumed. "": the task started its Agent, as task_plan and
// startAgent do.
func (s *Service) taskCard(ctx context.Context, self, id, wake string) {
	body := taskCardBody{Wake: wake}
	if task, ok := s.todoNow(id); ok {
		for _, agent := range task.Agents {
			if agent.Active() && agent.MachineID != "" && agent.SessionID != "" {
				body.StartedAgents = append(body.StartedAgents, agents.Ref{Machine: agent.MachineID, Session: agent.SessionID})
			}
		}
	}
	if _, err := s.appendFeed(ctx, self, feedTask, id, body); err != nil {
		s.logf("task %s: feed: %v", id, err)
	}
}

// A task card's wake (taskCard).
const (
	wakeActive  = "active"
	wakeResumed = "resumed"
)

// taskCardBody records which agents the task handoff addresses.
type taskCardBody struct {
	Wake          string       `json:"wake,omitempty"`
	StartedAgents []agents.Ref `json:"started_agents,omitempty"`
}

// dropAdoption closes the todo an adoption made when the agent could not be put on it (why), so no empty task stays.
func (s *Service) dropAdoption(ctx context.Context, id string, why error) {
	s.logf("adopt: task %s: %v", id, why)
	if err := s.failTodo(ctx, id, i18n.T(s.lang(ctx), "assistant-tasks.adopt_failed", i18n.Args{"reason": why.Error()})); err != nil {
		s.logf("adopt: close task %s: %v", id, err)
	}
}

// criteriaCount is ledger v's done_when as a receipt says it (criteria.Count).
func criteriaCount(v *Supervision) string {
	if v == nil {
		return criteria.Count(nil)
	}
	return criteria.Count(v.DoneWhen)
}

// reportBody is a report feed item's body (feedReport).
type reportBody struct {
	Kind     string   `json:"kind"`
	Text     string   `json:"text"`
	Evidence []string `json:"evidence,omitempty"`
	// Later: a question deferred without waking the supervisor (the main briefing queue or a reporting conversation's feed).
	Later bool `json:"later,omitempty"`
}

// ---- report_to_supervisor ----

// Report kinds an agent sends its supervisor.
const (
	upReportProgress = "progress"
	upReportQuestion = "question"
	upReportBlocked  = "blocked"
	upReportDone     = "done"
)

// reportLimit / reportWindow bound how often one agent reports (each report can start a turn of the main
// conversation: it is not to be flooded).
const (
	reportLimit  = hookengine.ReportLimit
	reportWindow = hookengine.ReportWindow
	// reportDecisionsMost: the decisions one report may carry (report_to_supervisor's decisions).
	reportDecisionsMost = 6
)

type reportRate struct{ hookengine.SignalRate }

func (r *reportRate) allow(machine, session string, now time.Time) bool {
	return r.Allow(machine, session, now)
}

func joinReports(cur, g superviseSignal) superviseSignal {
	return superviseSignal(supervision.JoinReports(supervision.Signal(cur), supervision.Signal(g)))
}

var errNoSupervisor = errors.New("no supervisor")

// agentTool runs one of the agents' own tools for agent session on machine.
func (s *Service) agentTool(ctx context.Context, machine, session, name string, args json.RawMessage) proto.ToolResult {
	switch name {
	case "report_to_supervisor":
		res, err := s.reportToSupervisor(ctx, machine, session, args, time.Now())
		if errors.Is(err, errNoSupervisor) {
			return proto.TextResult(res, false) // not an error: there is nobody to tell, and the agent goes on
		}
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		return proto.TextResult(res, false)
	}
	return proto.TextResult("unknown tool "+name, true)
}

// reportToSupervisor turns agent machine/session's report into a signal for the supervisor of the task it works
// for: in the next Supervision message (a block or a finish soon: they are urgent). A question is held while its Agent
// goes on and raised at once when the Agent stops with it unanswered (later.go heldQuestions).
func (s *Service) reportToSupervisor(ctx context.Context, machine, session string, args json.RawMessage, now time.Time) (res string, err error) {
	var a struct {
		Kind      string            `json:"kind"`
		TodoID    string            `json:"todo_id"` // a supervisor's: the to-do it is about
		Text      string            `json:"text"`
		Evidence  []string          `json:"evidence"`
		Criteria  []criterionReport `json:"criteria"`
		Decisions []string          `json:"decisions"`
		Delivery  string            `json:"delivery"`
		PR        string            `json:"pr"`
		Files     []string          `json:"files"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %v", err)
	}
	if len(a.Decisions) > reportDecisionsMost {
		return "", fmt.Errorf("decisions: at most %d in one report", reportDecisionsMost)
	}
	switch a.Kind {
	case upReportProgress, upReportQuestion, upReportBlocked, upReportDone:
	default:
		return "", fmt.Errorf("kind must be progress, question, blocked or done")
	}
	work := reportedWork{Delivery: strings.TrimSpace(a.Delivery), PR: strings.TrimSpace(a.PR), Files: a.Files}
	if work.Delivery != "" && !slices.Contains(deliveryStates, work.Delivery) {
		return "", fmt.Errorf("delivery must be none, pr, merged, off or live")
	}
	if work.PR != "" && !reportedPR(work.PR) {
		return "", fmt.Errorf("pr must be the URL of one pull or merge request")
	}
	if work.Delivery == deliveryPR && work.PR == "" && !s.namesPR(machine, session) {
		return "", fmt.Errorf("delivery pr needs pr: the URL of the pull or merge request it stopped at (a /pull/new or compare link is none); with no PR, report none")
	}
	text := clip(strings.TrimSpace(a.Text), 2000)
	if text == "" {
		return "", fmt.Errorf("text is empty")
	}
	if session == "" {
		return "Nobody receives this: the call came from outside an agent session.", errNoSupervisor
	}
	info := hookwire.SessionContext{MachineID: machine, SessionID: session, Role: "worker", TodoID: s.activeTodoOf(machine, session)}
	evidence := hookengine.ReportEvidence(a.Evidence)
	if signal, result := s.hooks(ctx).Signal(ctx, info, "report."+a.Kind, text, evidence); result.Action == hookwire.Suppress {
		return hookengine.Refusal(result.RuleID, "held this report back", result.HookReason()).Error(), nil
	} else if err := result.Err(); err != nil {
		return "", err
	} else {
		text, evidence = signal.Text, signal.Evidence
	}
	if s.isLeaderSession(machine, session) {
		if a.Kind == upReportDone || len(a.Criteria) > 0 || len(a.Decisions) > 0 || work.Delivery != "" || work.PR != "" || len(work.Files) > 0 {
			return "", fmt.Errorf("a supervisor reports progress, question or blocked with text and evidence; use task_review for acceptance")
		}
		return s.reportToOrigin(ctx, machine, session, a.TodoID, a.Kind, text, evidence, now)
	}
	if len(a.Decisions) > 0 { // the Agent's own calls on its to-do, kept there and shown with the report
		recorded, err := s.recordAgentDecisions(ctx, machine, session, a.Decisions, now)
		if err != nil {
			return "", err
		}
		if len(recorded) > 0 {
			text += "\n\n" + prompts.RenderReportDecisions(recorded)
		}
	}
	if a.Kind == upReportDone {
		defer func() {
			if err == nil {
				if nudge := s.knowledge.DebtNudge(s.canonical(machine), session); nudge != "" {
					res += "\n" + nudge
				}
			}
		}()
	}
	if a.Kind == upReportDone || a.Kind == upReportBlocked {
		origin, h, waiting, herr := s.handoffAnswered(ctx, machine, session, a.Text, a.Evidence)
		if herr != nil {
			return "", herr
		}
		if h != nil {
			return s.reportTaskHandoff(ctx, machine, session, origin, h, a.Kind, text, a.Evidence, now)
		}
		if waiting != "" { // a handoff check waits on this Agent, and this report does not name its head
			defer func() {
				if err == nil {
					res += " A to-do handoff check waits for you: to answer it, report done or blocked with the full head commit " + waiting + " in evidence."
				}
			}()
		}
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return "", err
	}
	t, ok := s.taskOf(ctx, machine, session)
	own, isTask := t, ok
	if !ok || t.Supervision == nil || t.Supervision.Supervisor == "" {
		// Any open todo's agent has a receiver while agent tasks are on (#3617, agent_tasks.go).
		t, ok = s.superviseOpenTodoOf(ctx, machine, session)
	}
	if !ok {
		if handled, reply, err := s.schedAgentReport(ctx, machine, session, a.Kind, text, a.Evidence); handled {
			return reply, err
		}
		if isTask { // an unsupervised task still keeps what its Agent states of its work
			s.recordReportedWork(ctx, own, machine, session, a.Kind, text, work)
		}
		return "Nobody receives this: your work is not a task Persona supervises. Ask the user what you need the usual way.", errNoSupervisor
	}
	if s.agentSupervised(t) {
		// A leader whose task closed leaves the worker to the conversation above it: rehome it now, so this report is
		// told to that conversation. Only an explicit cancellation of the request cancels its workers.
		if lead, _, _ := s.leaderAbove(t); lead.ID == "" || !s.leaderOpen(lead) {
			var cancelled bool
			if t, cancelled = s.rehomeWorker(ctx, t); cancelled {
				return "The parent request was cancelled. Stop here.", errNoSupervisor
			}
		}
	}
	reports, err := criteria.CleanReports(a.Criteria, t.Supervision.DoneWhen)
	if err != nil {
		return "", err
	}
	if !s.upReports.allow(machine, session, now) {
		return "", fmt.Errorf("too many reports: at most %d in %d minutes; put what is left into one report later", reportLimit, int(reportWindow.Minutes()))
	}
	if err := s.recordCriterionReports(ctx, t, machine, session, reports, now.UTC()); err != nil {
		return "", err
	}
	return s.reportNow(ctx, t, machine, session, a.Kind, text, evidence, reports, work, now)
}

// reportNow records progress locally, routes questions and blocks, and associates completed work with the worker turn.
// work is what the report states beyond its words: the stage, PR and delivery it moves, and the files it hands over.
func (s *Service) reportNow(ctx context.Context, t Todo, machine, session, kind, text string, evidence []string, reports []criteria.Report, work reportedWork, now time.Time) (string, error) {
	if s.wakeIsWork(ctx, machine, session) { // it reports from a turn it began on its own: its parked to-do is worked on
		if cur, ok := s.todoNow(t.ID); ok {
			t = cur
		}
	}
	s.recordReportedWork(ctx, t, machine, session, kind, text, work)

	progress := TaskProgress{Kind: kind, Text: clip(oneLine(text), 200), Line: reportLine(s.hello(ctx).Locale, text), At: now.UTC()}
	if text != progress.Text {
		progress.Detail = text
	}
	s.noteProgress(ctx, t.ID, progress)
	s.logf("task %s: %s reports %s", t.ID, short(session), kind)
	if kind == upReportProgress {
		return "Noted for your supervisor on the to-do. Go on with the work.", nil
	}

	g := superviseSignal{Todo: t.ID, Kind: sigWorkerInput, Key: now.UTC().Format(time.RFC3339Nano),
		At: now, Machine: machine, Session: session, Report: kind, Detail: text, Evidence: evidence,
		SourcePermission: devicewire.SourcePermissionFrom(ctx), Members: true, WorkerTurn: s.reportCausalTurn(ctx, t, machine, session)}
	if kind == upReportDone {
		g.Kind = sigWorkerStopped
		g.Evidence = slices.Clone(evidence)
		for _, report := range reports {
			if report.Evidence != "" {
				g.Evidence = append(g.Evidence, report.Evidence)
			}
		}
	}

	reporting, err := s.deliverReportingReport(ctx, t, g)
	if errors.Is(err, errNoSupervisor) {
		return "Nobody receives this: the reporting conversation is no longer available.", err
	}
	if err != nil {
		return "", err
	}
	if !reporting {
		if kind == upReportDone {
			others := s.memberDone(ctx, t, machine, session)
			s.rememberDoneReport(ctx, t, g, others)
			if !others {
				s.recordBriefCompletion(ctx, t, briefCompletionReport, now)
			}
		} else {
			s.keepWorkerInput(ctx, g)
			s.signal(g)
		}
	}

	body := reportBody{Kind: kind, Text: text, Evidence: g.Evidence}
	if _, err := s.appendFeed(ctx, t.Supervision.Supervisor, feedReport, t.ID, body); err != nil {
		s.logf("task %s: report feed: %v", t.ID, err)
	}
	if kind == upReportDone {
		if reporting {
			return "Sent to your supervisor.", nil
		}
		return "Noted for your supervisor: this evidence will be included with your worker turn.", nil
	}
	return "Sent to your supervisor. Continue any remaining work while waiting for a reply.", nil
}

// recordReportedWork keeps what agent machine/session's report of kind states of task t's work (work): its stage, PR and
// delivery, and the files it hands over. A done report of deployed work asks for it to be verified.
func (s *Service) recordReportedWork(ctx context.Context, t Todo, machine, session, kind, text string, work reportedWork) {
	if s.advanceReported(ctx, t, work) && kind == upReportDone {
		go s.askAcceptance(t, machine, session, text) // deployed: verified, by the supervising assistant or the owner
	}
	if len(work.Files) > 0 {
		s.deliverTaskFiles(ctx, t, machine, s.conversationMachine(ctx, s.taskReceiver(ctx, t), ""), work.Files)
	}
}

// deliverReportingReport uses the reporting conversation's ordinary notice path. A reporting task's transient
// supervisor identifies its recipient without attaching a supervision ledger or emitting a worker signal.
func (s *Service) deliverReportingReport(ctx context.Context, t Todo, g superviseSignal) (bool, error) {
	if t.Supervision == nil || t.Supervision.Supervisor != t.Origin {
		return false, nil
	}
	current, ok := s.todoNow(t.ID)
	if !ok || current.DoneAt != nil {
		return true, errNoSupervisor
	}
	if current.Supervision != nil {
		return false, nil
	}
	machine, reporting := s.reporterOf(ctx, t.Origin)
	if !reporting || s.reporterStopped(ctx, t.Origin) {
		return true, errNoSupervisor
	}

	entry := prompts.SuperviseEntry{ID: t.ID, Title: t.Title, Kind: g.Kind, Link: deeplink.Todo(t.ID),
		Session: g.Session, Machine: g.Machine, Report: g.Report, Said: g.Detail, Evidence: g.Evidence}
	msg := relayMsg{From: t.ID, FromTitle: i18n.T(s.lang(ctx), "assistant-conversations.supervision_source"), Tool: noticeTool, At: g.At.UTC(),
		Text: s.renderQueuedDigest(ctx, t.Origin, []prompts.SuperviseEntry{entry})}
	queue := func() error {
		if _, err := s.queueRelayDurable(t.Origin, msg); err != nil {
			return fmt.Errorf("could not queue the report: %w", err)
		}
		s.publish(ctx)
		return nil
	}
	c, ok := s.session(ctx, machine, t.Origin)
	if !ok || s.relayBusy(machine, c) || s.relayWaits(t.Origin, msg) {
		if err := queue(); err != nil {
			return true, err
		}
		s.drainReady(machine, c, ok)
		return true, nil
	}
	if err := s.tryDirectRelay(ctx, machine, t.Origin, &msg); err != nil {
		if s.refusedDirect(ctx, machine, t.Origin, msg, err) {
			return true, err
		}
		s.logf("task %s: reporting report: %v; queued", t.ID, err)
		return true, queue()
	}
	return true, nil
}

func stoppedAgent(c proto.Session) bool { return agentguard.StoppedSession(c) }
