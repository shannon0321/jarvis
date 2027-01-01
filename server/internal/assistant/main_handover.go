package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/continuity"
	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Replacing the main conversation (#4866): the open tasks of the main
// conversation that was put away (POST /api/v1/assistant/main/new) or replaced in the settings go to the main one now.
// Their supervisor and their origin move together, as a closed leader's workers are rehomed (task_leader.go): every
// check that compares the supervisor with a conversation (agent_send's provenance, the done judge's, task_plan's,
// task_review) then counts the new main conversation as the one that handed the task out, and the task's receipts,
// reviews and reports go to its feed instead of an archived one nobody opens. The ledger is kept as it is (criteria,
// reviews, round, parking, waits on the owner); a task waiting for review is signalled again to the new main
// conversation. Only a previously assigned legacy background notice may still finish in the old background conversation;
// no new background route is created (#5732). The card of a task the new main supervises is put there (the old
// conversation keeps its history). Closed tasks and the owner's own
// to-dos are not touched.
//
// Between main/new or main/clear and the owner's next message there is no main conversation. The replaced one still
// answers its Agents, but it may close no task any more, so no verdict is asked of it (reviewTo).

// rememberMain records the previous binding in the same settings write that
// changes Main. Card claims see the change before delivery can resume.
func (v *Settings) rememberMain(machine, id string, until time.Time) {
	v.Former = rollover.RotateFormer(v.Former, FormerMain{MachineID: machine, SessionID: id, Until: until}, maxFormerMains, func(f FormerMain) string { return f.SessionID })
}

// supervising is who supervises the to-do with ledger v: the conversation or supervisor Agent it names, else origin,
// which handed the to-do out.
func supervising(v *Supervision, origin string) string {
	return strings.TrimPrefix(cmp.Or(v.Supervisor, origin), "supervisor:")
}

// asksVerdict: signal g asks whoever hears it to rule on to-do t. Its Agent stopped, all its parts are closed, or its
// check came due while it awaits its review.
func asksVerdict(g superviseSignal, t Todo) bool {
	return g.Kind == sigWorkerStopped || g.Kind == sigParentCloseout || g.Kind == sigCheckDue && t.ReviewState() == reviewPending
}

// reviewTo is the conversation signal g goes to, which was routed to conversation to. One that asks for a verdict goes to
// no main conversation that was replaced, and while such a one supervises the task it goes nowhere (""): it waits until
// the next one has the task, unless that one is told of it then (toldWithTask).
func (s *Service) reviewTo(cfg Settings, g superviseSignal, to string) string {
	t, ok := s.todoNow(g.Todo)
	if !ok || !asksVerdict(g, t) {
		return to
	}
	if g.Kind == sigParentCloseout && supervisorOf(t) == "" {
		return cfg.Main
	}
	if t.Supervision != nil {
		if by := supervising(t.Supervision, t.Origin); cfg.mainNow(by) != by {
			return ""
		}
	}
	return cfg.mainNow(to)
}

// toldWithTask: nobody needs to hear of signal g by itself any more, as handOverTask tells the next main conversation of
// it: its task awaits the review of a replaced one, or came from it while a stop was still queued for it (to, "" for no
// queue).
func (s *Service) toldWithTask(cfg Settings, g superviseSignal, to string) bool {
	t, ok := s.todoNow(g.Todo)
	if !ok || t.Supervision == nil || g.Kind != sigWorkerStopped && g.Kind != sigCheckDue {
		return false
	}
	by := supervising(t.Supervision, t.Origin)
	if cfg.mainNow(by) != by {
		return t.ReviewState() == reviewPending
	}
	return g.Kind == sigWorkerStopped && by != "" && by == cfg.Main && cfg.mainNow(to) != to
}

// handOverMainTasks moves the open tasks of conversation from, a main conversation that was replaced, to conversation
// to, the main one now; it answers how many moved. from == to: a replaced one is the main one again, and hears of the
// reviews its tasks await, which nobody was told of meanwhile (toldWithTask).
func (s *Service) handOverMainTasks(ctx context.Context, from, to string) int {
	if from == "" || to == "" || s.isLeaderRef(from) {
		return 0
	}
	if from != to && s.ruleFiles != nil {
		s.ruleFiles.ReleaseSession(ctx, from)
	}
	if s.conditions != nil {
		toMachine := s.canonical(s.settings(ctx).mainRouteMachine())
		if err := s.conditions.ReassignSession(ctx, from, toMachine, to); err != nil {
			s.logf("assistant: hand over watches from %s to %s: %v", short(from), short(to), err)
		}
	}
	var moved []string
	for _, t := range s.todosOf(ctx, "*") {
		if t.DoneAt != nil || t.Cancelled() {
			continue
		}
		heldBy := func(v *Supervision) bool { return supervising(v, t.Origin) == from }
		ledger := t.Supervision != nil && (heldBy(t.Supervision) || t.Supervision.Above == from)
		if t.Origin != from && !ledger {
			continue
		}
		if s.handOverTask(ctx, t, from, to, heldBy) {
			moved = append(moved, t.ID)
		}
	}
	if len(moved) > 0 {
		// Main startup can hold the book a digest needs. Join the routing
		// lock after startup, including cards still choosing their holder.
		if from != to && s.taskStarting.BeginEffect() {
			go func() {
				defer s.taskStarting.Finish()
				for _, id := range moved {
					s.moveWorkerQuestions(context.WithoutCancel(ctx), id, from, to)
				}
			}()
		}
		s.logf("assistant: %d open task(s) of the replaced main conversation %s handed to %s", len(moved), short(from), short(to))
		s.supervise.mu.Lock()
		s.retryDigestLocked(0) // for the stops that waited (reviewTo)
		s.supervise.mu.Unlock()
	}
	return len(moved)
}

// setTodoOrigin gives to-do id to conversation origin: the stored row, then memory, which setTodoRow leaves alone for
// every other writer.
func (s *Service) setTodoOrigin(ctx context.Context, id, origin string) error {
	if _, err := s.editTodo(ctx, id, managerstore.TodoEdit{Origin: &origin}); err != nil {
		return err
	}
	todoEdit := s.todos.Edit()
	if m := todoEdit.Item(id); m != nil {
		m.Origin = origin
	}
	todoEdit.Close()
	s.todosChanged(ctx)
	return nil
}

// handOverTask moves task t from conversation from to conversation to (handOverMainTasks): its origin when it is
// from, its supervisor when heldBy says the ledger is from's. Its card goes to the new conversation with its supervision
// (a leader keeps the card it has, and a task "Move to…" already moved has its card there). False when nothing moved
// (a write failed: the next pass tries again).
func (s *Service) handOverTask(ctx context.Context, t Todo, from, to string, heldBy func(*Supervision) bool) bool {
	moved, supervised := false, false
	if t.Origin == from {
		if err := s.setTodoOrigin(ctx, t.ID, to); err != nil {
			s.logf("task %s: hand over to the main conversation: origin: %v", t.ID, err)
			return false
		}
		moved = true
	}
	if t.Supervision != nil {
		pending, awaitingMain := false, false
		v, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
			above := v.Above == from // the conversation above a supervisor Agent follows the main conversation
			if above {
				v.Above = to
			}
			cur := t
			cur.Supervision = v
			if !heldBy(v) {
				awaitingMain = above && cur.AwaitingMain()
				return above // a leader's, or moved meanwhile
			}
			v.Supervisor = to
			pending = v.State == reviewPending
			awaitingMain = cur.AwaitingMain()
			return true
		})
		switch {
		case err != nil:
			s.logf("task %s: hand over to the main conversation: %v", t.ID, err)
		case changed:
			moved, supervised = true, true
			// The old conversation was told, or nobody was; the new one has not been. A stop queued for the old one counts too, as
			// it leaves that queue (toldWithTask), unless the old one is the new one and gets it.
			queued := slices.ContainsFunc(s.queuedDigestSignals(from), func(g superviseSignal) bool { return g.Todo == t.ID && g.Kind == sigWorkerStopped })
			if queued && from != to || pending && !queued {
				s.turnsTold(ctx, s.takePending(t.ID, sigWorkerStopped, sigCheckDue)) // what is still on its way says no more than this
				s.signal(superviseSignal{Todo: t.ID, Kind: sigWorkerStopped, Key: reviewKey(&v), Detail: "the main conversation changed; this task is handed to you for review"})
			}
			if awaitingMain && from != to {
				if last := v.LastReview(); last != nil {
					s.takePending(t.ID, supervision.MainCloseout)
					_ = s.queueSignal(s.mainCloseoutSignal(ctx, Todo{ID: t.ID, Supervision: &v}, *last))
				}
			}
		}
	}
	if moved && from != to && !s.agentSupervised(t) {
		if wb := s.wakeBooks()[sigParentCloseout]; wb != nil {
			if mark, _ := wb.Of(ctx, t.ID); mark != nil && (mark.Target == "" || mark.Target == from) {
				// Keep the receipt until the successor's delivery replaces it. A concurrent
				// sweep would otherwise raise the same child set as a fresh closeout.
				_ = s.queueSignal(superviseSignal{Todo: t.ID, Kind: sigParentCloseout, Key: mark.HandoverKey(to), To: to})
			}
		}
	}
	if supervised && from != to {
		s.taskCard(ctx, to, t.ID, wakeActive) // its card follows it (the old conversation keeps its history)
	}
	if moved {
		s.logf("task %s: the main conversation %s was replaced; %s takes it over", t.ID, short(from), short(to))
	}
	return moved
}

// handOverFormerMainTasks moves what a former main conversation (Settings.Former) still holds to the main one: switches
// made before tasks moved with the main conversation, and a move a restart or a failed write cut short. It runs from the
// supervision loop and is idempotent: a moved task is no longer the former conversation's.
func (s *Service) handOverFormerMainTasks(ctx context.Context) {
	cfg := s.settings(ctx)
	if cfg.Main == "" || len(cfg.Former) == 0 {
		return
	}
	for _, f := range cfg.Former {
		if f.SessionID != cfg.Main {
			s.handOverMainTasks(ctx, f.SessionID, cfg.Main)
		}
	}
}

func (s *Service) newRolloverDomain() *rollover.Domain {
	return rollover.New(rollover.Dependencies{Host: rolloverHost{s}, Logf: s.logf, Store: storeOf[rollover.AttemptStore](s)()})
}

func (s *Service) rolloverTool(ctx context.Context, call toolreg.CallContext, _ string, args json.RawMessage) (proto.ToolResult, error) {
	text, err := s.rollover.HandleTool(ctx, call.MachineID, call.SessionID, args)
	return proto.TextResult(text, false), err
}

type rolloverHost struct{ s *Service }

func (h rolloverHost) MainSession(ctx context.Context) (rollover.SessionTarget, bool) {
	cfg := h.s.settings(ctx)
	machine := cfg.mainRouteMachine()
	if cfg.Main == "" || machine == "" {
		return rollover.SessionTarget{}, false
	}
	row, ok := h.s.session(ctx, machine, cfg.Main)
	if !ok {
		return rollover.SessionTarget{}, false
	}
	target := rollover.SessionTargetFromProto(machine, cfg.Main, row, mainCompactWindowOf(cfg))
	target.Busy = target.Busy || backgroundRunning(row) || !row.Assistant || row.PaneID != "" || !h.s.segmentsEnabled(ctx)
	target.Epoch = 1
	if st, ok := h.s.store().(logicalConversationStore); ok {
		c, err := st.LogicalConversation(ctx, machine, cfg.Main)
		if err != nil || c != nil && (c.Deleted || c.Switch != nil) {
			return rollover.SessionTarget{}, false
		}
		if c != nil {
			target.Epoch = c.Epoch
		}
	}
	return target, true
}

func (h rolloverHost) Checkpoint(ctx context.Context, req rollover.CheckpointRequest) (rollover.Checkpoint, error) {
	seed, err := h.s.continuity.Handoff(ctx, continuity.Reader{Machine: req.MachineID, Session: req.SessionID},
		continuity.Handoff{ID: req.ID, Reason: req.Reason, Percent: req.ContextPercent, Brief: req.Brief})
	return rollover.Checkpoint{Seed: seed.Text, Rules: seed.Rules, TranscriptRef: seed.TranscriptRef, Snapshot: seed.Snapshot}, err
}

func (h rolloverHost) CreateAndSwitchMain(ctx context.Context, req rollover.CutoverRequest) (rollover.CutoverResult, error) {
	pick, hasPick := h.s.modelPickOf(ctx, req.MachineID, req.PreviousSessionID)
	cur, known := h.s.session(ctx, req.MachineID, req.PreviousSessionID)
	launcher, model, effort := rollover.InheritExecution(hasPick, pick.Launcher, pick.Model, pick.Effort, cur)
	cfg := h.s.settings(ctx)
	if !known || cfg.Main != req.PreviousSessionID || cfg.mainRouteMachine() != req.MachineID ||
		contextpolicy.Identity(contextpolicy.Native(cur)) != req.NativeIdentity {
		return rollover.CutoverResult{}, errors.New("main conversation changed before cutover")
	}
	launcher, model, effort = cmp.Or(launcher, cur.Launcher, sessionEngineAgent(cur)), cmp.Or(model, cur.Model), cmp.Or(effort, cur.Effort)
	policy := rolloverContextPolicy(cur, launcher, model)
	handoff, err := json.Marshal(mainHandoff{Summary: req.Seed, Rules: req.Rules, Rollover: true})
	if err != nil {
		return rollover.CutoverResult{}, err
	}
	_, err = h.s.beginLogicalSwitch(ctx, req.MachineID, req.PreviousSessionID, logicalSwitchRequest{
		OperationID: req.RolloverID, ExpectedEpoch: req.Epoch, MachineID: h.s.logicalExecutionMachine(ctx, req.MachineID, req.PreviousSessionID),
		Launcher: launcher, Model: model, Effort: effort, ContextPolicy: policy,
		PermissionMode: cur.PermissionMode, handoff: handoff, snapshot: req.Snapshot,
	})
	if err == nil || req.Auto || req.Epoch != 1 || !rollover.LegacySegmentPeer(err) {
		return rollover.CutoverResult{SegmentPending: err == nil}, err
	}
	return h.switchLegacyMain(ctx, req, cur, pick, hasPick, launcher, model, effort)
}

func rolloverContextPolicy(row proto.Session, launcher, model string) *proto.ContextPolicy {
	b := contextpolicy.Binding(row)
	if b == nil || b.Launcher != launcher || !proto.SameLauncherModel(b.Model, model) {
		return nil
	}
	var policy proto.ContextPolicy
	if b.WindowSource == contextpolicy.Override {
		policy.ContextWindowTokens = b.Policy.ContextWindowTokens
	}
	if b.AutoCompactSource == contextpolicy.Override {
		policy.AutoCompactTokens = b.Policy.AutoCompactTokens
	}
	if contextpolicy.Empty(&policy) {
		return nil
	}
	return &policy
}

func (h rolloverHost) switchLegacyMain(ctx context.Context, req rollover.CutoverRequest, cur proto.Session, pick modelPick, hasPick bool, launcher, model, effort string) (rollover.CutoverResult, error) {
	newSess, err := h.s.startConversationOn(ctx, StartParams{MachineID: req.MachineID, Launcher: launcher, Model: model, Effort: effort, PermissionMode: cur.PermissionMode, Origin: OriginUser, ContextPolicy: rolloverContextPolicy(cur, launcher, model)}, true)
	if err != nil {
		return rollover.CutoverResult{}, err
	}
	now := time.Now().UTC()
	h.s.main.Mu.Lock()
	if cfg := h.s.settings(ctx); cfg.Main != req.PreviousSessionID || cfg.mainRouteMachine() != req.MachineID {
		h.s.main.Mu.Unlock()
		h.s.closeMain(context.WithoutCancel(ctx), newSess.MachineID, newSess)
		return rollover.CutoverResult{}, errors.New("main conversation changed before cutover")
	}
	if hasPick && !proto.IsExternalLauncher(pick.Launcher) {
		h.s.keepStartPick(ctx, &newSess, pick.Launcher, pick.Model, pick.Effort, true)
	}
	if err := h.s.main.SaveSeed(ctx, h.s.store(), newSess.SessionID, req.Seed); err != nil {
		h.s.main.Mu.Unlock()
		h.s.closeMain(context.WithoutCancel(ctx), newSess.MachineID, newSess)
		return rollover.CutoverResult{}, err
	}
	if _, err := h.s.updateSettings(ctx, func(v *Settings) error {
		*v = h.s.effective(ctx, *v)
		v.Main, v.MainMachineID = newSess.SessionID, newSess.MachineID
		v.rememberMain(req.MachineID, req.PreviousSessionID, now)
		return nil
	}); err != nil {
		h.s.main.Mu.Unlock()
		return rollover.CutoverResult{}, err
	}
	h.s.main.Mu.Unlock()
	if _, err := h.s.setArchived(ctx, req.MachineID, req.PreviousSessionID, true, titleByUser); err != nil {
		h.s.logf("assistant: rollover: archive %s: %v", short(req.PreviousSessionID), err)
	}
	h.s.knowledge.Carried(ctx, h.s.sessionKey(newSess.MachineID, newSess.SessionID), req.Rules)
	if req.Snapshot != nil {
		req.Snapshot.FromSegment, req.Snapshot.ToSegment = req.PreviousSessionID, newSess.SessionID
		if st, ok := h.s.store().(history.ReceiptStore); ok {
			if err := st.PutTranscriptReceipt(ctx, newSess.MachineID, newSess.SessionID, req.RolloverID, proto.TranscriptReceipt{Handoff: req.Snapshot}); err != nil {
				h.s.logf("assistant: preserve handoff: %v", err)
			}
		}
	}
	h.s.settingsChanged(ctx)
	h.s.handOverMainTasks(context.WithoutCancel(ctx), req.PreviousSessionID, newSess.SessionID)
	return rollover.CutoverResult{
		MachineID: newSess.MachineID, NewSessionID: newSess.SessionID,
		RehomedRelays:      h.s.rehomeRelayQueue(ctx, req.PreviousSessionID, newSess.SessionID),
		RehomedUndelivered: h.s.rehomeUndelivered(ctx, req.PreviousSessionID, newSess.SessionID),
	}, nil
}

func (h rolloverHost) ReadTailItems(ctx context.Context, machine, sessionID string) ([]proto.Item, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	page, err := h.s.recentItems(ctx, machine, sessionID, 4)
	return page.Items, err
}

func (h rolloverHost) DeliverMessage(ctx context.Context, machine, newSessionID string, msg rollover.PendingMessage) error {
	triedAt := time.Now().UTC()
	err := h.s.call(ctx, machine, DeviceAssistantSend, map[string]any{"session_id": newSessionID, "text": msg.Text, "is_main": true, "once_id": msg.ID}, nil)
	if err == nil {
		return nil
	}
	relay := relayMsg{OnceID: msg.ID, From: cmp.Or(msg.Source, "rollover"), FromTitle: "Persona", Tool: taskEndTool, Text: msg.Text, At: msg.ArrivedAt}
	if !logicalNotTaken(err) {
		relay.TriedAt = triedAt // Reconcile a possible write before the existing relay retries it.
	}
	_, queueErr := h.s.queueRelayDurable(newSessionID, relay)
	return errors.Join(err, queueErr)
}

func (h rolloverHost) RequestBrief(ctx context.Context, target rollover.SessionTarget, id string) error {
	// Older nodes enforce idle admission only for supervision. Their saved
	// requests remain identifiable by the same rollover turn ID.
	kind := proto.SourceSupervision
	machine := h.s.logicalExecutionMachine(ctx, target.MachineID, target.SessionID)
	if nodes, ok := h.s.physicalDevices().(nodeAnnouncer); ok && nodes.NodeAnnounced(machine, nodeproto.RolloverInput) {
		kind = proto.SourceRollover
	}
	prompt := prompts.RenderSessionRolloverRequest(id, h.s.replyLang(ctx, h.s.hello(ctx).Locale))
	return h.s.call(ctx, target.MachineID, DeviceAssistantSend, map[string]any{
		"session_id": target.SessionID, "once_id": id, "text": prompt, "is_main": true, "interject_background": false, holdPushesParam: true,
		"message_source": &proto.MessageSource{Kind: kind, TurnID: id},
	}, nil)
}

func (s *Service) rolloverStopped(ctx context.Context, session, id string) {
	text := i18n.T(s.lang(ctx), "assistant-conversation_segments.rollover_stopped")
	if _, err := s.appendFeedOnce(ctx, "rollover-stopped-"+id, session, feedNotice, "", noticeBody{Text: text}); err != nil {
		s.logf("assistant: rollover: report refusal of %s: %v", id, err)
	}
}

func (h rolloverHost) EmitEvent(ctx context.Context, ev rollover.RolloverEvent) {
	raw, err := json.Marshal(ev)
	if err == nil && h.s.conversationIDAvailable(ctx, ev.Conversation) == nil {
		h.s.hub.Broadcast(ctx, Broadcast{Message: raw})
	}
	if ev.SegmentPending {
		h.s.logical.wake(ev.MachineID, ev.ToSessionID)
	} else {
		h.s.drainRelays(ev.MachineID, []proto.Session{{SessionID: ev.ToSessionID, MachineID: ev.MachineID, Status: proto.StatusIdle, Assistant: true}})
		h.s.wakeUndelivered()
	}
}

// The active successor has no logical input. Prefer a deliverable relay to a wake.
// The switch operation owns the first input even across a Manager replacement.
func (s *Service) resumeMain(ctx context.Context, c *managerstore.LogicalConversation) error {
	if s.drainRelays(c.MachineID, []proto.Session{{SessionID: c.SessionID, MachineID: c.MachineID, Status: proto.StatusIdle, Assistant: true}}) {
		return nil
	}
	if !slices.ContainsFunc(s.mainBoardRows(ctx), func(r turnctx.BoardRow) bool { return r.Actor == assistantwire.TodoNextActorMain }) {
		return nil
	}
	id := "resume-" + c.Switch.OperationID
	return s.call(ctx, c.MachineID, DeviceAssistantSend, map[string]any{
		"session_id": c.SessionID, "once_id": id, "text": prompts.RenderSessionRolloverResume(), "is_main": true, "interject_background": false, holdPushesParam: true,
		"message_source": &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: id},
	}, nil)
}

// legacyContextPending keeps app-authored provenance from being assigned to injected handoff text.
func (s *Service) legacyContextPending(ctx context.Context, session string) (seeded, carried bool, err error) {
	s.main.Mu.Lock()
	defer s.main.Mu.Unlock()
	seed, err := s.main.Seed(ctx, s.store(), session)
	if err != nil {
		return false, false, err
	}
	h, err := s.main.BoundHandoff(ctx, s.store(), session, s.conversationAvailable)
	return seed != "", h.From != "", err
}

func (s *Service) releaseLegacyDelivery(ctx context.Context, key string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.main.ReleaseDelivery(cleanup, s.store(), key); err != nil {
		s.logf("assistant: release legacy handoff delivery: %v", err)
	}
}

func (s *Service) legacyInputReceipt(ctx context.Context, machine, session, client string) bool {
	if client == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, logicalTransportKey{}, nil), relayCheckWait)
	defer cancel()
	if nodes, ok := s.physicalDevices().(nodeAnnouncer); ok && nodes.NodeAnnounced(machine, nodeproto.SessionEchoStatus) {
		raw, err := s.logicalPhysical(ctx, machine, proto.MethodSessionEchoStatus, proto.SessionEchoParams{SessionID: session, ClientMsgID: client})
		var receipt proto.SessionEchoStatus
		return err == nil && json.Unmarshal(raw, &receipt) == nil && receipt.State == proto.EchoSeen
	}
	var page historyPage
	err := s.physicalHistoryCall(ctx, machine, DeviceSessionItems, map[string]any{"session_id": session, "turns": 4, "lazy_images": true}, &page)
	if err != nil {
		return false
	}
	for _, item := range page.Items {
		if item.Role == "user" && item.ClientMsgID == client {
			return true
		}
	}
	return false
}

type legacyInputTransport struct {
	service                           *Service
	machine, session, physicalSession string
	send                              func(map[string]any) (json.RawMessage, error)
	told                              func()
}

func (t legacyInputTransport) Send(params map[string]any) (json.RawMessage, error) {
	out, err := t.send(params)
	if err == nil && t.told != nil && inputDelivered(out) {
		t.told()
	}
	return out, err
}

func (t legacyInputTransport) Confirmed(ctx context.Context, client string) bool {
	return t.service.legacyInputReceipt(ctx, t.service.logicalExecutionMachine(ctx, t.machine, t.session), t.physicalSession, client)
}

func (legacyInputTransport) Refused(err error) bool { return logicalNotTaken(err) }

func (s *Service) sendLegacyInput(ctx context.Context, machine, session, method string, p map[string]any, send func(map[string]any) (json.RawMessage, error)) (json.RawMessage, bool, error) {
	if (method != DeviceAssistantSend && method != DeviceSessionSend) || p["text"] == nil && p["images"] == nil {
		return nil, false, nil
	}
	cfg := s.settings(ctx)
	target := rollover.LegacyInputTarget{Machine: machine, Session: session,
		Manual: method == DeviceSessionSend && cfg.Main == session && cfg.mainRouteMachine() == machine}
	physicalSession, _ := p["session_id"].(string)
	transport := legacyInputTransport{service: s, machine: machine, session: session, physicalSession: physicalSession, send: send}
	// Only the owner's input carries changes. Automatic deliveries keep their own envelopes.
	if target.Manual {
		text, _ := p["text"].(string)
		p["text"], transport.told = s.knowledge.Message(ctx, s.sessionKey(machine, session), text, true, func() (knowledge.Place, bool) {
			return knowledge.Place{}, true
		})
	}
	out, handled, err := s.main.SendInput(ctx, s.store(), target, p, transport, s.location(ctx), s.conversationAvailable, s.logf)
	if !handled && transport.told != nil {
		out, err = transport.Send(p)
		return out, true, err
	}
	return out, handled, err
}
