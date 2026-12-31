package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxconsumers"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxingest"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxview"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) inboxRoutes() {
	if s.lifecycleHooks.HasInboxRules() {
		s.consumers.RulesChanged()
	}
	s.hookRules.OnChange(s.consumers.RulesChanged)
	s.newInboxIngestDomain().RegisterRoutes(s.handle)
	s.inboxView().RegisterRoutes(s.handle)
	s.consumers.RegisterRoutes(s.handle)
}

// newInboxConsumers is what handles the Inbox's new items (assistant/inboxconsumers).
func (s *Service) newInboxConsumers() *inboxconsumers.Domain {
	rules := &inboxRules{s: s}
	return inboxconsumers.New(inboxconsumers.Dependencies{Store: s.tracedDeliveries(storeOf[inboxconsumers.Store](s)), Book: inboxReader{s},
		Agents: inboxAgents{s}, Specialists: inboxAgents{s}, Rules: rules, Clock: inboxClock{}, Logf: s.logf, NextCron: rules.nextCron, Todos: inboxTodos{s}, Lang: s.lang,
		Handle:  func(ctx context.Context, id, version string) error { return s.inbox.Handle(ctx, id, version) },
		Changed: func(ctx context.Context) { s.hub.InboxChanged(ctx, assistantwire.InboxChanged{}) }})
}

// inboxRules are the manager's lifecycle hooks, the one evaluator, as the Inbox's consumers read them. The hooks are
// wired after the consumers and again with the extensions, so each call reads them as they are.
type inboxRules struct {
	s    *Service
	zone atomic.Pointer[time.Location]
}

func (a *inboxRules) Gate(in hookwire.Invocation, cooling func(string, time.Duration) bool) (hookwire.Decision, string) {
	if a.s.pauses.braked.Load() {
		return hookwire.Decision{Action: hookwire.Pass}, ""
	}
	in.Timestamp = a.localTime(in.Timestamp)
	return a.s.lifecycleHooks.InboxGate(in, cooling)
}

func (a *inboxRules) MatchObserve(in hookwire.Invocation) []hookwire.RuleConfig {
	if a.s.pauses.braked.Load() {
		return nil
	}
	in.Timestamp = a.localTime(in.Timestamp)
	return a.s.lifecycleHooks.MatchObserve(in)
}

func (a *inboxRules) InboxObserveRules() []hookwire.RuleConfig {
	if a.s.pauses.braked.Load() {
		return nil
	}
	return a.s.lifecycleHooks.InboxObserveRules()
}

func (a *inboxRules) Execute(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	return a.s.lifecycleHooks.Execute(ctx, rule, in)
}

func (a *inboxRules) Refresh() {
	ctx := context.Background()
	a.s.hookPauses(ctx)
	a.zone.Store(a.s.location(ctx))
	a.s.lifecycleHooks.Refresh()
}

func (a *inboxRules) localTime(at time.Time) time.Time {
	if loc := a.zone.Load(); loc != nil {
		return at.In(loc)
	}
	return at
}

func (a *inboxRules) nextCron(expr string, after time.Time) (time.Time, error) {
	return nextInboxCron(expr, after, a.zone.Load())
}

func nextInboxCron(expr string, after time.Time, loc *time.Location) (time.Time, error) {
	cron, err := schedcron.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	next := cron.Next(after, loc)
	if next.IsZero() {
		return time.Time{}, errors.New("cron has no occurrence")
	}
	return next, nil
}

// inboxReader reads the Inbox, which is built after its consumers.
type inboxReader struct{ s *Service }

func (a inboxReader) RecentArrivals(ctx context.Context, since time.Time) (map[string]string, error) {
	return a.s.inbox.RecentArrivals(ctx, since)
}

func (a inboxReader) Event(ctx context.Context, id, version string) (assistantwire.InboxEvent, bool, error) {
	return a.s.inbox.Event(ctx, id, version)
}

func (a inboxReader) BoundItems(ctx context.Context, ids ...string) ([]assistantwire.InboxBoundItem, []string, error) {
	return a.s.inbox.BoundItems(ctx, ids...)
}

func (a inboxReader) Sent(ctx context.Context, id string, sent assistantwire.InboxTodoForward) bool {
	return a.s.inbox.Sent(ctx, id, sent)
}

// inboxAgents sends Inbox items to conversations for their consumers.
type inboxAgents struct{ s *Service }

func (a inboxAgents) MainHandingOver(ctx context.Context) bool {
	return a.s.rollover.HandingOver(a.s.settings(ctx).Main)
}

// Deliver sends an item where to says, with its Inbox source, once under the run's id: bound_todo's message to a
// to-do's agent or its supervisor, else to the main conversation (the owner's "Send to Main", a retry or an observe
// rule), the way a push's own delivery goes.
func (a inboxAgents) Deliver(ctx context.Context, to inboxconsumers.AgentTarget, req inboxconsumers.AgentDeliveryRequest) (string, bool, error) {
	switch to.Kind {
	case inboxconsumers.TargetBoundTodo:
		return a.s.sendBoundAgent(ctx, to, req)
	case inboxconsumers.TargetSupervisor:
		return a.s.tellBoundSupervisor(ctx, to.TodoID, req)
	}
	ev := req.Event
	text := prompts.RenderOwnerSentInboxMessage(prompts.ExternalInboxMessage{Language: answerLanguage(a.s.hello(ctx).Locale),
		ID: req.RunID, ItemID: ev.ItemID, Source: ev.Source, Sender: ev.Sender, Title: ev.Title,
		Timestamp: ev.ArrivedAt.UTC().Format(time.RFC3339), Content: ev.Text})
	if req.Batch != nil {
		raw, err := json.Marshal(req.Batch)
		if err != nil {
			return "", false, err
		}
		text = prompts.RenderObservedInboxBatch(prompts.ExternalInboxMessage{Language: answerLanguage(a.s.hello(ctx).Locale),
			ID: req.RunID, ItemID: ev.ItemID, Source: ev.Source, Title: ev.Title, Content: string(raw), OmittedCount: req.Batch.OmittedCount})
	}
	target, code, err := inboxIngestAdapter{a.s}.DeliverMain(ctx, inboxingest.MainMessage{ItemID: ev.ItemID, OnceID: req.RunID,
		Source: ev.Source, Title: ev.Title, Text: text, Observe: req.Batch != nil})
	var lost inboxingest.UnknownDelivery
	switch {
	case err == nil:
		if req.Batch == nil {
			a.s.inbox.RecordMainForward(ctx, ev.ItemID, target.MachineID, target.SessionID)
		}
		return "session:" + target.MachineID + "/" + target.SessionID, false, nil
	case code == inboxingest.CodeNoMainConversation:
		return "", false, inboxconsumers.Refused{Err: errors.New(i18n.T(a.s.lang(ctx), "assistant-inboxview.err_no_main"))}
	case code == inboxingest.CodeWorkAssistant:
		return "", false, inboxconsumers.Refused{Err: errors.New(i18n.Localize(err, a.s.lang(ctx)))}
	}
	return "", errors.As(err, &lost), err
}

// Computer resolves the approved destination without admitting work or guest machines.
func (a inboxAgents) Computer(ctx context.Context, t hookwire.AgentTargetConfig) (string, error) {
	m, ok := a.s.machineByName(ctx, t.Machine)
	if !ok || !(agentMachines{a.s}).Trusted(ctx, m.ID) || assistantWorkspace(m, t.Cwd) {
		return "", inboxconsumers.Refused{Err: errors.New("inbox: target requires a confirmed personal computer and a worker directory")}
	}
	return m.ID, nil
}

func (a inboxAgents) Session(ctx context.Context, machine, sid string) (proto.Session, bool, error) {
	if _, archived, err := a.s.archivedRow(ctx, machine, sid); archived || err != nil {
		return proto.Session{}, false, err
	}
	if a.s.sessionDeleted(ctx, machine, sid) || a.s.isMain(ctx, sid) || a.s.activeTodoOf(machine, sid) != "" {
		return proto.Session{}, false, nil
	}
	return a.s.sessionNow(ctx, machine, sid)
}

// Start leaves the first input to Send, once the actual session has its restricted role.
func (a inboxAgents) Start(ctx context.Context, machine string, t hookwire.AgentTargetConfig) (proto.Session, error) {
	params, err := a.s.AgentStartParams(ctx, AgentStartParams{MachineID: machine, Params: map[string]any{
		"launch": "engine", "first_input_deferred": true, "cwd": t.Cwd, "title": t.Title, "tier": t.Tier,
		"launcher": t.Launcher, "model": t.Model, "effort": t.Effort,
	}})
	if err != nil {
		return proto.Session{}, err
	}
	agent, _ := params["agent_type"].(string)
	mode := inboxconsumers.SpecialistMode(agent, t.Role)
	if mode == harnesspolicy.ModeReadOnly {
		nodes, ok := a.s.physicalDevices().(nodeAnnouncer)
		if !ok || !nodes.NodeAnnounced(machine, nodeproto.UnattendedReadOnly) {
			return proto.Session{}, i18n.Err("rpc-errors.readonly_unsupported")
		}
	}
	params["permission_mode"] = mode
	delete(params, "plan_then")
	var res struct{ Session proto.Session }
	if err := a.s.call(ctx, machine, DeviceSessionStart, params, &res); err != nil {
		return proto.Session{}, err
	}
	a.s.nameStartedAgent(ctx, machine, res.Session, t.Title)
	return res.Session, nil
}

func (a inboxAgents) Send(ctx context.Context, machine, sid string, t hookwire.AgentTargetConfig, req inboxconsumers.AgentDeliveryRequest) (bool, error) {
	raw, err := json.Marshal(req.Batch)
	if err != nil {
		return false, err
	}
	msg := prompts.ExternalInboxMessage{Language: answerLanguage(a.s.hello(ctx).Locale), ID: req.RunID, ItemID: req.Event.ItemID,
		Source: req.Event.Source, Title: req.Event.Title, Content: string(raw), OmittedCount: req.Batch.OmittedCount, Instructions: t.Prompt, ReadOnly: t.Role == "read_only"}
	source := &proto.MessageSource{Kind: proto.SourceInbox, Title: t.Title, TurnID: req.RunID}
	cause, _ := causality.RuleWork(hookwire.CausalContext{RootID: req.RunID, Trust: hookwire.TrustExternalUntrusted})
	err = a.s.call(causality.WithContext(ctx, cause), machine, DeviceSessionSend, map[string]any{
		"session_id": sid, "text": prompts.RenderInboxTriage(msg), "once_id": req.RunID, "resume_only": true, "message_source": source, "compact_if_full": true,
	}, nil)
	return scheduledUnknown(err), err
}

// Inbox workers keep native cards available in the app without broadcasting their turns.
func (s *Service) inboxWorker(ctx context.Context, machine, sid string) bool {
	role, err := s.roles.Of(ctx, s.canonical(machine), sid)
	return err == nil && sessioncap.InboxRole(role)
}

// Only an explicit request about a delivered item goes to Main, once per batch.
func (s *Service) inboxAgentReport(ctx context.Context, machine, session, kind, text string, evidence []string) (string, error) {
	if kind != upReportQuestion && kind != upReportBlocked {
		return "No escalation requested.", nil
	}
	if len(evidence) == 0 {
		return "", errors.New("give the delivery_id first in evidence")
	}
	ref := "session:" + s.canonical(machine) + "/" + session
	item, ok := s.inboxView().ForAgent(ref).Get(ctx, evidence[0])
	if !ok {
		return "", errors.New("no such delivery to this worker")
	}
	itemID, run := item.ID, item.Deliveries[0].RunID
	id := run + "-escalation"
	msg := prompts.RenderInboxEscalation(prompts.ExternalInboxMessage{ID: id, ItemID: itemID, Source: item.Source, Title: item.Title, Content: text})
	ctx = causality.WithContext(ctx, hookwire.CausalContext{RootID: run, DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted})
	_, _, err := (inboxIngestAdapter{s}).DeliverMain(ctx, inboxingest.MainMessage{ItemID: itemID, OnceID: id, Source: item.Source, Title: item.Title, Text: msg})
	if err != nil {
		return "", err
	}
	return "Sent to Main.", nil
}

// sendBoundAgent sends bound_todo's message to a to-do's agent: queued while it works, resumed first when it stopped,
// and only after a stop the owner did not make. It reads as the Inbox's, never the owner's, and its turn is outside
// content one dispatch on.
func (s *Service) sendBoundAgent(ctx context.Context, to inboxconsumers.AgentTarget, req inboxconsumers.AgentDeliveryRequest) (string, bool, error) {
	task, ok := s.todoNow(to.TodoID)
	if !ok || !taskOpen(task) {
		return "", false, errors.New("the to-do is closed")
	}
	c := to.Conversation
	am, ok := s.device(ctx, c.MachineID)
	if !ok {
		return "", false, errors.New("its machine is offline")
	}
	source := &proto.MessageSource{Kind: proto.SourceInbox, Title: clip(oneLine(req.Event.Source+": "+req.Event.Title), 80), TurnID: req.RunID}
	text := prompts.MessageSourceText(req.Text, source)
	params := map[string]any{"session_id": c.SessionID, "text": text, "once_id": req.RunID, "resume_only": true, "message_source": source}
	cause, _ := causality.RuleWork(hookwire.CausalContext{RootID: req.RunID, Trust: hookwire.TrustInternal})
	ctx = causality.WithContext(ctx, cause)
	self := cmp.Or(supervisorOf(task), task.Origin)
	if to.Stopped {
		if err := s.resumeAllowed(ctx, self, am, c); err != nil {
			return "", false, err
		}
	}
	// Its turn is followed like any the task's agent is given: one with no output is noted (inbox_no_output.go).
	known, err := s.recordTaskInboxEvent(ctx, taskInboxEvent{ID: req.RunID, Key: req.Event.ItemID + "@" + req.Event.Version,
		Todo: task.ID, Machine: c.MachineID, Session: c.SessionID, Prompt: text, Inbox: taskInboxSource{Item: req.Event.ItemID,
			Sender: req.Event.Sender, Preview: clip(oneLine(req.Event.Text), 140), URL: req.URL, Count: 1}})
	if err != nil {
		return "", false, err
	}
	if to.Stopped {
		_, err = s.resumeAndSend(ctx, self, am, c, false, params, "auto-forwarded Inbox event for "+req.URL, req.Text, "")
	} else {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()
		err = s.call(sctx, c.MachineID, DeviceSessionSend, params, nil)
	}
	uncertain := err != nil && sendUnknown(err)
	if err != nil && !uncertain && !known {
		s.forgetTaskInboxEvent(context.WithoutCancel(ctx), req.RunID) // nothing went, so no turn will answer it
	}
	return "session:" + c.MachineID + "/" + c.SessionID, uncertain, err
}

// tellBoundSupervisor hands what a to-do's agent could not take to the conversation that supervises it, through the
// durable relay queue while that conversation is busy or away.
func (s *Service) tellBoundSupervisor(ctx context.Context, todoID string, req inboxconsumers.AgentDeliveryRequest) (string, bool, error) {
	t, ok := s.todoNow(todoID)
	if !ok {
		return "", false, errors.New("the to-do is gone")
	}
	machine, conv := s.resolveFallbackSupervisorConversation(ctx, t)
	if machine == "" || conv == "" {
		return "", false, errors.New("no supervising conversation")
	}
	msg := relayMsg{From: t.ID, FromTitle: "Task " + clip(oneLine(t.Title), 60), Tool: noticeTool, Text: req.Text,
		OnceID: req.RunID + "-supervisor", At: time.Now().UTC(), InboxRun: req.RunID}
	if accepted, why := s.deliverFallbackRelay(ctx, machine, conv, msg); !accepted {
		return "", false, errors.New(why)
	}
	return "session:" + machine + "/" + conv, false, nil
}

// resolveFallbackSupervisorConversation picks the conversation that supervises t for bound_todo's fallback: it holds for
// owner-waiting tasks, and a leader-agent-supervised task's goes to the conversation above the leader.
func (s *Service) resolveFallbackSupervisorConversation(ctx context.Context, t Todo) (machineID, convID string) {
	here := s.settings(ctx)
	if here.MachineID == "" {
		return "", ""
	}
	if t.Supervision == nil && t.Origin == "" {
		return "", ""
	}

	var candidates []string
	add := func(id string) {
		if id == "" || slices.Contains(candidates, id) {
			return
		}
		if _, _, isLeaderAgent := parseLeaderRef(id); isLeaderAgent {
			return
		}
		candidates = append(candidates, id)
	}

	if t.Supervision != nil {
		sup := t.Supervision.Supervisor
		if _, _, isLeaderAgent := parseLeaderRef(sup); isLeaderAgent {
			if up, _ := s.supervisorAboveTask(ctx, t); up != "" {
				add(up)
			}
			add(here.Main)
		} else {
			if sup != "" {
				add(sup)
			}
			if sup == "" || sup == here.Main {
				add(here.Main)
			}
		}
		add(t.Origin)
		add(here.Main)
	} else {
		add(t.Origin)
	}

	// Prefer a currently listed assistant conversation on the assistant machine.
	for _, id := range candidates {
		if c, ok := s.session(ctx, here.MachineID, id); ok && c.Assistant {
			return here.MachineID, id
		}
	}
	// Otherwise fall back to the first valid supervising conversation (durable queue delivers once it reconnects).
	for _, id := range candidates {
		if id == here.Main {
			return here.MachineID, id
		}
	}
	if len(candidates) > 0 {
		return here.MachineID, candidates[0]
	}
	return "", ""
}

func (s *Service) deliverFallbackRelay(ctx context.Context, machineID, convID string, msg relayMsg) (accepted bool, failReason string) {
	c, ok := s.session(ctx, machineID, convID)
	if !ok || s.relayBusy(machineID, c) || s.relayWaits(convID, msg) {
		n, err := s.queueRelayDurable(convID, msg)
		if err != nil || n == 0 {
			return false, "supervisor queue unavailable"
		}
		s.publish(ctx)
		s.drainReady(machineID, c, ok)
		return true, ""
	}
	if err := s.tryDirectRelay(ctx, machineID, convID, &msg); err != nil {
		if s.refusedDirect(ctx, machineID, convID, msg, err) {
			return false, "supervisor delivery refused"
		}
		s.logf("inbox: todo forward fallback to %s: %v; queueing", short(convID), err)
		n, qerr := s.queueRelayDurable(convID, msg)
		if qerr != nil || n == 0 {
			return false, "supervisor delivery failed"
		}
		s.publish(ctx)
		return true, ""
	}
	return true, ""
}

// inboxView is the owner's Inbox view (assistant/inboxview), with its triage records; it keeps no state of its own.
func (s *Service) inboxView() *inboxview.Domain {
	return inboxview.New(inboxview.Dependencies{Book: s.inbox, Event: s.inbox.Event, Handle: s.inbox.Handle, Store: storeOf[inboxview.Store](s), Flow: s.consumers})
}

func (s *Service) newInboxIngestDomain() *inboxingest.Domain {
	a := inboxIngestAdapter{s: s}
	return inboxingest.New(inboxingest.Dependencies{
		Store:     s.tracedReceipts(storeOf[inboxingest.Store](s)),
		Book:      s.inbox,
		Deliverer: a,
		Language:  func(ctx context.Context) string { return answerLanguage(s.hello(ctx).Locale) },
		Logf:      s.logf,
	})
}

// tracedReceipts and tracedDeliveries record each delivery's outcome in the wiring's record as it is settled, by a
// push's own hand-off and by the consumers' runner alike.
func (s *Service) tracedReceipts(store func() inboxingest.Store) func() inboxingest.Store {
	return func() inboxingest.Store {
		if st := store(); st != nil {
			return receiptStore{st, s}
		}
		return nil
	}
}

func (s *Service) tracedDeliveries(store func() inboxconsumers.Store) func() inboxconsumers.Store {
	return func() inboxconsumers.Store {
		if st := store(); st != nil {
			return deliveryStore{st, s}
		}
		return nil
	}
}

type receiptStore struct {
	inboxingest.Store
	s *Service
}

func (r receiptStore) SettleInboxDelivery(ctx context.Context, row managerstore.InboxDelivery) error {
	return r.s.traceDelivery(row, r.Store.SettleInboxDelivery(ctx, row))
}

type deliveryStore struct {
	inboxconsumers.Store
	s *Service
}

func (d deliveryStore) SettleInboxBatch(ctx context.Context, rows []managerstore.InboxDelivery, breaker int) error {
	if err := d.Store.SettleInboxBatch(ctx, rows, breaker); err != nil {
		return err
	}
	for _, row := range rows {
		if row.State != assistantwire.InboxDeliverySkipped {
			return d.s.traceDelivery(row, nil)
		}
	}
	return d.s.traceDelivery(rows[0], nil)
}

// traceDelivery records a delivery that was settled; one that waits to go again has no outcome yet.
func (s *Service) traceDelivery(row managerstore.InboxDelivery, err error) error {
	if err == nil && row.State != assistantwire.InboxDeliveryPending {
		s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainInbox, Event: "InboxDelivery",
			Plane: string(hookwire.Manager), Stage: "deliver", RuleID: row.RuleID, ReceiptID: row.RunID, Outcome: row.State})
	}
	return err
}

type inboxIngestAdapter struct{ s *Service }

// InboxItemsJSON is the read adapter for the owner's Inbox view.
func (s *Service) InboxItemsJSON(ctx context.Context) ([]json.RawMessage, error) {
	return s.inbox.InboxItemsJSON(ctx)
}

// SetInboxItemDone is the owner's filing adapter.
func (s *Service) SetInboxItemDone(ctx context.Context, id string, done bool) error {
	return s.inbox.SetInboxItemDone(ctx, id, done)
}

func (s *Service) InboxItemJSON(ctx context.Context, id string) (json.RawMessage, bool) {
	return s.inbox.InboxItemJSON(ctx, id)
}

func (s *Service) InboxForget(ctx context.Context, source string) (int, error) {
	return s.inbox.InboxForget(ctx, source)
}

func (s *Service) InboxRepoMutes(ctx context.Context, params assistantwire.InboxRepoMutes) ([]string, error) {
	return s.inbox.InboxRepoMutes(ctx, params)
}

func (a inboxIngestAdapter) DeliverMain(ctx context.Context, msg inboxingest.MainMessage) (inboxingest.MainTarget, string, error) {
	cfg := a.s.settings(ctx)
	machine := cfg.mainRouteMachine()
	if cfg.Main == "" || machine == "" {
		return inboxingest.MainTarget{}, inboxingest.CodeNoMainConversation, errors.New("no main conversation is configured")
	}
	if a.s.isWorkMachine(machine) {
		return inboxingest.MainTarget{}, inboxingest.CodeWorkAssistant, errWorkAssistant
	}
	if err := a.s.conversationAvailable(ctx, machine, cfg.Main); err != nil {
		return inboxingest.MainTarget{}, inboxingest.CodeMainUnavailable, err
	}
	params, err := a.s.sendParams(ctx, SendParams{MachineID: machine, SessionID: cfg.Main, VerbatimText: true, Params: map[string]any{
		"session_id": cfg.Main, "text": msg.Text, "once_id": msg.OnceID, "resume_only": true,
		"message_source": &proto.MessageSource{Kind: proto.SourceInbox, Title: clip(oneLine(msg.Source+": "+msg.Title), 80), TurnID: msg.OnceID},
	}})
	if err != nil {
		return inboxingest.MainTarget{}, "", err
	}
	if msg.Observe {
		cause, _ := causality.RuleWork(hookwire.CausalContext{RootID: msg.OnceID, Trust: hookwire.TrustInternal})
		ctx = causality.WithContext(ctx, cause)
	}
	if err := a.s.call(ctx, machine, DeviceAssistantSend, params, nil); err != nil {
		if scheduledUnknown(err) { // the Inbox's runner sends again by itself what did not go
			err = inboxingest.UnknownDelivery{Err: err}
		}
		return inboxingest.MainTarget{}, "", err
	}
	return inboxingest.MainTarget{MachineID: machine, SessionID: cfg.Main}, "", nil
}

// wiringInbox is the Inbox as Settings › Wiring reads it: its flow, its ledger's rules, and the ways into it.
type wiringInbox struct{ s *Service }

func (w wiringInbox) Flow(ctx context.Context) (assistantwire.InboxFlowSnapshot, error) {
	return w.s.consumers.Flow(ctx)
}

func (w wiringInbox) Facts(ctx context.Context, since time.Time) (wiringstore.InboxFacts, error) {
	st, ok := wiringstore.Of(w.s.store())
	if !ok {
		return wiringstore.InboxFacts{}, errors.New("no database on this manager")
	}
	return st.InboxWiring(ctx, since)
}

func (w wiringInbox) Runs(ctx context.Context, ruleID string, limit int) ([]assistantwire.InboxDeliverySummary, error) {
	runs, err := w.s.consumers.Runs(ctx, ruleID, limit)
	return runs.Runs, err
}

// Channels are the chat plugins that talk with the assistant, the connectors the Inbox can pull from and the sources
// that pushed in the last seven days, from what the manager holds: no program or account is asked.
func (w wiringInbox) Channels(ctx context.Context) ([]wiring.Channel, error) {
	var out []wiring.Channel
	views, err := w.s.channelsNow(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if !v.Installed || v.Source != channel.SourcePlugin || v.Kind != channel.KindIM && v.Kind != channel.KindMention {
			continue
		}
		c := wiring.Channel{Class: wiring.ChatPlugins, ID: v.ID, Title: v.Name, Coverage: "observed", State: "enabled",
			DirectMain: w.directMain(ctx, v), Toggle: &assistantwire.WiringToggle{Extension: v.Plugin, Point: "channel", ID: v.ID}}
		switch v.State {
		case channel.StateNotConnected:
			c.State = "unauthenticated"
		case channel.StateDisabled:
			c.State = "disabled"
		case channel.StateError:
			c.State = "read_error"
		}
		if !v.LastEventAt.IsZero() {
			at := v.LastEventAt.UTC()
			c.LastEventAt = &at
		}
		out = append(out, c)
	}
	for _, src := range w.s.extensionWiring(ctx) {
		if src.Kind == extwire.WiringConnector && src.Pulls {
			out = append(out, wiringConnectorChannel(src))
		}
	}
	pushes, err := w.s.inbox.PushSources(ctx, time.Now().Add(-7*24*time.Hour))
	if err != nil {
		return nil, err
	}
	for _, p := range pushes {
		at := p.LastAt.UTC()
		// The push route is open; whether the sender is well nothing here can tell, and its name is what it says.
		out = append(out, wiring.Channel{Class: wiring.HTTPPush, ID: p.Name, Title: p.Name, State: "enabled",
			Source: assistantwire.InboxPushSource + p.Name, Coverage: "unobserved", TrustSelfReported: true, Received: p.Received,
			LastEventAt: &at})
	}
	return out, nil
}

// directMain: the channel talks with the main conversation: the owner's choice of target, else a chat's default.
func (w wiringInbox) directMain(ctx context.Context, v channel.View) bool {
	c := &w.s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	w.s.loadChannelsLocked(ctx)
	target := w.s.channelPrefLocked(v.ID).Target
	if target == nil {
		return v.Kind == channel.KindIM
	}
	return target.Kind == channel.TargetMain
}

// wiringConnectorChannel is a connector's way into the Inbox, by its last read: enabled but never read is unobserved.
func wiringConnectorChannel(src extwire.WiringSource) wiring.Channel {
	c := wiring.Channel{Class: wiring.Connectors, ID: src.ID, Title: src.Name, Source: src.ID, Coverage: "observed",
		State: "enabled"}
	switch {
	case !src.Enabled, !src.Inbox, src.State == connector.StateDisabled, src.State == connector.StateNotConfigured:
		c.State = "disabled"
	case src.State == connector.StateNotSignedIn, src.State == connector.StateNoPermission:
		c.State = "unauthenticated"
	case src.State == connector.StateError, src.State == connector.StateRateLimited:
		c.State = "read_error"
	case src.State != connector.StateOK || src.LastSync.IsZero():
		c.State, c.Coverage = "unobserved", "unobserved"
	}
	if !src.LastSync.IsZero() {
		at := src.LastSync.UTC()
		c.LastObservedAt = &at
	}
	if !src.LastEvent.IsZero() {
		at := src.LastEvent.UTC()
		c.LastEventAt = &at
	}
	if src.Extension != "" {
		c.Toggle = &assistantwire.WiringToggle{Extension: src.Extension, Point: src.Point, ID: src.ID}
	}
	return c
}
