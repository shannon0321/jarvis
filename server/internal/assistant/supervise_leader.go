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
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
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
	_, isReporter := s.reporterOf(ctx, conversation)
	sup, _ := supervision.ResolveNewTaskSupervisor(conversation, s.settings(ctx).Main, s.supervisionOwner(ctx, conversation, false), isReporter)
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

// ---- the supervisor Agent on a to-do's seat ----

// Who is to supervise a to-do is a choice, on it or on the to-do it is a part of (taskleader.Seat); its ledger names who
// does. reseat is the one way from the first to the second. It runs on every change and on every pass of the watch, any
// number of times, so what a restart cut short is completed.

// requestIDOf is the to-do t is a part of: its part_of, else the one its worker was put beneath (via).
func requestIDOf(t *Todo) string {
	if t.PartOf != "" {
		return t.PartOf
	}
	if i := slices.IndexFunc(t.Agents, func(a TodoAgent) bool { return a.Active() && a.Source == sourceWorker }); i >= 0 {
		return t.Agents[i].Via
	}
	return ""
}

func (s *Service) partOf(id string) string {
	read := s.todos.Read()
	defer read.Close()
	return read.ParentID(id)
}

func (s *Service) ancestorsOf(t Todo) []string {
	if t.ID == "" {
		return nil
	}
	return pieces.Lineage(t.ID, func(id string) string {
		if id == t.ID {
			return requestIDOf(&t)
		}
		return s.partOf(id)
	})[1:]
}

func (s *Service) rootOf(t Todo) string {
	path := s.ancestorsOf(t)
	if len(path) > 0 {
		return path[len(path)-1]
	}
	return t.ID
}

// seatOf is the to-do whose supervisor Agent was chosen to supervise t, "" for its conversation.
func (s *Service) seatOf(t Todo) string {
	chain := []taskleader.SeatChoice{{ID: t.ID, Choice: taskleader.Choice(t.SupervisorChoice)}}
	for _, id := range s.ancestorsOf(t) {
		r, _ := s.todoNow(id)
		if !s.leaderOpen(r) {
			break
		}
		chain = append(chain, taskleader.SeatChoice{ID: r.ID, Choice: taskleader.Choice(r.SupervisorChoice)})
	}
	return taskleader.SeatChain(chain)
}

// hasOwnWork: t has something of its own to check, criteria or an Agent; a request that only groups its parts has not.
func hasOwnWork(t Todo) bool {
	return hasWorker(t) || t.Supervision != nil && len(t.Supervision.DoneWhen) > 0
}

// hasWorker: an Agent works on t now.
func hasWorker(t Todo) bool { return len(todoWorkingMembers(t)) > 0 }

// openTodos are the open to-dos keep takes, oldest first, the owner's own among them.
func (s *Service) openTodos(ctx context.Context, keep func(*Todo) bool) []Todo {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	read := s.todos.Read()
	var out []Todo
	for _, t := range read.Entries() {
		if t.DoneAt == nil && !isAskTodo(t.ID) && !t.Cancelled() && keep(t) {
			out = append(out, copyTodoLocked(t))
		}
	}
	read.Close()
	slices.SortFunc(out, func(a, b Todo) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	return out
}

func (s *Service) openSupervisedParts(ctx context.Context, id string) []Todo {
	return slices.DeleteFunc(s.openTodos(ctx, func(t *Todo) bool { return t.Supervision != nil }), func(t Todo) bool {
		return !(t.ID == id && hasOwnWork(t) || slices.Contains(s.ancestorsOf(t), id))
	})
}

// underSeat returns the work assigned to a seated supervisor, or the work to give it at launch.
func (s *Service) underSeat(ctx context.Context, seat Todo) []Todo {
	if lead, seated := todoSupervisorAgent(seat); seated {
		ref := leaderRef(lead.MachineID, lead.SessionID)
		return s.openTodos(ctx, func(t *Todo) bool { return supervisorOf(*t) == ref })
	}
	parts := slices.DeleteFunc(s.openSupervisedParts(ctx, seat.ID), func(t Todo) bool { return s.seatOf(t) != seat.ID })
	return s.seatCandidates(ctx, seat, parts)
}

// Resolve the root or common worker tier before filtering. Otherwise a request
// made entirely of paired workers could never start their shared supervisor.
func (s *Service) seatCandidates(ctx context.Context, seat Todo, parts []Todo) []Todo {
	tiers := s.supervisionTiers(ctx)
	if len(tiers) == 0 {
		return parts
	}
	workerTier := s.todoWorkerTier(ctx)
	workers := make(map[string]string, len(parts))
	for _, t := range parts {
		workers[t.ID] = workerTier(tiers, t)
	}
	selected := supervision.WorkerTier(parts, seat.ID, func(t Todo) (string, string) { return t.ID, workers[t.ID] })
	preset := tiers[supervision.SupervisorPreset(tiers, selected)]
	leader := proto.Session{Launcher: preset.Launcher, Model: preset.Model, Effort: preset.Effort}
	return slices.DeleteFunc(parts, func(t Todo) bool {
		return t.ID != seat.ID && !tiers.AllowsLeader(workers[t.ID], leader)
	})
}

func (s *Service) pendingSeat(ctx context.Context, t, seat Todo) bool {
	if _, active := todoSupervisorAgent(seat); active {
		return false
	}
	return t.ID == seat.ID || slices.ContainsFunc(s.underSeat(ctx, seat), func(part Todo) bool { return part.ID == t.ID })
}

// unseated is the to-do whose seat waits for the supervisor Agent chosen for t; "" when t has whom it is to have.
func (s *Service) unseated(t Todo) string {
	if t.Supervision == nil || s.agentSupervised(t) {
		return ""
	}
	return s.seatOf(t)
}

// awaitsSupervisor: t's Agent is at work, and the supervisor Agent chosen for it is not there yet.
func (s *Service) awaitsSupervisor(ctx context.Context, t Todo) bool {
	seat, ok := s.todoNow(s.unseated(t))
	return ok && hasWorker(t) && t.InPlay() && s.pendingSeat(ctx, t, seat)
}

// chooseSupervisor records whom the owner or Main chose to supervise to-do id and its parts, and sees to it (reseat).
func (s *Service) chooseSupervisor(ctx context.Context, id string, choice taskleader.Choice, told string) error {
	t, _ := s.todoNow(id)
	if _, seated := todoSupervisorAgent(t); seated && choice == taskleader.Follow { // its own Agent goes first: one nobody chose stays
		if err := s.chooseSupervisor(ctx, id, taskleader.ByMain, told); err != nil {
			return err
		}
	}
	if t.SupervisorChoice != string(choice) {
		if _, err := s.editTodo(ctx, id, db.TodoEdit{SupervisorChoice: new(string(choice))}); err != nil {
			return err
		}
	}
	s.autoGate().Retry(id)
	s.reseat(ctx, id, told)
	return nil
}

// reseat has request id and its parts, every open to-do for "", supervised by whom they are to be: a request with many
// open parts gets a supervisor Agent unasked, the ledgers change hands, the Agent a seat waits for is started, and the
// one the conversation was chosen over is let go. told is the conversation or supervisor Agent that hears otherwise where
// the to-dos it takes over stand.
func (s *Service) reseat(ctx context.Context, id, told string) {
	s.reseatWithProfiles(ctx, id, told, make(map[string]proto.Session))
}

func (s *Service) reseatWithProfiles(ctx context.Context, id, told string, profiles map[string]proto.Session) {
	of := func(t Todo) bool { return id == "" || t.ID == id || slices.Contains(s.ancestorsOf(t), id) }
	s.seatUnasked(ctx, id)
	var moved []Todo
	for _, t := range s.openTodos(ctx, func(t *Todo) bool { return t.Supervision != nil }) {
		if of(t) && s.assignSupervisor(ctx, t, s.seatSupervisor(ctx, t, profiles)) {
			moved = append(moved, t)
		}
	}
	s.followSupervisors(ctx, moved, told)
	for _, t := range s.openTodos(ctx, func(t *Todo) bool { return t.SupervisorChoice != "" }) {
		if !of(t) {
			continue
		}
		lead, seated := todoSupervisorAgent(t)
		switch chosen := t.SupervisorChoice == string(taskleader.ByAgent); {
		case chosen && !seated && slices.ContainsFunc(s.underSeat(ctx, t), wantsLook):
			s.seatAgent(ctx, t)
		case !chosen && seated:
			s.unseatAgent(ctx, t, lead)
		}
	}
}

// seatUnasked chooses a supervisor Agent for the requests in of that nobody chose for once so many of the parts it would
// supervise are open (taskleader.SeatedFrom), and says so in one line of the conversation that supervised them. An Agent
// that sits there already, from a manager that knew no choice, counts as chosen.
func (s *Service) seatUnasked(ctx context.Context, id string) {
	parts := map[string][]Todo{}
	openTodos := s.openTodos(ctx, func(t *Todo) bool { return t.SupervisorChoice == "" })
	open := make(map[string]bool, len(openTodos))
	for _, t := range openTodos {
		open[t.ID] = true
	}
	for _, t := range openTodos {
		path := s.ancestorsOf(t)
		if t.Supervision != nil && len(path) > 0 && !slices.ContainsFunc(path, func(id string) bool { return !open[id] }) && !s.todoHasChildren(t.ID) {
			root := path[len(path)-1]
			parts[root] = append(parts[root], t)
		}
	}
	for _, r := range openTodos {
		if (id != "" && id != r.ID) || len(s.ancestorsOf(r)) != 0 {
			continue
		}
		_, seated := todoSupervisorAgent(r)
		shared, open := parts[r.ID], 0
		if len(shared) >= taskleader.SeatedFrom && !seated {
			// The root influences the preset but never counts as a subtask.
			if r.Supervision != nil && hasOwnWork(r) {
				shared = append(shared, r)
			}
			for _, t := range s.seatCandidates(ctx, r, shared) {
				if t.ID != r.ID {
					open++
				}
			}
		}
		if !seated && open < taskleader.SeatedFrom {
			continue
		}
		_, err := s.editTodoGuarded(ctx, r.ID, db.TodoEdit{SupervisorChoice: new(string(taskleader.ByAgent))}, func(cur Todo) error {
			if cur.SupervisorChoice != "" || !s.leaderOpen(cur) {
				return db.ErrTodoChanged // chosen or closed meanwhile
			}
			return nil
		})
		if err != nil {
			s.logf("task %s: a supervisor Agent for its %d open parts: %v", r.ID, open, err)
		} else if !seated {
			s.logf("task %s: %d parts are open, so a supervisor Agent supervises them", r.ID, open)
			s.supervisorNotice(ctx, r, "assistant-tasks.supervisor_unasked", i18n.Args{"title": oneLine(r.Title), "count": open})
		}
	}
}

// supervisorNotice writes one line about who supervises request r into the conversation it belongs to, with no turn.
func (s *Service) supervisorNotice(ctx context.Context, r Todo, key string, args i18n.Args) {
	if to := s.conversationAbove(ctx, r); to != "" {
		if _, err := s.appendFeed(ctx, to, feedNotice, "", noticeBody{Text: i18n.T(s.lang(ctx), key, args)}); err != nil {
			s.logf("task %s: supervisor notice: %v", r.ID, err)
		}
	}
}

// Check the profile on admission. A missing session observation cannot revoke existing supervision.
func (s *Service) seatSupervisor(ctx context.Context, t Todo, profiles map[string]proto.Session) string {
	seat, _ := s.todoNow(s.seatOf(t))
	lead, seated := todoSupervisorAgent(seat)
	if !seated || t.ID == seat.ID && !hasOwnWork(t) {
		return ""
	}
	ref := leaderRef(lead.MachineID, lead.SessionID)
	if t.ID == seat.ID || ref == supervisorOf(t) {
		return ref
	}
	tiers := s.supervisionTiers(ctx)
	if len(tiers) == 0 {
		return ref
	}
	// A successful launch supplies the resolved profile for its first pass,
	// before the session inventory arrives. Read each existing leader once.
	row, known := profiles[ref]
	if !known {
		row, _ = s.session(ctx, lead.MachineID, lead.SessionID)
		profiles[ref] = row
	}
	if tiers.AllowsLeader(s.todoWorkerTier(ctx)(tiers, t), row) {
		return ref
	}
	return ""
}

// assignSupervisor has t's ledger name whom t is to have: the supervisor Agent on its seat once it is there, else the
// conversation above. False when it does.
func (s *Service) assignSupervisor(ctx context.Context, t Todo, ref string) bool {
	was := supervisorOf(t)
	if ref == was || ref == "" && !s.agentSupervised(t) {
		return false
	}
	to, source, above := ref, autosupervise.Auto, ""
	if ref == "" {
		to, source = s.conversationAbove(ctx, t), ""
	} else {
		above = autosupervise.Above(t.Supervision.Above, t.Origin, was, s.settings(ctx).Main, s.isLeaderRef)
	}
	_, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		if v.Supervisor != was {
			return false // it changed hands since: the next pass looks again
		}
		v.Supervise(to, source, above)
		v.AutoSupervisor = ref != ""
		return true
	})
	if err != nil {
		s.logf("task %s: supervisor: %v", t.ID, err)
	} else if changed {
		s.logf("task %s: supervised by %s, before by %s", t.ID, short(to), short(was))
	}
	return err == nil && changed
}

// followSupervisors has what waits about the to-dos in moved, given as they were, go to who supervises them now: the
// questions their Agents ask, with the time they waited, the signals not told yet, and, but to the one told already, the
// stops the supervisor before heard of and did not rule on. A digest may hold the locks this takes, so it runs by itself.
func (s *Service) followSupervisors(ctx context.Context, moved []Todo, told string) {
	if len(moved) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	s.taskStarting.Add(1)
	go func() {
		defer s.taskStarting.Add(-1)
		from := map[string]map[string]bool{}
		for _, t := range moved {
			was := supervisorOf(t)
			if cur, ok := s.todoNow(t.ID); ok {
				s.moveWorkerQuestions(ctx, t.ID, was, supervisorOf(cur))
				if supervisorOf(cur) != told {
					s.stopsAgain(ctx, cur)
				}
			}
			s.waitsForSupervisor(t.ID) // what an Agent that left was not told goes on at once
			if from[was] == nil {
				from[was] = map[string]bool{}
			}
			from[was][t.ID] = true
		}
		for was, ids := range from {
			s.rehomeQueuedSupervision(ctx, was, "", ids, s.todosOf(ctx, "*"), s.webBase(ctx))
		}
		s.supervise.mu.Lock()
		s.scheduleDigestLocked(time.Now())
		s.supervise.mu.Unlock()
	}()
}

// stopsAgain raises the stops of t's Agents once more for its new supervisor, as if they were not told yet. One a verdict
// covers is not told (supervision.StaleStop).
func (s *Service) stopsAgain(ctx context.Context, t Todo) {
	for _, row := range s.taskAgents(ctx, t) {
		g := superviseSignal{Todo: t.ID, Kind: sigWorkerStopped, Machine: row.MachineID, Session: row.SessionID, Key: s.workerTurnKey(t, row), Members: true}
		s.clearSent([]superviseSignal{g})
		s.supervise.dedupMu.Lock()
		_ = s.forgetSupervision(ctx, []superviseSignal{g}, "")
		s.supervise.dedupMu.Unlock()
		s.workerTurnSettled(ctx, row.MachineID, row)
	}
}

// superviseAuto holds signal g for the supervisor Agent chosen for its to-do, which it starts when need be. False: the
// conversation hears it, as nobody was chosen or the last start failed.
func (s *Service) superviseAuto(ctx context.Context, g superviseSignal) bool {
	t, ok := s.todoNow(g.Todo)
	if !ok || !s.autoJudgment(g) || !s.awaitsSupervisor(ctx, t) {
		return false
	}
	seat, _ := s.todoNow(s.seatOf(t))
	return s.seatAgent(ctx, seat)
}

// supervisorLaunching: the supervisor Agent that is to hear signal g is starting.
func (s *Service) supervisorLaunching(g superviseSignal) bool {
	t, ok := s.todoNow(g.Todo)
	return ok && s.autoJudgment(g) && s.autoGate().Flying(s.unseated(t))
}

// wantsLook: an Agent is at work on t, and nobody has verified it or waits with it for something outside.
func wantsLook(t Todo) bool {
	return hasWorker(t) && t.InPlay() && !t.AwaitingMain() && t.Supervision.Parking() == nil
}

// seatAgent starts the supervisor Agent the seat on to-do seat waits for, one start at a time. False for a while after a
// start that failed: the conversation supervises meanwhile.
func (s *Service) seatAgent(ctx context.Context, seat Todo) bool {
	gate := s.autoGate()
	switch gate.Begin(seat.ID) {
	case autosupervise.Fallback:
		return false
	case autosupervise.Wait:
		return true
	}
	s.taskStarting.Add(1)
	go func() {
		defer s.taskStarting.Add(-1)
		err := s.startSeat(seat.ID)
		wait, why := autosupervise.Cooling(err, err != nil && strings.Contains(err.Error(), errStartingAgain))
		gate.Wait(seat.ID, wait)
		if err != nil {
			s.logf("supervise: request %s: no supervisor Agent (its signals go to the main conversation, no new try for %s): %s: %v", seat.ID, wait, why, err)
		}
		if wait == autosupervise.Cooldown && gate.FirstFail(seat.ID) {
			s.supervisorNotice(context.WithoutCancel(ctx), seat, "assistant-tasks.supervisor_not_started",
				i18n.Args{"title": oneLine(seat.Title), "reason": clip(oneLine(err.Error()), 200), "minutes": int(wait / time.Minute)})
		}
		s.supervise.mu.Lock()
		s.scheduleDigestLocked(time.Now())
		s.supervise.mu.Unlock()
	}()
	return true
}

func (s *Service) startSeat(id string) error {
	ctx := context.Background()
	seat, ok := s.todoNow(id)
	if !ok || !s.leaderOpen(seat) || seat.SupervisorChoice != string(taskleader.ByAgent) {
		return nil // closed or taken back meanwhile
	}
	if _, seated := todoSupervisorAgent(seat); seated {
		return nil
	}
	lead, launch, err := s.startSupervisorAgent(ctx, seat)
	if err != nil {
		return err
	}
	ref := leaderRef(lead.MachineID, lead.SessionID)
	s.reseatWithProfiles(ctx, id, ref, map[string]proto.Session{ref: {Launcher: launch.Launcher, Model: launch.Model, Effort: launch.Effort}})
	if !s.supervises(ref) { // all of it was closed or taken back meanwhile: no row and no running Agent stays behind
		_ = s.releaseStoppedAgents(ctx, id, []TodoAgent{lead})
		sctx, cancel := context.WithTimeout(ctx, agentArchiveCloseTimeout)
		defer cancel()
		_ = s.sessionDriver(lead.MachineID).Stop(sctx, lead.SessionID)
		return autosupervise.ErrNothing
	}
	s.deliverTaskFirstInput(ctx, id, lead.MachineID, lead.SessionID, launch.preparedSession)
	return nil
}

// unseatAgent lets supervisor Agent lead of to-do seat go: its row is released and its session stopped and archived.
func (s *Service) unseatAgent(ctx context.Context, seat Todo, lead TodoAgent) {
	if err := s.releaseStoppedAgents(ctx, seat.ID, []TodoAgent{lead}); err != nil {
		s.logf("task %s: let supervisor Agent %s go: %v", seat.ID, short(lead.SessionID), err)
		return
	}
	s.logf("supervise: supervisor Agent %s of %s is let go: nobody chooses one for it any more", short(lead.SessionID), seat.ID)
	s.endSessionCards(lead.MachineID, lead.SessionID)
	go s.stopCancelledAgent(context.WithoutCancel(ctx), seat.ID, lead.MachineID, lead.SessionID)
}

// acceptance is what decides who closes t, which its supervisor Agent lead found done, with the to-dos that wait for t
// or its request (waitersOf). The plans are read only when nothing else has Main close it.
func (s *Service) acceptance(ctx context.Context, lead TodoAgent, t Todo) (a taskleader.Acceptance, waiters []string) {
	seat, _, sits := s.leaderTask(ctx, lead.MachineID, lead.SessionID)
	ancestors := s.ancestorsOf(t)
	a.Part = sits && slices.Contains(ancestors, seat.ID)
	decision, err := s.decisions.OpenFor(ctx, t.ID)
	a.Owner = t.Origin == "" || s.ownerWaits(t) || s.cardsWaitForOwner(t) || s.outsideBackingPending(t.ID) || decision || err != nil // one made by hand is the owner's
	if !a.Part || a.Owner {
		return a, nil
	}
	plans, err := s.planExecutionHistory(ctx)
	book, after, broken := s.pieceGraph(ctx)
	if err != nil || broken != nil {
		a.Unread = true
		return a, nil
	}
	ends := []string{t.ID}
	for _, id := range ancestors {
		parent, _ := s.todoNow(id)
		if _, parts := s.closeoutPieces(id); !s.endsWith(parent, parts, ends[len(ends)-1]) {
			break
		}
		ends = append(ends, id)
	}
	var read bool
	a.Effects, read = s.everDeclared(t, plans)
	a.Unread = !read
	for id, x := range book {
		if x.DoneAt != nil || id == t.ID || !slices.ContainsFunc(after(id, pieces.Links{PartOf: x.PartOf, After: x.After}), func(dep string) bool { return slices.Contains(ends, dep) }) {
			continue
		}
		effects, read := s.everDeclared(*x, plans)
		if a.Unread = a.Unread || !read; len(effects) > 0 {
			a.Releases = append(a.Releases, id)
		}
	}
	slices.Sort(a.Releases)
	return a, s.waitersOf(t)
}

// ownerWaits: a card about t waits for the owner, an Agent of it is paused for them, its supervisor asked something
// about it that is not answered, or the owner checks it themselves.
func (s *Service) ownerWaits(t Todo) bool {
	question, _ := openTodoEscalation(t)
	return t.Holds.Owner || t.Supervision != nil && len(t.Supervision.Control.Pauses()) > 0 || question != nil || s.ownerVerifies(t)
}

// cardsWaitForOwner: a card of an Agent of t is pending and not held for its supervisor. A secret or a form counts too,
// which Holds leaves out. Not for use under the to-dos' lock.
func (s *Service) cardsWaitForOwner(t Todo) bool {
	var cards []proto.Interaction
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if !p.ix.SupervisorPending {
			cards = append(cards, p.ix)
		}
	}
	s.fleet.mu.Unlock()
	return slices.ContainsFunc(cards, func(ix proto.Interaction) bool {
		return t.HeldBy(s.canonical(ix.MachineID), ix.SessionID, ix.CreatedAt)
	})
}

// waitersOf are the open to-dos that name t or its request in their after, sorted.
func (s *Service) waitersOf(t Todo) (ids []string) {
	targets := append([]string{t.ID}, s.ancestorsOf(t)...)
	read := s.todos.Read()
	defer read.Close()
	for id, x := range read.Entries() {
		if x.DoneAt == nil && slices.ContainsFunc(x.After, func(id string) bool { return slices.Contains(targets, id) }) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// endsWith: request r, whose parts are parts, closes by itself once part id is closed.
func (s *Service) endsWith(r Todo, parts []parentcloseout.Piece, id string) bool {
	for i := range parts {
		parts[i].Done = parts[i].Done || parts[i].ID == id
	}
	return parentcloseout.IsContainer(closeoutParentOf(r), parts) && parentcloseout.Ready(parts)
}

// everDeclared are the irreversible actions to-do t declared in any round one of plans gave it and in any change of its
// scope. read is false when the plan it came from is not among them.
func (s *Service) everDeclared(t Todo, plans []*TaskPlan) (effects []string, read bool) {
	read = t.PlanID == ""
	for _, p := range plans {
		read = read || p.ID == t.PlanID
		for _, task := range p.Tasks {
			if task.TodoID != t.ID && task.ReuseTodo != t.ID {
				continue
			}
			effects = append(effects, task.Effects...)
			if task.Phase == effectgate.PhaseEffect && len(task.Effects) == 0 {
				effects = append(effects, task.Phase)
			}
		}
	}
	if brief, ok := s.briefOfTodo(t.ID); ok {
		for _, e := range brief.Log {
			effects = append(effects, e.Effects...)
		}
	}
	slices.Sort(effects)
	return slices.Compact(effects), read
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

// A qualified model names its launcher even before the worker session exists.
func (t *PlanTask) workerTier(tiers supervision.Tiers) string {
	if t.Tier != "" || t.Launcher == "" {
		return t.Tier
	}
	return tiers.WorkerPreset(proto.Session{Launcher: t.Launcher, Model: t.Model, Effort: t.Effort})
}

func (s *Service) todoWorkerTier(ctx context.Context) func(supervision.Tiers, Todo) string {
	history := s.planHistoryOnce()
	return func(tiers supervision.Tiers, todo Todo) string {
		if len(tiers) == 0 {
			return ""
		}
		if plan, i, err := s.currentPlanAssignmentIn(ctx, todo, history); err == nil && plan.Tasks[i].Role != roleLeader {
			if tier := plan.Tasks[i].workerTier(tiers); tier != "" {
				return tier
			}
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

// supervisorGone gives the to-dos of supervisor Agent ref, which is gone, back to the conversation above them at once,
// and tells that conversation where each of them stands. removed: somebody took the Agent away, which is choosing the
// conversation; else the seat gets another Agent after the cooldown. It answers whether anything went back.
func (s *Service) supervisorGone(ctx context.Context, ref string, removed bool) bool {
	machine, sid, ok := parseLeaderRef(ref)
	if !ok {
		return false
	}
	removed = removed || s.archiveCloseRequested(machine, sid)
	s.endSessionCards(machine, sid)
	mine := s.openTodos(ctx, func(t *Todo) bool { return supervisorOf(*t) == ref })
	root := s.supervisorRootOf(ref)
	gate := s.autoGate()
	if seat, ok := s.todoNow(root); ok && len(mine) > 0 {
		if lead, seated := todoSupervisorAgent(seat); !removed {
			gate.Fail(root) // before the ledgers move: no signal starts a new supervisor in between
		} else if !seated || leaderRef(lead.MachineID, lead.SessionID) == ref {
			if _, err := s.editTodo(ctx, root, db.TodoEdit{SupervisorChoice: new(string(taskleader.ByMain))}); err != nil {
				s.logf("task %s: its supervisor Agent was taken away: %v", root, err)
			}
		}
	}
	back := map[string][]Todo{} // as they were, by the conversation they return to
	for _, t := range mine {
		to := s.conversationAbove(ctx, t)
		if _, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
			if v.Supervisor != ref {
				return false
			}
			v.Supervise(to, "", "")
			v.AutoSupervisor = false
			return true
		}); err == nil && changed {
			back[to] = append(back[to], t)
		}
	}
	if len(back) == 0 {
		return false
	}
	// Its row goes too: a to-do that holds a supervisor Agent's row would send its signals to it as to its own root.
	_ = s.releaseStoppedAgents(ctx, root, slices.DeleteFunc(s.supervisorRows(ref), func(a TodoAgent) bool { return !a.Active() }))
	gate.Gone(ref)
	s.logf("supervise: supervisor Agent %s is gone (removed %v): its to-dos went back to the conversation above", short(sid), removed)
	for to, list := range back {
		ids := make([]string, len(list))
		for i, t := range list {
			ids[i] = t.ID
		}
		about := cmp.Or(root, ids[0])
		if len(back) > 1 {
			about = ids[0] // signals about one to-do replace each other, whoever they go to
		}
		s.signal(superviseSignal{Todo: about, Kind: sigWorkerFault, To: to, FaultKind: "session_gone", SupervisorUp: true, Key: "supervisor-gone@" + ref, At: time.Now(),
			Unreachable: true, HandedOver: ids, Detail: autosupervise.GoneNotice(sid, len(ids), removed)})
		s.followSupervisors(ctx, list, to)
	}
	return true
}

// supervisorRootOf is the to-do on whose seat supervisor Agent ref sits, else the last one it sat on.
func (s *Service) supervisorRootOf(ref string) string {
	id, last := "", TodoAgent{}
	s.eachSupervisorRow(ref, func(t *Todo, a TodoAgent) {
		if id == "" || a.Active() && !last.Active() || a.Active() == last.Active() && a.LinkedAt.After(last.LinkedAt) {
			id, last = t.ID, a
		}
	})
	return id
}

// supervisorRows are the rows of supervisor Agent ref on any to-do.
func (s *Service) supervisorRows(ref string) (out []TodoAgent) {
	s.eachSupervisorRow(ref, func(_ *Todo, a TodoAgent) { out = append(out, a) })
	return out
}

func (s *Service) eachSupervisorRow(ref string, row func(*Todo, TodoAgent)) {
	machine, sid, _ := parseLeaderRef(ref)
	machine = s.canonical(machine)
	read := s.todos.Read()
	defer read.Close()
	for _, t := range read.Entries() {
		for _, a := range t.Agents {
			if a.Source == sourceLeader && a.SessionID == sid && s.canonical(a.MachineID) == machine {
				row(t, a)
			}
		}
	}
}

// reclaimRemovedSupervisors returns the to-dos of a supervisor Agent the owner removed (its row dismissed, archived or
// released on a request still open) to the conversation above.
func (s *Service) reclaimRemovedSupervisors(ctx context.Context) {
	refs := map[string]bool{}
	for _, t := range s.openTodos(ctx, func(t *Todo) bool { return strings.Contains(supervisorOf(*t), "/") }) {
		if ref := supervisorOf(t); !refs[ref] && s.isLeaderRef(ref) {
			root, ok := s.todoNow(s.supervisorRootOf(ref))
			refs[ref] = ok && s.leaderOpen(root) && !slices.ContainsFunc(s.supervisorRows(ref), TodoAgent.Active)
		}
	}
	for ref, removed := range refs {
		if removed {
			s.supervisorGone(ctx, ref, true)
		}
	}
}

// startSupervisorAgent starts the supervisor Agent of to-do seat with the leader defaults (leaderDefaults), linked to it
// as a task leader's Agent is. It goes around takeTodoForTask: the Agents already working on seat are not stopped,
// released or briefed again, no to-do or plan card is made, and the owner is asked nothing. The to-do's one start on its
// way (claimTaskStart) keeps a second supervisor from starting beside it. Its first message says where each to-do stands.
func (s *Service) startSupervisorAgent(ctx context.Context, seat Todo) (TodoAgent, *PlanTask, error) {
	list := s.underSeat(ctx, seat)
	if len(list) == 0 {
		return TodoAgent{}, nil, autosupervise.ErrNothing
	}
	st, claimed := s.claimTaskStart(seat.ID)
	if !claimed {
		return TodoAgent{}, nil, errors.New(errStartingAgain)
	}
	defer s.endTaskStart(seat.ID, st, proto.Session{})
	t := PlanTask{Title: seat.Title, Role: roleLeader, TodoID: seat.ID, supervising: true}
	s.leaderDefaults(ctx, &t, list)
	for _, under := range list { // it holds that work to the owner's rules it was handed
		t.StandingRepos = append(t.StandingRepos, s.todoPlace(ctx, under).Named...)
	}
	if !s.placeTask(ctx, &t) {
		return TodoAgent{}, nil, fmt.Errorf("no computer to start it on (%q)", t.Machine)
	}
	canPlan, hasMachineExec := s.supervisorInstructionTools(ctx, s.isWorkMachine(t.Machine))
	t.Prompt = prompts.RenderTaskSupervisorAttached(prompts.TaskSupervisorAttached{
		Todos: s.standings(ctx, list, true), CanPlan: canPlan, HasMachineExec: hasMachineExec,
	})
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
		go s.stopCancelledAgent(context.WithoutCancel(ctx), seat.ID, mid, sid) // started, but the request closed meanwhile
		return TodoAgent{}, nil, fmt.Errorf("link its supervisor Agent: %w", err)
	}
	cur, _ := s.todoNow(seat.ID)
	lead, ok := todoSupervisorAgent(cur)
	if !ok {
		return TodoAgent{}, nil, errors.New("its supervisor Agent was not linked")
	}
	return lead, &t, nil
}

// standings say of each to-do in list where it stands, read off the ledger and the sessions now, for whoever takes its
// supervision over: what the one before was told and did not rule on is in it. criteria adds what done means.
func (s *Service) standings(ctx context.Context, list []Todo, criteria bool) []prompts.SupervisedTodo {
	loc := s.location(ctx)
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(loc).Format(toolTimeLayout)
	}
	out := make([]prompts.SupervisedTodo, 0, len(list))
	for _, t := range list {
		e, v := prompts.SupervisedTodo{ID: t.ID, Title: t.Title}, t.Supervision
		if criteria {
			e.Criteria = v.DoneWhen
		}
		worker, works := workerAgent(t)
		if works {
			e.Machine = worker.MachineID
			if d, ok := s.device(ctx, worker.MachineID); ok {
				e.Machine = d.Name
			}
		}
		row, _ := s.session(ctx, worker.MachineID, worker.SessionID)
		if v.NextCheckAt != nil {
			e.Check = at(*v.NextCheckAt)
		}
		if q, _ := openTodoEscalation(t); q != nil {
			e.Asked = q.Text
		}
		e.Asks = len(s.waitingCards(t.ID, supervisorOf(t)))
		park := v.ParkedState()
		switch p := v.Progress; {
		case t.FailedStart():
			e.State = prompts.StandsNotStarted
		case t.AwaitingMain():
			e.State, e.Since = prompts.StandsVerified, at(v.LastReview().At)
		case park != nil:
			e.State, e.Check, e.On = prompts.StandsParked, at(park.Until), cmp.Or(park.Summary, park.Label, park.Reason)
		case v.State == reviewPending:
			e.State = prompts.StandsDelivered
			if v.PendingSince != nil {
				e.Since = at(*v.PendingSince)
			}
		case !hasWorker(t):
			e.State = prompts.StandsPlanned
		case p != nil && (p.Kind == upReportQuestion || p.Kind == upReportBlocked):
			e.State, e.On, e.Since = prompts.StandsReported, p.Text, at(p.At)
		case row.TurnError != "" || row.Status == proto.StatusOffline || row.Status == proto.StatusInterrupted:
			e.State, e.On = prompts.StandsStopped, clip(oneLine(row.TurnError), 160)
		case v.State == reviewRework:
			e.State, e.Round = prompts.StandsRework, v.Round
		}
		out = append(out, e)
	}
	return out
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
