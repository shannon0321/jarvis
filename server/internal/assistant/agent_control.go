package assistant

import (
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
func (s *Service) interruptSendGuarded(ctx context.Context, machine, self string, am Device, c proto.Session, text string, inScope func() bool) (result proto.ToolResult, sendErr error) {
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
		over = errors.As(err, &re) && re.Code == proto.CodeTurnOverBackground // the turn ended before the interrupt landed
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

// moveNextCheck makes at the next check of the open task Agent session of machine is on, with a fresh liveness look, as long
// as self supervises it, and returns what the answer says of it. A task parked meanwhile keeps its own deadline.
func (s *Service) moveNextCheck(ctx context.Context, self, machine, session string, at time.Time) string {
	t, moved := s.openTodoOfAgent(machine, session)
	if moved {
		agents := s.cachedCheckWorkers(t)
		var err error
		if _, moved, err = s.updateSupervisionGuarded(ctx, t.ID, func(cur Todo) bool {
			v := cur.Supervision
			return cur.DoneAt == nil && v != nil && v.Supervisor == self && v.Parking() == nil
		}, func(v *Supervision) bool {
			v.NextCheckAt, v.CheckNote = &at, ""
			v.Control.ResetLiveness(agents, time.Now().UTC())
			return true
		}); err != nil {
			s.logf("task %s: next check: %v", t.ID, err)
			return fmt.Sprintf(" Its next check could not be moved: %v.", err)
		}
	}
	if !moved {
		return " No check was moved: it is on no open task that you supervise, or that task was parked."
	}
	return fmt.Sprintf(" The next check of %s is at %s.", t.ID, at.In(s.location(ctx)).Format("01-02 15:04"))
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
// agent_send of it, or an interrupt's text, before anything is stopped or sent. The node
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
// refusal for a bare /exit or /quit, nil for any other text.
func exitRefused(c proto.Session, t Todo, text string, attachments int) error {
	if !exitText(text) || attachments > 0 {
		return nil
	}
	return fmt.Errorf("%s works for task %q (%s) of another conversation: %s asks to close the agent that task runs on, which is "+
		"not this conversation's to do; nothing was sent or stopped. The user can close it in the app, or with agent_archive "+
		"and close once it is idle and they confirm on the phone", agentLabel(c), t.Title, t.ID, strings.TrimSpace(text))
}

// taskCard puts task id's card into conversation self. wake says how the task came to its Agent when it did not start
// it (#5096, the clients' hand-off badge): wakeActive for an Agent that was running already (one task_plan named, one that
// became a task at its turn's end, a task moved to another conversation), wakeResumed for a closed one that is resumed for
// it. "": the task started its Agent, as task_plan and startAgent do.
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
