package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Direction leads supervise the tasks they plan; main supervises its own work (#13362). Explicit transfers
// override that initial assignment (#13344). Ordinary signals and start remedies stay with that supervisor;
// owner-decision escalations go to main. Task leaders' workers keep their leader Agent until it closes.
// Workers cannot hand out Persona tasks and use their runtime's in-session subagents instead.

// planTaskSupervisor resolves ownership before dispatch, including failed starts.
func (s *Service) planTaskSupervisor(ctx context.Context, conversation string, task PlanTask) string {
	for _, id := range []string{task.TodoID, task.ReuseTodo} {
		if t, ok := s.todoNow(id); ok && t.Supervision.Assigned() {
			return t.Supervision.Supervisor
		}
	}
	if task.Parent != "" {
		return conversation
	}
	reqSup := ""
	if task.ReuseTodo == "" {
		reqSup = s.requestSupervisor(ctx, task.PartOf, task)
	}
	_, isReporter := s.reporterOf(ctx, conversation)
	sup, _ := supervision.ResolveNewTaskSupervisor(conversation, s.settings(ctx).Main, reqSup, s.supervisionOwner(ctx, conversation, false), isReporter)
	return sup
}

func (s *Service) supervisionOwner(ctx context.Context, id string, scheduledOnly bool) bool {
	if id == "" || s.isLeaderRef(id) || s.conversationDeleted(ctx, id) {
		return false
	}
	if _, reports := s.reporterOf(ctx, id); reports {
		return false
	}
	machine := s.conversationMachine(ctx, id, "")
	if !s.isMain(ctx, id) && (s.dispatchConversationClass(ctx, machine, id) == dispatchClassScheduled || s.startedByTask(id)) {
		return true
	}
	if scheduledOnly {
		return false
	}
	c, ok := s.session(ctx, machine, id)
	return ok && supervision.IsRuntimeAssistantSession(c)
}

func (s *Service) liveAssistantConversation(ctx context.Context, id string) bool {
	if id == "" || s.isLeaderRef(id) || s.conversationDeleted(ctx, id) {
		return false
	}
	c, ok := s.session(ctx, s.conversationMachine(ctx, id, ""), id)
	return ok && supervision.IsAssistantSession(c)
}

func (s *Service) conversationDeleted(ctx context.Context, id string) bool {
	return id != "" && !s.isLeaderRef(id) && (s.conversationAvailable(ctx, s.conversationMachine(ctx, id, ""), id) != nil || s.conversationIDAvailable(ctx, id) != nil)
}

func (s *Service) conversationDeletedOrGone(ctx context.Context, id string) bool {
	if id == "" || s.isLeaderRef(id) {
		return false
	}
	if s.conversationDeleted(ctx, id) {
		return true
	}
	machine := s.conversationMachine(ctx, id, "")
	if c, ok := s.session(ctx, machine, id); ok {
		return !supervision.IsAssistantSession(c)
	}
	if d, ok := s.device(ctx, machine); !ok || !d.Online || !d.Reachable {
		return false
	}
	list, err := s.sessions(ctx, machine)
	return err == nil && supervision.SessionListMissingAssistant(list, id)
}

func (s *Service) closeoutTarget(ctx context.Context, t Todo) string {
	return supervision.ResolveCloseoutTarget(s.conversationAbove(ctx, t), s.settings(ctx).Main, func(id string) bool { return s.supervisionOwner(ctx, id, true) }, func(id string) bool { return s.conversationDeletedOrGone(ctx, id) })
}

func (s *Service) ownsTodo(ctx context.Context, self string, t Todo, scheduledOnly bool) bool {
	return t.Supervision != nil && supervision.OwnsTodo(self, t.Origin, t.Supervision.Supervisor, t.Supervision.Above) && s.supervisionOwner(ctx, self, scheduledOnly)
}

// effectiveSupervisor resolves current plan/transfer ownership, including needs_user.
func (s *Service) effectiveSupervisor(ctx context.Context, cfg Settings, t Todo) string {
	if t.Supervision == nil || t.Supervision.Supervisor == "" {
		return cfg.Main
	}
	return t.Supervision.Supervisor
}

// requestSupervisor is the reference of the supervisor Agent of the open request id (a piece's part_of) while it has room
// for another worker, else "".
func (s *Service) requestSupervisor(ctx context.Context, id string, task PlanTask) string {
	root, ok := s.todoNow(id)
	lead, has := todoSupervisorAgent(root)
	if !ok || !has || root.DoneAt != nil || !task.AutoSupervisor ||
		s.checkLeaderRoom(ctx, root, lead, 1) != nil {
		return ""
	}
	tiers := s.supervisionTiers(ctx)
	tier := cmp.Or(task.Tier, tiers.WorkerPreset(proto.Session{Launcher: task.Launcher, Model: task.Model, Effort: task.Effort}))
	if !s.leaderAllowsTier(ctx, tiers, tier, lead) {
		return ""
	}
	return leaderRef(lead.MachineID, lead.SessionID)
}

// rehomeSupervisedTodos moves retired or lost conversation assignments to main without
// changing criteria or review history.
func (s *Service) rehomeSupervisedTodos(ctx context.Context) {
	cfg := s.settings(ctx)
	if cfg.Main == "" {
		return
	}
	var legacy autosupervise.LegacySettings
	var branches map[string]json.RawMessage
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, settingsKey, &legacy); err != nil {
			s.logf("load supervision migration settings: %v", err)
			return
		}
		if _, err := st.Setting(ctx, autosupervise.LegacyBranchesKey, &branches); err != nil {
			s.logf("load supervision migration branches: %v", err)
			return
		}
	}

	todos := s.todosOf(ctx, "*")
	web := s.webBase(ctx)
	s.rehomeMainQueuedSignals(ctx, cfg.Main, todos, web)
	rehomed := map[string]map[string]bool{}
	for _, t := range todos {
		if t.Supervision == nil || t.AwaitingMain() {
			continue
		}
		sup := t.Supervision.Supervisor
		_, retiredBranch := branches[sup]
		_, _, worker := parseLeaderRef(sup)
		machine := s.conversationMachine(ctx, sup, "")
		row, listed := s.nodeSession(machine, sup)
		known := !s.conversationDeleted(ctx, sup) && (listed && row.Assistant || s.originNoted(ctx, machine, sup) || s.isTaskConversation(ctx, machine, sup))
		if !autosupervise.Rehome(sup, cfg.Main, legacy.SupervisorID, retiredBranch, worker,
			known && t.Supervision.Assigned() || sup == t.Origin && s.supervisionOwner(ctx, sup, false)) {
			continue
		}
		_, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
			if v.Supervisor != sup || v.SupervisorSource != t.Supervision.SupervisorSource {
				return false
			}
			v.Supervisor, v.SupervisorSource, v.Above = cfg.Main, "plan", ""
			if t.Origin == sup {
				v.Above = cfg.Main
			}
			return true
		})
		if err != nil {
			s.logf("task %s: rehome supervision: %v", t.ID, err)
		}
		if !changed {
			continue
		}
		if rehomed[sup] == nil {
			rehomed[sup] = map[string]bool{}
		}
		rehomed[sup][t.ID] = true
		if t.DoneAt == nil && t.Origin != cfg.Main {
			s.taskCard(ctx, cfg.Main, t.ID, "")
		}
	}
	for sup, ids := range rehomed {
		s.rehomeQueuedSupervision(ctx, sup, cfg.Main, ids, todos, web)
	}
}

// rehomeMainQueuedSignals recovers queue entries left behind when a previous process stopped after the supervisor write.
// Structured signals name their tasks directly; a pre-structured message uses the same text-id fallback as normal rehome.
func (s *Service) rehomeMainQueuedSignals(ctx context.Context, main string, todos []Todo, web string) {
	mainTasks := map[string]bool{}
	for _, t := range todos {
		if t.DoneAt == nil && t.Supervision != nil && (t.Supervision.Supervisor == main || t.AwaitingMain() && s.closeoutTarget(ctx, t) == main) {
			mainTasks[t.ID] = true
		}
	}
	if len(mainTasks) == 0 {
		return
	}
	r := &s.relays
	r.mu.Lock()
	if !s.relayLocked(ctx) {
		r.mu.Unlock()
		return
	}
	byConversation := map[string]map[string]bool{}
	for conversation, queue := range r.st.Queue {
		if conversation == main {
			continue
		}
		for _, msg := range queue {
			if msg.Tool != superviseTool {
				continue
			}
			if signals, structured := decodeDigestSignals(msg.Signals); structured {
				for _, g := range signals {
					if mainTasks[g.Todo] {
						if byConversation[conversation] == nil {
							byConversation[conversation] = map[string]bool{}
						}
						byConversation[conversation][g.Todo] = true
					}
				}
				continue
			}
			for id := range mainTasks {
				if strings.Contains(msg.Text, id) {
					if byConversation[conversation] == nil {
						byConversation[conversation] = map[string]bool{}
					}
					byConversation[conversation][id] = true
				}
			}
		}
	}
	r.mu.Unlock()
	for old, ids := range byConversation {
		s.rehomeQueuedSupervision(ctx, old, main, ids, todos, web)
	}
}

// rehomeQueuedSupervision takes the rehomed tasks' signals out of an old side conversation's durable queue and gathers
// them again under their new supervisor. Queue admission already acknowledged their outbox entries, and their old dedup
// reservation would otherwise acknowledge the replay without delivering it. Other tasks in a mixed digest are regathered
// too, exactly as dropQueuedSupervisionTasks preserves them for /stop (#5732).
// Startup reconciliation also redirects explicitly stamped recipients from an old conversation.
func (s *Service) rehomeQueuedSupervision(ctx context.Context, old, redirect string, ids map[string]bool, known []Todo, web string) {
	b := &s.supervise
	b.dedupMu.Lock()
	defer b.dedupMu.Unlock()
	b.mu.Lock()
	b.init()
	replay := b.RehomeLocked(old, redirect, ids, func(replay supervision.QueueReplay[superviseSignal]) {
		_, _ = s.dropQueuedSupervisionTasksAtomic(old, ids, known, replay)
	})
	b.mu.Unlock()

	if len(replay) > 0 {
		s.forgetSupervision(ctx, replay, web)
		b.mu.Lock()
		s.scheduleDigestLocked(time.Now())
		b.mu.Unlock()
	}
}

func (s *Service) routeInput(ctx context.Context, cfg Settings, g superviseSignal, recheck bool, there func(string) bool) supervision.ConversationRoute {
	t, found := s.todoNow(g.Todo)
	deleted := func(id string) bool { return s.conversationDeletedOrGone(ctx, id) }
	if recheck {
		deleted = func(id string) bool { return s.conversationDeleted(ctx, id) }
	}
	in := supervision.ConversationRoute{
		Kind: g.Kind, SignalTo: g.To, Main: cfg.Main, SupervisorUp: g.SupervisorUp, HasTodo: found, Recheck: recheck,
		PreferAssigned: g.descriptor().DefaultRoutePolicy.PreferAssigned, UseLegacyOrigin: g.descriptor().DefaultRoutePolicy.UseLegacyOrigin,
		OwningLive: func(id string) bool { return s.supervisionOwner(ctx, id, false) }, CloseoutOwner: func(id string) bool { return s.supervisionOwner(ctx, id, true) },
		DeletedOrMissing: deleted, Available: there, IsLeaderRef: s.isLeaderRef,
	}
	if there != nil {
		in.Dispatcher = func() string { return s.dispatcherOf(g.Todo, there) }
	}
	if found {
		in.TodoOrigin, in.ConversationAbove = t.Origin, func() string { return s.conversationAbove(ctx, t) }
		if t.Supervision != nil {
			in.TodoSupervisor, in.TodoSupervisorSource = t.Supervision.Supervisor, t.Supervision.SupervisorSource
			in.MemberOrAgentSupervised = isMemberSupervised(t) || s.agentSupervised(t)
		}
	}
	return in
}

// workerRefusal keeps dispatch in Assistant conversations.
func (s *Service) workerRefusal(ctx context.Context, machine, self string) error {
	if self == "" || s.isMain(ctx, self) {
		return nil
	}
	if s.devs != nil {
		machine = s.devs.Canonical(machine) // as the task's agents are kept
	}
	t, ok := s.taskOf(ctx, machine, self)
	if s.isLeaderSession(machine, self) {
		return errors.New("Main dispatches the workers. Use your supervisor tools to monitor and review them")
	}
	if !ok {
		return nil
	}
	return fmt.Errorf("you are the agent of task %s (%s): an agent handed out as a task does not hand out Persona tasks "+
		"(task_plan). Do the work here, with your own in-session subagents if it splits; if it needs another "+
		"task, say so to your supervisor (report_to_supervisor)", t.ID, t.Title)
}

// ---- a cancelled task's agents ----

func (s *Service) stopTaskAgents(ctx context.Context, t Todo) {
	var agents []supervision.LeaderTarget
	for _, a := range t.Agents {
		if a.Active() && a.SessionID != "" {
			agents = append(agents, supervision.LeaderTarget{Machine: a.MachineID, Session: a.SessionID})
		}
	}
	s.supervisionFlow.StopCancelledWorkers(ctx, t.ID, agents)
}

func (s *Service) stopCancelledAgent(ctx context.Context, id, machine, session string) {
	s.supervisionFlow.StopCancelledWorker(ctx, id, machine, session)
}

type supervisionCancellation struct{ s *Service }

func (h supervisionCancellation) ActiveTask(machine, session string) (string, bool) {
	task := h.s.activeTodoOf(machine, session)
	return task, task != ""
}

func (h supervisionCancellation) Target(ctx context.Context, machine, session string) (supervision.CancellationTarget, error) {
	c, err := h.s.agentArchiveTarget(ctx, machine, session)
	return supervision.CancellationTarget{Session: c, CloseBusy: agentCloseBusy(c), ArchiveBusy: agentArchiveBusy(c)}, err
}

func (h supervisionCancellation) CloseIdle(ctx context.Context, row proto.Session) (bool, error) {
	if !h.s.closeEndedTerminals(ctx) {
		return false, nil
	}
	return h.s.closeEndedTerminal(ctx, row.MachineID, row.SessionID, proto.StopUser)
}

func (h supervisionCancellation) Stop(ctx context.Context, machine, session string) error {
	call, cancel := context.WithTimeout(ctx, agentArchiveCloseTimeout)
	defer cancel()
	if pending, ok := h.s.physicalDevices().(agentguard.PendingSends); ok {
		if _, err := pending.CancelPendingAgentSends(call, machine, session); err != nil {
			return err
		}
	}
	params := map[string]any{"session_id": session}
	err := h.s.call(call, machine, deviceSessionStop, params, nil)
	if re := (*rpc.Error)(nil); errors.As(err, &re) && re.Code == "no_terminal" {
		return h.s.call(call, machine, "session.close", params, nil)
	}
	return err
}

func (h supervisionCancellation) EndCards(task, machine, session string) {
	if todo, ok := h.s.todoNow(task); ok && todo.DoneAt != nil {
		h.s.endSessionCardsThrough(machine, session, *todo.DoneAt)
	}
}

// closedWorkerInteraction recognizes a request made during a worker's closed assignment.
func (s *Service) closedWorkerInteraction(ix proto.Interaction) bool {
	if ix.CreatedAt.IsZero() || ix.SessionID == "" {
		return false
	}
	machine := s.canonical(ix.MachineID)
	read := s.todos.Read()
	defer read.Close()
	if id, open := read.FindActiveOwner([2]string{machine, ix.SessionID}); open {
		if todo := read.Item(id); todo != nil {
			for _, worker := range todo.Agents {
				if worker.Active() && worker.MachineID == machine && worker.SessionID == ix.SessionID && !worker.LinkedAt.After(ix.CreatedAt) {
					return false
				}
			}
		}
	}
	for _, todo := range read.Entries() {
		if todo.DoneAt == nil || ix.CreatedAt.After(*todo.DoneAt) {
			continue
		}
		for _, worker := range todo.Agents {
			if worker.MachineID == machine && worker.SessionID == ix.SessionID && !worker.LinkedAt.After(ix.CreatedAt) {
				return true
			}
		}
	}
	return false
}

func (h supervisionCancellation) Archive(ctx context.Context, task string, row proto.Session) error {
	s := h.s
	changedAt, err := s.noteAgentArchiveAt(ctx, row, true, time.Time{})
	if err != nil {
		return err
	}
	row.ArchiveChangedAt = archiveChangedAt(changedAt)
	publishMark, err := s.noteAgentArchiveClosed(ctx, row, time.Now().UTC(), false)
	if err != nil {
		s.logf("task %s cancelled: archive agent %s/%s: %v", task, row.MachineID, short(row.SessionID), err)
		s.publishList(row.MachineID)
	} else if publishMark != 0 {
		s.publishListAtArchiveMark(row.MachineID, publishMark)
	}
	return nil
}

// endSessionCards ends the cards machine/session still waits on (cancelled in the history), as when its node goes away.
func (s *Service) endSessionCards(machine, session string) bool {
	return s.endSessionCardsThrough(machine, session, time.Time{})
}

func (s *Service) endSessionCardsThrough(machine, session string, through time.Time) bool {
	type endingCard struct {
		id       string
		resolved chan struct{}
		dismiss  func(context.Context, proto.Resolution) error
	}
	s.fleet.mu.Lock()
	var ids []string
	var cards []endingCard
	for id, p := range s.fleet.interactions {
		if p.ix.SessionID == session && s.sameMachine(p.ix.MachineID, machine) &&
			(through.IsZero() || !p.ix.CreatedAt.After(through)) && (p.prepared != nil || !p.claimed) {
			card := endingCard{id: id}
			if p.prepared == nil {
				p.claimed = true
				if p.done != nil {
					p.resolution = &proto.Resolution{Dismiss: true}
					if p.resolved == nil {
						p.resolved = make(chan struct{})
					}
					card.resolved = p.resolved
				}
				if p.codex && p.ix.Kind == proto.IxQuestion {
					card.dismiss = p.local
				}
			}
			ids = append(ids, id)
			cards = append(cards, card)
		}
	}
	s.fleet.mu.Unlock()
	for _, card := range cards {
		if s.endPreparedByID(card.id, "cancelled", "The conversation that owned this approval ended; nothing changed.") {
			continue
		}
		if card.dismiss != nil {
			if err := card.dismiss(context.Background(), proto.Resolution{Dismiss: true}); err != nil {
				s.logf("dismiss closed session question %s: %v", card.id, err)
			}
		}
		s.recordEnd(card.id, "cancelled", nil)
		s.finishInteraction(card.id)
		if card.resolved != nil {
			close(card.resolved)
		}
	}
	return len(ids) > 0
}

// ---- the supervisor Agent the hub attaches ----

// wantsSupervisor reports whether t asked for a supervisor Agent; every other task is its conversation's to supervise.
func wantsSupervisor(t Todo) bool { return t.Supervision != nil && t.Supervision.AutoSupervisor }

// canAutoSupervise is the task-side eligibility before a signal needs judgment.
func (s *Service) canAutoSupervise(t Todo) bool {
	if !t.InPlay() || !wantsSupervisor(t) ||
		t.Supervision.SupervisorSource == autosupervise.Explicit || s.agentSupervised(t) || t.Supervision.Parking() != nil {
		return false // parked: Main waits on it, and its signals stay Main's
	}
	if _, leads := todoSupervisorAgent(t); leads {
		return false // the request already has a supervisor
	}
	_, hasWorker := workerAgent(t)
	return hasWorker
}

// superviseAuto starts or finds the task's Supervisor Agent before ordinary conversation delivery.
func (s *Service) superviseAuto(ctx context.Context, here Settings, g superviseSignal) bool {
	t, ok := s.todoNow(g.Todo)
	if !ok || !s.autoJudgment(g) || !s.canAutoSupervise(t) {
		return false
	}
	from := s.effectiveSupervisor(ctx, here, t)
	root := s.requestOf(ctx, t, from)
	above := s.autoSupervisorAbove(ctx, root, from)
	open := 0
	if _, has := todoSupervisorAgent(root); has {
		open = len(s.openLeaderWorkers(root))
	}
	if take, _ := s.adoptable(ctx, root, from, t.ID, open); !slices.ContainsFunc(take, func(x Todo) bool { return x.ID == t.ID }) {
		return false // nothing of it to adopt now (or the supervisor's bound is reached): the main conversation, no cooldown
	}
	gate := s.autoGate()
	switch gate.Begin(root.ID) {
	case autosupervise.Fallback:
		return false
	case autosupervise.Wait:
		return true
	}
	s.taskStarting.Add(1)
	go func() {
		defer s.taskStarting.Add(-1)
		err := s.attachSupervisorFrom(root.ID, t.ID, from, above)
		wait, why := autosupervise.Cooling(err, err != nil && strings.Contains(err.Error(), errStartingAgain))
		gate.Wait(root.ID, wait)
		if err != nil {
			s.logf("supervise: request %s: no supervisor Agent for %s (its signals go to the main conversation, no new try for %s): %s: %v", root.ID, t.ID, wait, why, err)
		}
		s.supervise.mu.Lock()
		s.scheduleDigestLocked(time.Now())
		s.supervise.mu.Unlock()
	}()
	return true
}

func (s *Service) supervisionTiers(ctx context.Context) supervision.Tiers {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	p, _, _ := s.activeModelProfile(ctx)
	if p == nil {
		return nil
	}
	return p.Tiers
}

func (s *Service) todoWorkerTier(ctx context.Context) func(supervision.Tiers, Todo) string {
	history := s.planHistoryOnce()
	return func(tiers supervision.Tiers, todo Todo) string {
		if len(tiers) == 0 {
			return ""
		}
		if plan, i, err := s.currentPlanAssignmentIn(ctx, todo, history); err == nil && plan.Tasks[i].Role != roleLeader && plan.Tasks[i].Tier != "" {
			return plan.Tasks[i].Tier
		}
		if worker, ok := workerAgent(todo); ok {
			row, _ := s.session(ctx, worker.MachineID, worker.SessionID)
			return tiers.WorkerPreset(row)
		}
		return ""
	}
}

func (s *Service) leaderAllowsTier(ctx context.Context, tiers supervision.Tiers, workerTier string, lead TodoAgent) bool {
	if len(tiers) == 0 {
		return true
	}
	row, _ := s.session(ctx, lead.MachineID, lead.SessionID)
	return tiers.AllowsLeader(workerTier, row)
}

// requestOf finds the nearest request that can supervise the worker on its assigned resource.
func (s *Service) requestOf(ctx context.Context, t Todo, from string) Todo {
	if t.PartOf == "" {
		return t
	}
	tiers, workerTier := s.supervisionTiers(ctx), s.todoWorkerTier(ctx)
	tier := workerTier(tiers, t)
	seen := map[string]bool{t.ID: true}
	for t.PartOf != "" && !seen[t.PartOf] {
		parent, ok := s.todoNow(t.PartOf)
		if !ok || parent.DoneAt != nil || parent.Cancelled() ||
			parent.Supervision != nil && !parent.Supervision.AutoSupervisor ||
			parent.Origin != t.Origin && (parent.Supervision == nil || parent.Supervision.Supervisor != from) {
			break
		}
		if lead, has := todoSupervisorAgent(parent); has {
			if !s.leaderAllowsTier(ctx, tiers, tier, lead) {
				break
			}
		} else if parentTier := workerTier(tiers, parent); (parentTier != "" || len(todoWorkingMembers(parent)) != 0) &&
			supervision.SupervisorPreset(tiers, tier) != supervision.SupervisorPreset(tiers, parentTier) {
			break
		}
		t = parent
		seen[t.ID] = true
	}
	return t
}

func (s *Service) autoSupervisorAbove(ctx context.Context, root Todo, from string) string {
	cfg := s.settings(ctx)
	var above string
	if root.Supervision != nil {
		above = root.Supervision.Above
	}
	return autosupervise.Above(above, root.Origin, from, cfg.Main, func(id string) bool {
		return s.isLeaderRef(id)
	})
}

// autoGate is the book of the supervisors the hub attaches by itself.
func (s *Service) autoGate() *autosupervise.Gate {
	b := &s.supervise
	b.autoOnce.Do(func() {
		b.auto = autosupervise.New(autosupervise.ClockFunc(func() time.Time {
			if b.autoNow != nil {
				return b.autoNow()
			}
			return time.Now()
		}))
	})
	return b.auto
}

func (s *Service) attachSupervisorFrom(rootID, triggerID, from, above string) error {
	ctx := context.Background()
	root, ok := s.todoNow(rootID)
	if !ok || root.DoneAt != nil {
		return nil // closed meanwhile: nothing to supervise
	}
	lead, has := todoSupervisorAgent(root)
	var err error
	var binding *assistantwire.SessionBinding
	if !has {
		lead, binding, err = s.startSupervisorAgent(ctx, root, from, triggerID)
	} else if _, listed := s.session(ctx, lead.MachineID, lead.SessionID); !listed {
		err = fmt.Errorf("its supervisor Agent %s is not listed", lead.SessionID)
	}
	if err != nil {
		return err
	}
	s.adoptUnder(ctx, root, lead, from, above, triggerID)
	if t, ok := s.todoNow(triggerID); ok && t.DoneAt == nil && (t.Supervision == nil || t.Supervision.Supervisor != leaderRef(lead.MachineID, lead.SessionID)) {
		if !has && !s.supervises(leaderRef(lead.MachineID, lead.SessionID)) { // started for nothing: no row, no Agent stays behind
			_ = s.releaseStoppedAgents(ctx, root.ID, []TodoAgent{lead})
			go func() {
				sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentArchiveCloseTimeout)
				defer cancel()
				_ = s.sessionDriver(lead.MachineID).Stop(sctx, lead.SessionID)
			}()
		}
		if len(s.openLeaderWorkers(root)) >= leaderWorkersMost {
			return autosupervise.ErrBound
		}
		return autosupervise.ErrNothing
	}
	s.deliverTaskFirstInput(ctx, root.ID, lead.MachineID, lead.SessionID, binding)
	return nil
}

// supervisorGone gives the to-dos supervisor Agent ref supervised for the hub back to the conversation above them: ledger
// supervisor that conversation, source and Above cleared (removed: source explicit, so the hub starts no new supervisor by
// itself; else the request may get one after the cooldown), their queued signals gathered again, one notice to each. It
// answers whether anything went back.
func (s *Service) supervisorGone(ctx context.Context, ref string, removed bool) bool {
	machine, sid, ok := parseLeaderRef(ref)
	if !ok {
		return false
	}
	archivedClose := s.archiveCloseRequested(machine, sid)
	removed = removed || archivedClose
	s.endSessionCards(machine, sid)
	mine := slices.DeleteFunc(s.todosOf(ctx, "*"), func(t Todo) bool {
		return t.DoneAt != nil || t.Cancelled() || t.AwaitingMain() || t.Supervision == nil || t.Supervision.Supervisor != ref || t.Supervision.SupervisorSource != autosupervise.Auto
	})
	gate := s.autoGate()
	if root := s.supervisorRootOf(ref); len(mine) > 0 && !removed && root != "" {
		gate.Fail(root) // before the ledgers move: no signal starts a new supervisor in between
	}
	moved, first := map[string]map[string]bool{}, map[string]string{}
	for _, t := range mine {
		back := s.conversationAbove(ctx, t)
		if _, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
			if v.Supervisor != ref {
				return false
			}
			v.Supervisor, v.SupervisorSource = autosupervise.Back(back, removed)
			v.Above = ""
			return true
		}); err != nil || !changed {
			continue
		}
		if moved[back] == nil {
			moved[back], first[back] = map[string]bool{}, t.ID
		}
		moved[back][t.ID] = true
	}
	if len(moved) > 0 {
		// Its row goes too: a to-do that holds a supervisor Agent's row would send its signals to it as to its own root.
		_ = s.releaseStoppedAgents(ctx, s.supervisorRootOf(ref), slices.DeleteFunc(s.supervisorRows(ref), func(a TodoAgent) bool { return !a.Active() }))
		gate.Gone(ref)
		s.logf("supervise: supervisor Agent %s is gone (removed %v): its to-dos went back to the conversation above", short(sid), removed)
		go func() { // a digest may hold the locks the regathering takes
			for back, ids := range moved {
				s.rehomeQueuedSupervision(context.WithoutCancel(ctx), back, "", ids, s.todosOf(ctx, "*"), s.webBase(ctx))
				if !archivedClose {
					s.signal(superviseSignal{Todo: first[back], Kind: sigWorkerFault, To: back, FaultKind: "session_gone", SupervisorUp: true, Key: "supervisor-gone@" + ref, At: time.Now(), Unreachable: true,
						Detail: autosupervise.GoneNotice(sid, len(ids), removed)})
				}
			}
		}()
	}
	return len(moved) > 0
}

// supervisorRootOf is the to-do that holds supervisor Agent ref's row (active or not).
func (s *Service) supervisorRootOf(ref string) string {
	machine, sid, _ := parseLeaderRef(ref)
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
			return a.Source == sourceLeader && a.SessionID == sid && s.canonical(a.MachineID) == s.canonical(machine)
		}) {
			return t.ID
		}
	}
	return ""
}

// reclaimRemovedSupervisors returns the to-dos of a supervisor Agent the owner removed (its row dismissed, archived or
// released on a request still open) to the conversation above.
func (s *Service) reclaimRemovedSupervisors(ctx context.Context) {
	refs := map[string]bool{}
	for _, t := range s.todosOf(ctx, "*") {
		if t.DoneAt != nil || t.Supervision == nil || t.Supervision.SupervisorSource != autosupervise.Auto || isMemberSupervised(t) || !s.agentSupervised(t) {
			continue
		}
		ref := t.Supervision.Supervisor
		if root, ok := s.todoNow(s.supervisorRootOf(ref)); ok && root.DoneAt == nil && !slices.ContainsFunc(s.supervisorRows(ref), func(a TodoAgent) bool { return a.Active() }) {
			refs[ref] = true
		}
	}
	for ref := range refs {
		s.supervisorGone(ctx, ref, true)
	}
}

// supervisorRows are the rows of supervisor Agent ref on any to-do.
func (s *Service) supervisorRows(ref string) []TodoAgent {
	machine, sid, _ := parseLeaderRef(ref)
	todoRead := s.todos.Read()
	defer todoRead.Close()
	var out []TodoAgent
	for _, t := range todoRead.Entries() {
		for _, a := range t.Agents {
			if a.Source == sourceLeader && a.SessionID == sid && s.canonical(a.MachineID) == s.canonical(machine) {
				out = append(out, a)
			}
		}
	}
	return out
}

// adoptable are the to-dos the supervisor Agent of request root takes over from conversation above: root itself when
// above supervises it and Agents of its own work on it, and each open dispatched piece above supervises, trigger first,
// as many as fit under the supervisor's bound given open workers; left are the pieces that do not.
func (s *Service) adoptable(ctx context.Context, root Todo, above, trigger string, open int) (take, left []Todo) {
	mine := func(t Todo) bool {
		return t.DoneAt == nil && !t.Cancelled() && wantsSupervisor(t) &&
			(t.Supervision.Supervisor == above || t.Supervision.Supervisor == "") && t.Supervision.SupervisorSource != autosupervise.Explicit &&
			t.Supervision.Parking() == nil // what above parked stays with it
	}
	todoRead := s.todos.Read()
	var pieces []Todo
	for _, t := range todoRead.Entries() {
		if t.PartOf != "" && t.ID != root.ID && mine(*t) {
			pieces = append(pieces, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	triggerTodo, _ := s.todoNow(trigger)
	tiers, workerTier := s.supervisionTiers(ctx), s.todoWorkerTier(ctx)
	preset := supervision.SupervisorPreset(tiers, workerTier(tiers, triggerTodo))
	if mine(root) && len(todoWorkingMembers(root)) != 0 && supervision.SupervisorPreset(tiers, workerTier(tiers, root)) == preset {
		take = append(take, root)
	}
	pieces = slices.DeleteFunc(pieces, func(t Todo) bool {
		return supervision.SupervisorPreset(tiers, workerTier(tiers, t)) != preset || s.requestOf(ctx, t, above).ID != root.ID
	})
	slices.SortFunc(pieces, func(a, b Todo) int {
		if a.ID == trigger && b.ID != trigger {
			return -1
		}
		if b.ID == trigger && a.ID != trigger {
			return 1
		}
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	fit, left := autosupervise.Fit(open, pieces, leaderWorkersMost)
	return append(take, fit...), left
}

// adoptUnder moves the ledger supervisor of what adoptable names to supervisor Agent lead (SupervisorSource auto, Above
// the conversation it came from) and has what waited in that conversation's queue gathered again. Agent rows stay as
// they are. What does not fit under the supervisor's bound stays with above.
func (s *Service) adoptUnder(ctx context.Context, root Todo, lead TodoAgent, from, above, trigger string) {
	ref := leaderRef(lead.MachineID, lead.SessionID)
	take, left := s.adoptable(ctx, root, from, trigger, len(s.openLeaderWorkers(root)))
	moved := map[string]bool{}
	for _, t := range take {
		if s.giveToSupervisor(ctx, t.ID, ref, from, s.autoSupervisorAbove(ctx, t, above)) {
			moved[t.ID] = true
		}
	}
	if len(left) > 0 {
		s.logf("supervise: supervisor Agent %s of %s has room for no more workers: %d piece(s) stay with %s", short(lead.SessionID), root.ID, len(left), short(above))
	}
	if len(moved) > 0 {
		s.logf("supervise: supervisor Agent %s of %s took over %d to-do(s)", short(lead.SessionID), root.ID, len(moved))
		s.rehomeQueuedSupervision(ctx, from, "", moved, s.todosOf(ctx, "*"), s.webBase(ctx))
	}
}

// giveToSupervisor makes supervisor Agent ref the ledger supervisor of to-do id, which above supervised or ref already
// does, and records above as the conversation above it. False when the ledger names another supervisor.
func (s *Service) giveToSupervisor(ctx context.Context, id, ref, from, above string) bool {
	_, changed, err := s.updateSupervision(ctx, id, func(v *Supervision) bool {
		if v.Supervisor != ref && v.Supervisor != from && v.Supervisor != "" || v.SupervisorSource == autosupervise.Explicit || !v.AutoSupervisor {
			return false
		}
		v.Supervisor, v.SupervisorSource, v.Above = ref, autosupervise.Auto, above
		return true
	})
	if err != nil {
		s.logf("task %s: supervisor Agent: %v", id, err)
	} else if changed {
		s.moveWorkerQuestions(id, ref, above, s.settings(ctx).Main)
	}
	return err == nil && changed
}

// leaveSupervisorAgent: adopted piece t moved to another request; it goes back to the conversation above.
func (s *Service) leaveSupervisorAgent(ctx context.Context, t Todo) {
	if !s.adoptedPiece(t) || isMemberSupervised(t) {
		return
	}
	back, source := autosupervise.Back(s.conversationAbove(ctx, t), false)
	_, _, _ = s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		if v.Supervisor != t.Supervision.Supervisor {
			return false
		}
		v.Supervisor, v.SupervisorSource, v.Above = back, source, ""
		return true
	})
}

// startSupervisorAgent starts the supervisor Agent of request root with the leader defaults (leaderDefaults), linked
// to it as a task leader's Agent is. It goes around takeTodoForTask: the Agents already working on root are not stopped,
// released or briefed again, no to-do or plan card is made, and the owner is asked nothing. The to-do's one start on its
// way (claimTaskStart) keeps a second supervisor from starting beside it.
func (s *Service) startSupervisorAgent(ctx context.Context, root Todo, from, trigger string) (TodoAgent, *assistantwire.SessionBinding, error) {
	take, _ := s.adoptable(ctx, root, from, trigger, 0)
	if len(take) == 0 {
		return TodoAgent{}, nil, autosupervise.ErrNothing // decided before the start: nothing to adopt, nothing is started
	}
	st, claimed := s.claimTaskStart(root.ID)
	if !claimed {
		return TodoAgent{}, nil, errors.New(errStartingAgain)
	}
	defer s.endTaskStart(root.ID, st, proto.Session{})
	note := prompts.TaskSupervisorAttached{}
	for _, t := range take {
		e := prompts.SupervisedTodo{ID: t.ID, Title: t.Title, Criteria: t.Supervision.DoneWhen}
		if a, ok := workerAgent(t); ok {
			e.Machine = a.MachineID
			if d, ok := s.device(ctx, a.MachineID); ok {
				e.Machine = d.Name
			}
		}
		note.Todos = append(note.Todos, e)
	}
	t := PlanTask{Title: root.Title, Role: roleLeader, TodoID: root.ID, supervising: true, Prompt: prompts.RenderTaskSupervisorAttached(note)}
	s.leaderDefaults(ctx, &t, take)
	if !s.placeTask(ctx, &t) {
		return TodoAgent{}, nil, fmt.Errorf("no computer to start it on (%q)", t.Machine)
	}
	sctx, cancel := context.WithTimeout(ctx, taskStartTimeout)
	defer cancel()
	mid, sid, err := s.startTaskAgent(sctx, &t, false)
	if t.admissionRelease != nil {
		defer func() { t.admissionRelease() }()
	}
	if err != nil {
		return TodoAgent{}, nil, err
	}
	lctx, lcancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer lcancel()
	if err := s.linkPlanAgent(lctx, t, mid, sid, false); err != nil {
		go s.stopCancelledAgent(context.WithoutCancel(ctx), root.ID, mid, sid) // started, but the request closed meanwhile
		return TodoAgent{}, nil, fmt.Errorf("link its supervisor Agent: %w", err)
	}
	cur, _ := s.todoNow(root.ID)
	lead, ok := todoSupervisorAgent(cur)
	if !ok {
		return TodoAgent{}, nil, errors.New("its supervisor Agent was not linked")
	}
	return lead, t.preparedSession, nil
}

// memberView is open to-do id as attach, detach and move see it for caller (a conversation or a supervisor Agent's ref).
func (s *Service) memberView(caller, id string) (Todo, membership.View, error) {
	t, ok := s.todoNow(strings.TrimSpace(id))
	if !ok {
		return Todo{}, membership.View{}, fmt.Errorf("no to-do %q; nothing was changed", id)
	}
	if _, has := todoSupervisorAgent(t); has && !isMemberSupervised(t) {
		return t, membership.View{}, fmt.Errorf("to-do %s tracks work in its pieces: change membership on the piece the Agent works on", t.ID)
	}
	return t, membership.View{ID: t.ID, Open: t.DoneAt == nil && !t.Cancelled(), Supervised: t.Supervision != nil && t.Supervision.Supervisor == caller,
		Members: todoMembers(t)}, nil
}

// setAssignment writes what the Agent machine/session of to-do id answers for (nil: the whole to-do).
func (s *Service) setAssignment(ctx context.Context, id, machine, session string, a *membership.Assignment) error {
	finishTodoWrite := s.todos.BeginWrite()
	err := s.putAssignment(ctx, id, machine, session, a, time.Now().UTC())
	finishTodoWrite()
	if err != nil {
		return err
	}
	s.todosChanged(ctx)
	if t, ok := s.todoNow(id); ok && a != nil {
		s.settleMemberSignals(ctx, t)
	}
	return nil
}

// putAssignment is the write of setAssignment, for a caller that serialises it (todos.writing, or the ledger's write).
func (s *Service) putAssignment(ctx context.Context, id, machine, session string, a *membership.Assignment, now time.Time) error {
	if st, ok := s.todoDB().(interface {
		SetTodoAgentAssignment(ctx context.Context, todoID, machineID, sessionID string, assignment json.RawMessage, at time.Time) error
	}); ok {
		if err := st.SetTodoAgentAssignment(ctx, id, machine, session, a.Encode(), now); err != nil {
			return err
		}
	}
	todoEdit := s.todos.Edit()
	if t := todoEdit.Item(id); t != nil {
		for i := range t.Agents {
			if x := &t.Agents[i]; x.MachineID == machine && x.SessionID == session && x.ReleasedAt == nil {
				x.Assignment, t.UpdatedAt = a.Clone(), now
			}
		}
	}
	todoEdit.Close()
	return nil
}

// memberBrief is what a member is told first: the to-do's goal, its part and the criteria it answers for by number.
func (s *Service) memberBrief(t Todo, a membership.Assignment) string {
	m := prompts.TaskMember{ID: t.ID, Title: t.Title, Goal: t.Title, Part: a.Title, Expect: a.ExpectMinutes}
	if b, ok := s.briefOfTodo(t.ID); ok && b.Goal != "" {
		m.Goal = b.Goal
	}
	var all []string
	if t.Supervision != nil {
		all = t.Supervision.DoneWhen
	}
	for _, n := range a.Numbers(all) {
		m.Criteria = append(m.Criteria, prompts.MemberCriterion{Number: n, Text: all[n-1]})
	}
	return prompts.RenderTaskMember(m)
}

func onlyMember(t Todo, session string) Todo {
	if session != "" {
		t.Agents = slices.DeleteFunc(slices.Clone(t.Agents), func(a TodoAgent) bool { return a.SessionID != session })
	}
	return t
}

// memberFor is the session a message about t is for: the one named, else its only member; several and none named is refused with the list.
func (s *Service) memberFor(t Todo, named string) (string, error) {
	m, found, refusal := membership.Pick(todoMembers(t), named, func(m membership.Member) string { return memberTitle(t, m.Session) })
	if refusal != "" {
		return "", fmt.Errorf("to-do %s: %s", t.ID, refusal)
	}
	if !found {
		return "", nil
	}
	return m.Session, nil
}

type memberKey struct{}

// withMember names the member of a to-do the words of ctx's call are for.
func withMember(ctx context.Context, session string) context.Context {
	return context.WithValue(ctx, memberKey{}, strings.TrimSpace(session))
}

// forMember narrows t to the member its words are for: the one ctx names, else the only one. ok false, with the refusal
// that lists them, when t has several and none is named: nothing may go to a guess.
func (s *Service) forMember(ctx context.Context, t Todo) (Todo, error) {
	if len(todoWorkingMembers(t)) < 2 {
		return t, nil
	}
	named, _ := ctx.Value(memberKey{}).(string)
	m, found, _ := membership.Pick(todoMembers(t), named, func(m membership.Member) string { return memberTitle(t, m.Session) })
	if !found {
		return t, fmt.Errorf("to-do %s: %s", t.ID, membership.Hint(todoMembers(t), func(m membership.Member) string { return memberTitle(t, m.Session) }))
	}
	return onlyMember(t, m.Session), nil
}

func (s *Service) sendToMember(ctx context.Context, t Todo, session, text string) (string, error) {
	return s.sendToTask(ctx, onlyMember(t, session), text)
}

func (s *Service) reworkMember(ctx context.Context, t Todo, session string) {
	for _, a := range t.Agents {
		if a.SessionID == session && a.Active() && a.Assignment != nil {
			next := a.Assignment.Restarted(time.Now().UTC()) // its estimate counts from the rework
			next.State, next.Round = membership.StateWorking, next.Round+1
			if err := s.setAssignment(ctx, t.ID, a.MachineID, a.SessionID, next); err != nil {
				s.logf("task %s: member %s: %v", t.ID, short(session), err)
			}
		}
	}
}

// memberJoin attaches agent c as a member of to-do id that caller supervises; it returns the to-do and the member's first message.
func (s *Service) memberJoin(ctx context.Context, caller, id string, am Device, c proto.Session, title string, doneWhen []string, expect int) (Todo, string, error) {
	t, view, err := s.memberView(caller, id)
	if err != nil {
		return Todo{}, "", err
	}
	if cur, on := s.openTodoOfAgent(am.ID, c.SessionID); on && cur.ID != t.ID {
		return Todo{}, "", fmt.Errorf("%s works for to-do %s (%q) already; nothing was changed", agentLabel(c), cur.ID, cur.Title)
	}
	if err := membership.CheckAttach(am.ID, c.SessionID, view); err != nil {
		return Todo{}, "", err
	}
	var criteria []string
	if t.Supervision != nil {
		criteria = t.Supervision.DoneWhen
	}
	part := cutRunes(oneLine(cmp.Or(strings.TrimSpace(title), strings.TrimSpace(c.Title), agentLabel(c))), 60)
	a, err := membership.NewAssignment(part, doneWhen, expect, criteria)
	if err != nil {
		return Todo{}, "", fmt.Errorf("%w; nothing was changed", err)
	}
	a.Since = time.Now().UTC()
	if err := s.linkTodoAgentWithSource(ctx, t.ID, am.ID, c.SessionID, a.Title, c.Cwd, c.Agent, "", "manual", ""); err != nil {
		return Todo{}, "", fmt.Errorf("link the agent: %w", err)
	}
	if err := s.setAssignment(ctx, t.ID, am.ID, c.SessionID, &a); err != nil {
		if err := s.undoJoin(ctx, t.ID, TodoAgent{MachineID: am.ID, SessionID: c.SessionID}, t.StartError); err != nil {
			s.logf("task %s: member %s: undo: %v", t.ID, short(c.SessionID), err)
		}
		return Todo{}, "", fmt.Errorf("record its part: %w; nothing was changed", err)
	}
	cur, _ := s.todoNow(t.ID)
	return cur, s.memberBrief(cur, a), nil
}

// undoJoin takes Agent a, whose joining did not go through, off to-do id again. startError is the failed start its joining
// ended, "" for none: with nobody else on the to-do, that is how it stands again.
func (s *Service) undoJoin(ctx context.Context, id string, a TodoAgent, startError string) error {
	err := s.releaseStoppedAgents(ctx, id, []TodoAgent{a})
	if startError != "" {
		_, ferr := s.failTodoIf(ctx, id, startError, func(t Todo) bool { return !todoHasActiveAgent(t) })
		err = errors.Join(err, ferr)
	}
	return err
}

// attachMember is agent_send's task.todo_id on a to-do with no supervisor Agent: the Agent joins as a member, the brief goes with the text.
func (s *Service) attachMember(ctx context.Context, self string, am Device, c proto.Session, task sendTask) (*handedTask, error) {
	return s.attachMemberAs(ctx, self, self, am, c, task)
}

// attachMemberAs is attachMember for a to-do that supervisor supervises: self, or the supervisor Agent that supervises
// the to-do's members (attachWorker); its ledger and its one supervisor stay as they are.
func (s *Service) attachMemberAs(ctx context.Context, self, supervisor string, am Device, c proto.Session, task sendTask) (*handedTask, error) {
	if t, busy := s.openTodoOfAgent(am.ID, c.SessionID); busy {
		return nil, fmt.Errorf("%s works for task %s (%q) already: only an Agent on no open task joins a to-do; nothing was sent", agentLabel(c), t.ID, t.Title)
	}
	before, _ := s.todoNow(strings.TrimSpace(task.TodoID))
	t, brief, err := s.memberJoin(ctx, supervisor, task.TodoID, am, c, task.Title, task.DoneWhen, 0)
	if err != nil {
		return nil, fmt.Errorf("%w; nothing was sent", err)
	}
	return &handedTask{todo: t, self: self, supervisor: supervisor, brief: brief, member: true, startError: before.StartError,
		run: SessionRef{MachineID: am.ID, SessionID: c.SessionID}}, nil
}

// settleMemberSignals brings the waiting session-bound signals of t in line with its members, in memory and in the
// durable outbox: those of an Agent that left are dropped, the others get the ids a to-do with this many members uses.
func (s *Service) settleMemberSignals(ctx context.Context, t Todo) {
	s.restoreSupervisePending(ctx)
	several, rows := len(todoWorkingMembers(t)) > 1, todoMembers(t)
	stale := func(g superviseSignal) bool {
		return g.Todo == t.ID && g.Session != "" && membership.SessionBound(g.Kind) && (g.Members != several || membership.Left(rows, g.Session))
	}
	settle := func(pending map[string]superviseSignal) {
		var moved []superviseSignal
		for id, g := range pending {
			if stale(g) {
				delete(pending, id)
				if !membership.Left(rows, g.Session) {
					g.Members = several
					moved = append(moved, g)
				}
			}
		}
		for _, g := range moved {
			if _, fresh := pending[g.id()]; !fresh {
				pending[g.id()] = g
			}
		}
	}
	b, r := &s.supervise, &s.relays
	b.mu.Lock()
	b.init()
	settle(b.Pending)
	b.mu.Unlock()
	r.mu.Lock()
	changes := slices.ContainsFunc(slices.Collect(maps.Values(r.st.SupervisePending)), stale)
	r.mu.Unlock()
	if changes {
		s.updateSupervisePending(settle)
	}
}

// memberDone: a done report from a member marks its part done; true while other members still work (the review waits for the last).
func (s *Service) memberDone(ctx context.Context, t Todo, machine, session string) (othersWork bool) {
	machine = s.canonical(machine)
	i := slices.IndexFunc(t.Agents, func(a TodoAgent) bool { return a.MachineID == machine && a.SessionID == session && a.Active() })
	if i < 0 || t.Agents[i].Assignment == nil && len(todoWorkingMembers(t)) < 2 {
		return false // one Agent on the whole to-do: its done report completes it, as ever
	}
	next := t.Agents[i].Assignment.Clone()
	if next == nil { // a member from before the others joined answers for what the others do not
		next = &membership.Assignment{Title: agentnaming.Name(t.Agents[i].Title)}
	}
	if next.State != membership.StateDone {
		next.State = membership.StateDone
		if err := s.setAssignment(ctx, t.ID, machine, session, next); err != nil {
			s.logf("task %s: member %s: %v", t.ID, short(session), err)
		}
	}
	live := map[string]bool{}
	for _, c := range s.taskAgents(ctx, t) {
		live[c.SessionID] = c.State == proto.StateWorking || c.State == proto.StateNeedsYou || c.PendingInteractions > 0 || c.Starting ||
			c.BackgroundWorking || len(c.Background) > 0 || c.Loop != nil && c.Loop.NextAt.After(time.Now()) // background work or a scheduled wake is not finished
	}
	return membership.Others(todoMembers(t), machine, session, func(m membership.Member) bool { return live[m.Session] }) > 0
}
