package assistant

import (
	"bytes"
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
	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire/plandecode"
	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"

	"github.com/shannon0321/jarvis/server/internal/assistant/machineexec"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// An attached supervisor is stored as a leader row. The ledger routes worker signals to that session, and the
// supervisor's tools act only on the to-do it supervises and its workers.

const (
	roleLeader = "leader"
	// sourceLeader and sourceWorker are todo_agents.source of a task leader's agent and of its workers' (via: the
	// leader's task id), as sourceReview marks a reviewer.
	sourceLeader = todo.SourceLeader
	sourceWorker = todo.SourceWorker
)

// supervisorAgent is the to-do's supervisor Agent: its task leader's active row. A to-do has at most one
// (linkPlanAgent); false for every other to-do. The rules of a supervised to-do are taskleader's.
func todoSupervisorAgent(t Todo) (TodoAgent, bool) { return t.SupervisorAgent() }

// memberSupervised: t's own Agents do its work while its supervisor Agent supervises them directly (the hub attached it
// to a request under way): the ledger's supervisor is that Agent. The Agent is no worker of t.
func isMemberSupervised(t Todo) bool {
	lead, ok := todoSupervisorAgent(t)
	return ok && t.Supervision != nil && t.Supervision.Supervisor == leaderRef(lead.MachineID, lead.SessionID)
}

// members are t's Agent rows as the rules of membership read them; workingMembers those that work on t.
func todoMembers(t Todo) []membership.Member {
	out := make([]membership.Member, len(t.Agents))
	for i, a := range t.Agents {
		out[i] = membership.Member{Machine: a.MachineID, Session: a.SessionID, Source: a.Source, LinkedAt: a.LinkedAt, Active: a.Active(), Assignment: a.Assignment}
	}
	return out
}

func todoWorkingMembers(t Todo) []membership.Member { return membership.Working(todoMembers(t)) }

// overMembers: t has a supervisor Agent and Agents of its own that do its work, whether or not its ledger was moved to the
// supervisor yet (the Agent is linked a moment before). Its turns are then not the work of t, from its first one.
func supervisesMembers(t Todo) bool {
	_, ok := todoSupervisorAgent(t)
	return ok && (isMemberSupervised(t) || len(todoWorkingMembers(t)) > 0)
}

// supervisesOthers: t has a supervisor Agent whose sessions are no work on t: it was chosen to supervise t or its parts,
// or others work on t (supervisesMembers).
func supervisesOthers(t Todo) bool {
	_, ok := todoSupervisorAgent(t)
	return ok && (t.SupervisorChoice != "" || supervisesMembers(t))
}

// The persisted role outlives the last worker and is independent of who reviews the parent.
func isTodoSupervisorRow(_ Todo, a TodoAgent) bool {
	return a.Source == sourceLeader
}

func isTodoSupervisorTurn(t Todo, machine, sid string) bool {
	lead, ok := todoSupervisorAgent(t)
	return ok && lead.MachineID == machine && lead.SessionID == sid
}

func (s *Service) selfWorkerSignal(g superviseSignal, lead TodoAgent) bool {
	return (g.Kind == sigWorkerStopped || g.Kind == sigWorkerFault) && g.Session != "" &&
		g.Session == lead.SessionID && s.canonical(g.Machine) == s.canonical(lead.MachineID)
}

// conversationAbove is the conversation a decision of supervisor Agent's to-do t goes to: the one that supervised t
// before the Agent took it over, else t's ledger supervisor, else (a to-do with no ledger) its origin, else the main
// conversation.
func (s *Service) conversationAbove(ctx context.Context, t Todo) string {
	return s.conversationAboveIn(s.settings(ctx), t)
}

func (s *Service) conversationAboveIn(cfg Settings, t Todo) string {
	above, supervisor, origin := "", "", t.Origin // a ledger names its own supervisor: the origin stands in for a to-do with none
	if v := t.Supervision; v != nil {
		above, supervisor, origin = v.Above, v.Supervisor, ""
	}
	former := func(c string) bool {
		return slices.ContainsFunc(cfg.Former, func(f FormerMain) bool { return f.SessionID == c })
	}
	return autosupervise.Above(above, supervisor, origin, cfg.Main, func(c string) bool { return s.isLeaderRef(c) || former(c) })
}

// linkSource is the todo_agents source and via the agent of plan task t is linked with.
func (t PlanTask) linkSource() (source, via string) {
	switch {
	case t.Role == roleLeader:
		return sourceLeader, ""
	case t.Parent != "":
		return sourceWorker, t.Parent
	}
	return "manual", ""
}

// linkPlanAgent links the agent just started for plan task t to its todo.
func (s *Service) linkPlanAgent(ctx context.Context, t PlanTask, mid, sid string, allowDone bool) error {
	if t.seatReused {
		return nil
	}
	source, via := t.linkSource()
	s.roles.Reserve(s.canonical(mid), sid, t.AssignedRole) // at once: the launcher may have picked its own session id
	ctx = db.WithAssignedRole(ctx, t.AssignedRole)
	var err error
	switch {
	case len(t.seatPrevious) == 0:
		err = s.linkTodoAgentWithSourceAllowingDone(ctx, t.TodoID, mid, sid, t.Title, cmp.Or(t.seatWorktree, t.Cwd), t.startedAgent, "", source, via, allowDone)
	default:
		finish := s.todos.BeginWrite()
		var leaderChanged bool
		next := TodoAgent{MachineID: mid, SessionID: sid, Title: t.Title, Cwd: cmp.Or(t.seatWorktree, t.Cwd), Agent: t.startedAgent,
			Source: source, Via: via, LinkedAt: time.Now().UTC()}
		leaderChanged, err = s.todos.ReplaceAgent(ctx, storeOf[todo.AgentSeatStore](s)(), t.TodoID, next, t.seatPrevious, allowDone)
		finish()
		if err == nil {
			s.leaderLinksChanged(ctx, leaderChanged)
			s.todosChanged(ctx)
			if current, ok := s.todoNow(t.TodoID); ok {
				s.settleMemberSignals(ctx, current)
			}
		}
	}
	if err == nil && t.Role == roleLeader {
		if root, ok := s.todoNow(t.TodoID); ok {
			if err := s.putSupervisorTitle(ctx, mid, sid, s.supervisorSessionTitle(ctx, root.Title)); err != nil {
				s.logf("agent naming: save supervisor title: %v", err)
			}
		}
	}
	return err
}

// leaderDefaults selects the placement and preset for an attached supervisor. Its permission mode lets it use
// its scoped tools without opening approval cards.
func (s *Service) leaderDefaults(ctx context.Context, t *PlanTask, workers []Todo) {
	s.placeSupervisor(ctx, t, nil)
	// The supervisor coordinates work in its source directory without owning or queuing for a writing workspace.
	t.Workspace, t.WorkspaceResolved, t.WorkspaceInferred = &TaskWorkspace{Mode: workspaceNone}, nil, false
	t.Permission = "bypassPermissions"
	if t.Tier != "" || t.Launcher != "" || t.Model != "" {
		return
	}
	tiers, workerTier := s.supervisionTiers(ctx), s.todoWorkerTier(ctx)
	tier := supervision.WorkerTier(workers, t.TodoID, func(worker Todo) (string, string) {
		return worker.ID, workerTier(tiers, worker)
	})
	if tiers.Paired(tier) == "" {
		if d, ruled, err := s.startDefaults(ctx, StartFacts{Machine: t.Machine, Role: roleLeader, Supervisor: "main",
			DoneWhen: len(t.DoneWhen)}); err != nil || ruled && len(d.Presets) > 0 {
			return
		}
	}
	t.Tier = supervision.SupervisorPreset(tiers, tier)
}

// attachWorker puts agent c of machine am, which works on no open task, under the supervisor Agent of to-do
// task.TodoID as a new worker (agent_send with task.todo_id): a to-do of its own beneath that to-do, supervised by the
// supervisor, with task's criteria; text is what it is told, its first instruction. Only the conversation that
// supervises that to-do, or the main conversation, attaches.
func (s *Service) attachWorker(ctx context.Context, self string, am Device, c proto.Session, task sendTask, text string) (*handedTask, error) {
	root, ok := s.todoNow(strings.TrimSpace(task.TodoID))
	if !ok || root.DoneAt != nil {
		return nil, proto.RefuseWork(proto.WorkErrorTodoClosed, fmt.Errorf("no open to-do %q; nothing was sent", task.TodoID))
	}
	if root.Origin == "" && root.Supervision == nil && s.isMain(ctx, self) {
		claimed, err := s.claimOwnerTodo(ctx, self, root, task.DoneWhen, 0)
		if err != nil {
			return nil, fmt.Errorf("%w; nothing was sent", err)
		}
		root = claimed
	}
	lead, has := todoSupervisorAgent(root)
	if !has { // the to-do's Agents work on it themselves: this one joins them as a member (membership)
		return s.attachMember(ctx, self, am, c, task)
	}
	if root.Supervision == nil || root.Supervision.Supervisor != self && !s.isMain(ctx, self) {
		return nil, fmt.Errorf("to-do %s is not supervised from this conversation; nothing was sent", root.ID)
	}
	if t, busy := s.openTodoOfAgent(am.ID, c.SessionID); busy {
		return nil, fmt.Errorf("%s works for task %s (%q) already: only an Agent on no open task joins a to-do as a worker; nothing was sent",
			agentLabel(c), t.ID, t.Title)
	}
	// Its supervisor Agent supervises the to-do's own Agents: this one joins them as a member, under that one supervisor,
	// rather than as a to-do of its own beneath it.
	member := isMemberSupervised(root)
	if !member && len(cleanDoneWhen(task.DoneWhen)) == 0 {
		return nil, errors.New("a worker needs done_when (results its supervisor can check); nothing was sent")
	}
	tiers := s.supervisionTiers(ctx)
	if !s.leaderAllowsTier(ctx, tiers, tiers.WorkerPreset(c), lead) {
		return nil, errors.New("the existing supervisor does not match the worker's profile; nothing was sent")
	}
	if member {
		return s.attachMemberAs(ctx, self, root.Supervision.Supervisor, am, c, task)
	}
	ref := leaderRef(lead.MachineID, lead.SessionID)
	w, err := s.adoptAgentFor(ctx, ref, ref, am, c, task.Title, text, text, task.DoneWhen, 0, adoptionOptions{via: root.ID})
	if err != nil {
		return nil, fmt.Errorf("%w; nothing was sent", err)
	}
	return &handedTask{todo: w, made: true, self: self, supervisor: ref, attached: root,
		run: SessionRef{MachineID: am.ID, SessionID: c.SessionID}}, nil
}

// claimOwnerTodo makes the owner's own open to-do t (todo_create's, which no Agent works on) the main conversation's
// supervised task with doneWhen, so that an Agent can join it: the main conversation acts for the owner. The to-do
// keeps its id, title, notes and links; a send that then fails only takes the Agent off it again (attachMember).
func (s *Service) claimOwnerTodo(ctx context.Context, self string, t Todo, doneWhen []string, expect int) (Todo, error) {
	doneWhen, expect = cleanDoneWhen(doneWhen), max(0, min(expect, 24*60))
	switch {
	case slices.ContainsFunc(t.Agents, TodoAgent.Active):
		return Todo{}, fmt.Errorf("to-do %s is the owner's own and an Agent works on it: it stays theirs", t.ID)
	case len(doneWhen) == 0:
		return Todo{}, fmt.Errorf("to-do %s is the owner's own: give done_when to make it your task", t.ID)
	}
	if err := s.setTodoOrigin(ctx, t.ID, self); err != nil {
		return Todo{}, fmt.Errorf("take to-do %s: %w", t.ID, err)
	}
	v, _, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		v.Supervisor, v.DoneWhen, v.ExpectMinutes = self, doneWhen, expect
		return true
	})
	if err != nil {
		if rerr := s.setTodoOrigin(context.WithoutCancel(ctx), t.ID, ""); rerr != nil {
			s.logf("todo %s: give back to the owner: %v", t.ID, rerr)
		}
		return Todo{}, fmt.Errorf("supervise to-do %s: %w", t.ID, err)
	}
	t.Origin, t.Supervision = self, &v
	s.briefFor(ctx, s.callerOrigin(ctx, self), t, doneWhen, expect)
	s.restage(ctx, t.ID, nil)
	s.logf("todo %s: the owner's to-do is now task of %s", t.ID, self)
	if cur, ok := s.todoNow(t.ID); ok {
		return cur, nil
	}
	return t, nil
}

func (s *Service) replaceTodoLeader(ctx context.Context, self string, am Device, c proto.Session, task sendTask) (*handedTask, error) {
	id, requested := strings.TrimSpace(task.TodoID), strings.TrimSpace(task.ReplaceLeader)
	if !s.isMain(ctx, self) {
		return nil, errors.New("only the main conversation can replace a leader")
	}
	s.tasks.reviews.acquire(id)
	defer s.tasks.reviews.release(id)
	root, ok := s.todoNow(id)
	switch {
	case !ok:
		return nil, fmt.Errorf("no to-do %q; check todo_list", id)
	case root.DoneAt != nil:
		return nil, proto.RefuseWork(proto.WorkErrorTodoClosed, fmt.Errorf("to-do %s is closed; replacement requires an open to-do", id))
	case root.Supervision == nil || root.Supervision.Supervisor != self:
		return nil, proto.RefuseWork(proto.WorkErrorSupervision, fmt.Errorf("to-do %s is not supervised by the main conversation", id))
	case !slices.Contains([]string{"", reviewRework, reviewPending}, root.ReviewState()):
		return nil, errors.New("the to-do has an outstanding review; resolve it before replacing the leader")
	}
	i, err := membership.Replacement(todoMembers(root), requested)
	if err != nil {
		return nil, err
	}
	lead := root.Agents[i]
	if title := clip(oneLine(task.Title), 40); title != "" && title != clip(oneLine(root.Title), 40) {
		return nil, fmt.Errorf("replacement keeps to-do %s (%q). Give its title or omit task.title", root.ID, root.Title)
	}
	if len(task.DoneWhen) > 0 {
		return nil, errors.New("replacement keeps the task's scope. Use todo_update with done_when and why to change its criteria")
	}
	old, listed, err := s.sessionNow(ctx, lead.MachineID, lead.SessionID)
	if err != nil {
		return nil, fmt.Errorf("could not verify the current leader's turn: %w", err)
	}
	if !listed || old.SessionID != lead.SessionID {
		return nil, errors.New("the current leader is not listed on its computer; verify its session before replacing it")
	}
	if err := membership.CheckRest(old); err != nil {
		return nil, err
	}
	replacement := TodoAgent{MachineID: am.ID, SessionID: c.SessionID, Title: c.Title, Cwd: c.Cwd,
		Agent: c.Agent, Source: "manual", LinkedAt: time.Now().UTC()}
	t, err := s.replaceLeaderLink(ctx, root, lead, replacement)
	if err != nil {
		return nil, err
	}
	s.supervise.stalls.InvalidateLive(t.ID, false)
	s.leaderLinksChanged(ctx, true)
	s.todosChanged(ctx)
	s.settleMemberSignals(ctx, t)
	if t.SupervisorChoice != "" { // the supervisor Agent it had is gone, and this conversation supervises the new Agent
		if err := s.chooseSupervisor(ctx, t.ID, taskleader.ByMain, self); err != nil {
			s.logf("task %s: supervised by %s after its leader was replaced: %v", t.ID, short(self), err)
		}
	}
	return &handedTask{todo: t, self: self, supervisor: self,
		replacement: true, run: SessionRef{MachineID: am.ID, SessionID: c.SessionID}}, nil
}

// replaceLeaderLink commits the ownership swap before the new Agent receives its first instruction.
func (s *Service) replaceLeaderLink(ctx context.Context, root Todo, lead, next TodoAgent) (Todo, error) {
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	s.supervise.writeMu.Lock()
	defer s.supervise.writeMu.Unlock()
	t, ok := s.todoNow(root.ID)
	i, err := membership.Replacement(todoMembers(t), leaderRef(lead.MachineID, lead.SessionID))
	if !ok || err != nil || t.DoneAt != nil || t.Agents[i].Source != lead.Source || t.Agents[i].SessionID != lead.SessionID ||
		t.Supervision == nil || t.Supervision.Supervisor != root.Supervision.Supervisor || t.Supervision.State != root.Supervision.State {
		return Todo{}, db.ErrTodoLeaderChanged
	}
	if len(s.leaderWorkers(t)) != 0 {
		return Todo{}, errors.New("the leader has delegated workers; resolve their assignments before replacing it")
	}
	if _, assigned := s.openTodoOfAgent(next.MachineID, next.SessionID); assigned {
		return Todo{}, db.ErrTodoAgentAssigned
	}
	todoRead := s.todos.Read()
	for _, child := range todoRead.Entries() {
		if child.PartOf == t.ID {
			todoRead.Close()
			return Todo{}, errors.New("the to-do has child to-dos; resolve their assignments before replacing the leader")
		}
	}
	todoRead.Close()
	preserveQuestion := t.Supervision.Escalation.OwnerReworkQuestion()
	if st := s.todoDB(); st != nil {
		swap, ok := st.(interface {
			ReplaceTodoLeader(context.Context, string, string, string, string, bool, db.TodoAgentRow, db.TodoAgentRow) error
		})
		if !ok {
			return Todo{}, errors.New("the to-do store does not support replacing a leader")
		}
		if err := swap.ReplaceTodoLeader(ctx, t.ID, t.Supervision.Supervisor, t.Supervision.State, supervision.ResumedState(t.Supervision.Round), preserveQuestion, db.TodoAgentRow{MachineID: lead.MachineID, SessionID: lead.SessionID, Source: lead.Source},
			db.TodoAgentRow{MachineID: next.MachineID, SessionID: next.SessionID, Title: next.Title, Cwd: next.Cwd,
				Agent: next.Agent, Source: next.Source, LinkedAt: next.LinkedAt}); err != nil {
			return Todo{}, err
		}
	}
	todoEdit := s.todos.Edit()
	defer todoEdit.Close()
	for _, item := range todoEdit.Entries() {
		for i, a := range item.Agents {
			if a.MachineID == next.MachineID && a.SessionID == next.SessionID && a.ReleasedAt == nil ||
				item.ID == t.ID && a.MachineID == lead.MachineID && a.SessionID == lead.SessionID {
				item.Agents[i].ReleasedAt = &next.LinkedAt
			}
		}
	}
	item := todoEdit.Item(t.ID)
	item.Agents = slices.DeleteFunc(item.Agents, func(a TodoAgent) bool { return a.MachineID == next.MachineID && a.SessionID == next.SessionID })
	item.Agents = append(item.Agents, next)
	item.UpdatedAt = next.LinkedAt
	item.Supervision.SupervisorSource, item.Supervision.Above, item.Supervision.UpdatedAt = autosupervise.Explicit, "", next.LinkedAt
	if !preserveQuestion {
		item.Supervision.Escalation = nil
	}
	item.Supervision.State, item.Supervision.PendingSince = supervision.ResumedState(item.Supervision.Round), nil
	todoEdit.DeactivateAgent([2]string{lead.MachineID, lead.SessionID})
	todoEdit.ActivateAgent([2]string{next.MachineID, next.SessionID}, t.ID)
	return copyTodoLocked(item), nil
}

// leaderTask is the open task agent machine/session leads, with the agent's own row; false for any other agent.
func (s *Service) leaderTask(ctx context.Context, machine, session string) (Todo, TodoAgent, bool) {
	if session == "" {
		return Todo{}, TodoAgent{}, false
	}
	machine = s.canonical(machine)
	if s.ensureTodosLoaded(ctx) != nil {
		return Todo{}, TodoAgent{}, false
	}
	t, ok := s.openTodoOfAgent(machine, session)
	if !ok || t.Cancelled() {
		return Todo{}, TodoAgent{}, false
	}
	for _, a := range t.Agents {
		if a.MachineID == machine && a.SessionID == session && a.Active() && a.Source == sourceLeader {
			return t, a, true
		}
	}
	return Todo{}, TodoAgent{}, false
}

// taskOfAny is taskOf plus the tasks whose agent is released or dismissed: a leader whose agent was replaced still has
// its own task and its supervisor above it, so what could not be delivered can be escalated there.
func (s *Service) taskOfAny(ctx context.Context, mid, sid string) (Todo, bool) {
	if t, ok := s.taskOf(ctx, mid, sid); ok {
		return t, true
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if t.Origin == "" && t.Supervision == nil || t.DoneAt != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == mid && a.SessionID == sid {
				return copyTodoLocked(t), true
			}
		}
	}
	return Todo{}, false
}

// isLeaderSession: machine/session is a task leader's agent, whatever the state of its row. Both are needed: a session id
// alone is not unique across computers.
func (s *Service) isLeaderSession(machine, sid string) bool {
	if sid == "" {
		return false
	}
	machine = s.canonical(machine)
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		for _, a := range t.Agents {
			if a.MachineID == machine && a.SessionID == sid && a.Source == sourceLeader {
				return true
			}
		}
	}
	return false
}

// agentSupervised: task t's supervisor is a task leader's agent, not a conversation.
func (s *Service) agentSupervised(t Todo) bool {
	if t.Supervision == nil || t.Supervision.Supervisor == "" {
		return false
	}
	return s.isLeaderRef(t.Supervision.Supervisor)
}

// leaderRef names a task leader's agent as a worker's ledger supervisor and to-do origin: machine and session together,
// since a session id alone is not unique across computers. It is no conversation id (conversations have none with a "/").
func leaderRef(machine, session string) string { return machine + "/" + session }

// parseLeaderRef is the machine and session a leaderRef names.
func parseLeaderRef(ref string) (machine, session string, ok bool) {
	machine, session, ok = strings.Cut(ref, "/")
	return machine, session, ok && machine != "" && session != ""
}

// isLeaderRef: ref names a task leader's agent.
func (s *Service) isLeaderRef(ref string) bool {
	m, sid, ok := parseLeaderRef(ref)
	return ok && s.isLeaderSession(m, sid)
}

// leaderSupervisor is the leader agent that supervises task t now: the session its ledger names while that is the
// agent of an open leader task, else the current agent of the leader task its worker's row says it belongs to (a leader
// started again has a new session). supervised says t's supervisor is a leader agent at all; ok that it can be reached.
func (s *Service) leaderSupervisor(t Todo) (lead TodoAgent, supervised, ok bool) {
	if !s.agentSupervised(t) {
		return TodoAgent{}, false, false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	open := func(l *Todo) bool { return l != nil && l.DoneAt == nil && !l.Cancelled() }
	machine, supSession, _ := parseLeaderRef(t.Supervision.Supervisor)
	machine = s.canonical(machine)
	// anyMachine: the fallback by the leader task's link takes its current agent wherever it runs now (a flexible leader
	// started again on another computer); the ledger's own session is matched on its computer.
	pick := func(l *Todo, sid string, anyMachine bool) {
		for _, a := range l.Agents {
			if (anyMachine || a.MachineID == machine) && a.Active() && a.Source == sourceLeader && (sid == "" || a.SessionID == sid) && (!ok || a.LinkedAt.After(lead.LinkedAt)) {
				lead, ok = a, true
			}
		}
	}
	for _, l := range todoRead.Entries() {
		if open(l) {
			pick(l, supSession, false)
		}
	}
	if ok {
		return lead, true, true
	}
	for _, a := range t.Agents {
		if a.Source == sourceWorker && a.Via != "" && open(todoRead.Item(a.Via)) {
			pick(todoRead.Item(a.Via), "", true)
		}
	}
	return lead, true, ok
}

func leaderToolList() []proto.Tool { return sessioncap.SupervisorProfile().Tools() }

// runtimeLeaderTools supplies plugin registration schemas and checks individual sessions at tool activation.
func (s *Service) runtimeLeaderTools(ctx context.Context, machine, session string, guestHint bool) []proto.Tool {
	if s.isWorkMachine(machine) || guestHint {
		return nil
	}
	if session != "" {
		if _, guest, err := s.guestOf(ctx, machine, session); err != nil || guest {
			return nil
		}
		if _, _, ok := s.leaderTask(ctx, machine, session); !ok {
			return nil
		}
	}
	policy := sessioncap.Builtin(sessioncap.Supervisor, nil)
	rules, _, err := s.ownerPolicy(ctx)
	if err != nil {
		return nil
	}
	policy = policy.Under(rules.For(sessioncap.KindSupervisor))
	registry, err := s.sourceToolRegistry(ctx, nil, nil, policy)
	if err != nil {
		return nil
	}
	tools := registry.Catalog(toolreg.Session{Policy: policy, Knowledge: s.knowledge.Mounted()}, nil)
	return s.withToolLoading(ctx, registry, tools, policy, sessioncap.KindSupervisor)
}

// ---- supervision messages ----

// leaderAbove is the task whose agent supervises worker task t, with that agent's session (the ledger's), ok when t is
// leader-supervised at all. It works for a released or dismissed leader too: what could not be delivered still has a
// conversation above it to go to.
func (s *Service) leaderAbove(t Todo) (lead Todo, session string, ok bool) {
	if !s.agentSupervised(t) {
		return Todo{}, "", false
	}
	machine, sid, _ := parseLeaderRef(t.Supervision.Supervisor)
	machine = s.canonical(machine)
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, l := range todoRead.Entries() {
		for _, a := range l.Agents {
			if a.MachineID == machine && a.SessionID == sid && a.Source == sourceLeader {
				return copyTodoLocked(l), sid, true
			}
		}
	}
	return Todo{}, sid, true
}

// supervisorAboveTask is the conversation above worker task t's leader: the conversation that supervises the leader's own
// task, else the main conversation; "" with neither. It does not need the leader's task to be open: a closed leader's
// workers go to this conversation (rehomeLeaderlessWorkers).
func (s *Service) supervisorAboveTask(ctx context.Context, t Todo) (up, leaderSession string) {
	lead, sid, ok := s.leaderAbove(t)
	if !ok {
		return "", ""
	}
	return s.conversationAbove(ctx, lead), sid
}

// escalateLeaderSignal is signal g about a worker whose leader agent is unreachable, as a decision for the conversation
// above that leader: it names the worker (so that conversation can review it directly) and says the leader could not be
// reached, with what the signal said. Todo "" when there is no conversation above it, in which case the caller leaves
// the signal for another try.
func (s *Service) escalateLeaderSignal(ctx context.Context, g superviseSignal) superviseSignal {
	t, ok := s.todoNow(g.Todo)
	if !ok {
		return superviseSignal{}
	}
	up, sid := s.supervisorAboveTask(ctx, t)
	if lead, own := todoSupervisorAgent(t); up == "" && own && t.Supervision != nil && !s.isLeaderRef(t.Supervision.Supervisor) {
		up, sid = t.Supervision.Supervisor, lead.SessionID // the supervisor's own to-do: its own supervisor decides
	}
	if up == "" && s.agentSupervised(t) { // no leader task above it: the conversation above decides
		_, sid, _ = parseLeaderRef(t.Supervision.Supervisor)
		up = s.conversationAbove(ctx, t)
	}
	if up == "" {
		s.logf("supervise: %s of task %s: its task leader %s is unreachable and nothing is above it; trying again later", g.Kind, g.Todo, short(sid))
		return superviseSignal{}
	}
	return superviseSignal(supervision.UnreachableLeaderSignal(supervision.Signal(g), up, sid))
}

// reportToOrigin routes to the current supervisor's conversation above and fences new questions against terminal reviews
// and against the supervisor's own closeout while it awaits Main: that question would block the acceptance it asks for.
func (s *Service) reportToOrigin(ctx context.Context, machine, session, todo, kind, body string, evidence []string, now time.Time) (string, error) {
	return s.supervisionFlow.ReportToOrigin(ctx, machine, session, todo, kind, body, evidence, now)
}

type supervisionLeaderReports struct{ s *Service }

func (h supervisionLeaderReports) ReportRoute(ctx context.Context, machine, session, kind, todo string) (supervision.LeaderReportRoute, error) {
	s := h.s
	t, lead, ok := s.leaderTask(ctx, machine, session)
	if ok {
		var err error
		if t, err = s.reportedTodo(ctx, t, lead, kind, strings.TrimSpace(todo)); err != nil {
			return supervision.LeaderReportRoute{}, err
		}
	}
	to := s.conversationAbove(ctx, t)
	if !ok || to == "" || s.reporterStopped(ctx, to) {
		return supervision.LeaderReportRoute{}, errors.New("your task has no available conversation above it for review")
	}
	r := supervision.LeaderReportRoute{Task: t.ID, Conversation: to, Machine: lead.MachineID, Session: lead.SessionID, LinkedAt: lead.LinkedAt}
	if p := t.Supervision.Parking(); p != nil {
		r.ParkReviewer = p.Reviewer
	}
	return r, nil
}

// reportedTodo is the to-do a report of supervisor Agent lead, on the seat of to-do seat, is about. A question or block
// holds that to-do until it is answered, so one that supervises several has to name it.
func (s *Service) reportedTodo(ctx context.Context, seat Todo, lead TodoAgent, kind, id string) (Todo, error) {
	ref := leaderRef(lead.MachineID, lead.SessionID)
	list := s.openTodos(ctx, func(t *Todo) bool { return supervisorOf(*t) == ref })
	switch i := slices.IndexFunc(list, func(t Todo) bool { return t.ID == id }); {
	case i >= 0:
		return list[i], nil
	case id == seat.ID, id == "" && (kind == upReportProgress || len(list) == 0):
		return seat, nil
	case id != "":
		return Todo{}, errLeaderScope
	case len(list) == 1:
		return list[0], nil
	}
	ids := make([]string, len(list))
	for i, t := range list {
		ids[i] = t.ID
	}
	return Todo{}, fmt.Errorf("todo_id: you supervise %d open to-dos, so say which one this %s is about (%s), or %s for all of it. The others go on meanwhile",
		len(list), kind, strings.Join(ids, ", "), seat.ID)
}

func (h supervisionLeaderReports) AllowReport(machine, session string, at time.Time) bool {
	return h.s.upReports.allow(machine, session, at)
}

func (h supervisionLeaderReports) RecordProgress(ctx context.Context, task, kind, body string, at time.Time) {
	h.s.noteProgress(ctx, task, TaskProgress{Kind: kind, Text: clip(oneLine(body), 200), Detail: body, At: at})
}

func (h supervisionLeaderReports) OpenEscalation(ctx context.Context, r supervision.LeaderReportRoute, e supervision.Escalation, note string) error {
	s := h.s
	var fenced error
	var reviewed Todo
	_, written, err := s.updateSupervisionGuarded(ctx, r.Task, func(current Todo) bool {
		_, a, on := s.leaderTask(ctx, r.Machine, r.Session)
		if q, _ := openTodoEscalation(current); q != nil && q.ReworkRound != 0 {
			fenced = fmt.Errorf("task %s already has a rework question waiting for an answer", r.Task)
			return false
		}
		fenced = supervision.FenceQuestion(r.Task, &e, current.AwaitingMain(), current.Supervision.LastReview())
		seat, _ := todoSupervisorAgent(current)
		if fenced != nil || !on || !a.LinkedAt.Equal(r.LinkedAt) || current.DoneAt != nil ||
			supervisorOf(current) != leaderRef(r.Machine, r.Session) && seat.SessionID != a.SessionID {
			return false
		}
		reviewed = current
		return true
	}, func(v *Supervision) bool {
		v.Escalation = &e
		return true
	})
	if err != nil {
		return err
	}
	if !written {
		return cmp.Or(fenced, errLeaderScope)
	}
	s.superviseNote(ctx, reviewed, BriefEvent{By: e.From, Act: uplink.ActEscalate, Change: note, Why: e.Kind})
	s.noteVerdictTurn(reviewed.ID, r.Session, e.Kind, s.verdictTurn(reviewed, r.Session))
	return nil
}

func (h supervisionLeaderReports) QueueReport(g supervision.Signal) {
	h.s.signal(superviseSignal(g))
}

// openTodoEscalation is the open question t's supervisor Agent raised about it, and who asked (Todo.OpenQuestion).
func openTodoEscalation(t Todo) (*supervision.Escalation, string) { return t.OpenQuestion() }

// openQuestions are the to-dos with an open question of their supervisor Agent: t, and t's parts.
func (s *Service) openQuestions(ctx context.Context, t Todo) []Todo {
	rows := s.openTodos(ctx, func(o *Todo) bool {
		q, _ := o.OpenQuestion()
		return q != nil
	})
	return slices.DeleteFunc(rows, func(o Todo) bool { return o.ID != t.ID && !slices.Contains(s.ancestorsOf(o), t.ID) })
}

// mainAdvancedTask ends the question open about t once the conversation it went to acted on t.
func (s *Service) mainAdvancedTask(ctx context.Context, self string, t Todo, at time.Time) {
	if s.canAnswerEscalation(ctx, self, t) {
		s.endEscalation(ctx, t.ID, at)
	}
}

func (s *Service) canAnswerEscalation(ctx context.Context, self string, t Todo) bool {
	if e, _ := openTodoEscalation(t); e != nil && e.ReworkRound != 0 {
		return supervision.CanAnswerRework(e, self, s.settings(ctx).Main)
	}
	return (s.isMain(ctx, self) || s.ownsTodo(ctx, self, t, false)) && s.conversationAbove(ctx, t) == self
}

// askedBy are the open to-dos Agent ref ("machine/session") has a question open about: the one it sits on, or subtasks
// it supervises from the seat above them (Todo.OpenQuestion).
func (s *Service) askedBy(ctx context.Context, ref string) []Todo {
	return s.openTodos(ctx, func(t *Todo) bool { q, from := t.OpenQuestion(); return q != nil && from == ref })
}

// mainAnswered settles ordinary reports the reply names, or all those of this supervisor when it names none.
func (s *Service) mainAnswered(ctx context.Context, a ownerfence.Action, ref, text string) {
	asked := s.askedBy(ctx, ref)
	if named := slices.DeleteFunc(slices.Clone(asked), func(t Todo) bool { return !strings.Contains(text, t.ID) }); len(named) > 0 {
		asked = named
	}
	for _, t := range asked {
		e := t.Supervision.Escalation
		if e.ReworkRound != 0 || e.At.After(a.StartedAt) || !s.canAnswerEscalation(ctx, a.Supervisor.Session, t) {
			continue
		}
		id := supervision.EventIdentity(supervision.Signal{Todo: t.ID, Kind: sigWorkerInput, Machine: a.Target.Machine, Session: a.Target.Session, At: e.At})
		reply := reportReply(a.Supervisor.Session, ref, id, cmp.Or(e.Body, e.Text), text)
		_, changed, err := s.updateSupervisionGuarded(ctx, t.ID, func(current Todo) bool {
			q, from := current.OpenQuestion()
			return from == ref && q.ReworkRound == 0 && q.At.Equal(e.At) && current.Origin == t.Origin &&
				supervisorOf(current) == supervisorOf(t) && current.Supervision.Above == t.Supervision.Above
		}, func(v *Supervision) bool {
			v.Escalation = nil
			reply.keep(&v.Control)
			return true
		})
		if err != nil {
			s.logf("task %s: answer escalation: %v", t.ID, err)
		} else if changed {
			s.supervisorDecisions(ctx, t.ID, reply)
		}
	}
}

// escalationAnswered ends the questions of supervisor Agent machine/session: what came into its session answers them.
func (s *Service) escalationAnswered(ctx context.Context, machine, session string, at time.Time) {
	for _, t := range s.askedBy(ctx, leaderRef(s.canonical(machine), session)) {
		s.endEscalation(ctx, t.ID, at)
	}
}

func (s *Service) endEscalation(ctx context.Context, id string, at time.Time) {
	if t, ok := s.todoNow(id); ok && t.Supervision != nil && t.Supervision.Escalation != nil {
		_, changed, err := s.updateSupervision(ctx, id, func(v *Supervision) bool {
			if v.Escalation == nil || v.Escalation.ReworkRound != 0 || v.Escalation.At.After(at) {
				return false
			}
			v.Escalation = nil
			return true
		})
		if err != nil {
			s.logf("task %s: escalation answered: %v", id, err)
		} else if changed {
			s.todosChanged(ctx)
		}
	}
}

// supervisorRoute applies the same signal policy to a supervised to-do and its workers.
func (s *Service) supervisorRoute(g superviseSignal) (lead TodoAgent, dest taskleader.Destination, ok bool) {
	t, found := s.todoNow(g.Todo)
	if g.SupervisorUp || !found || t.DoneAt != nil {
		return TodoAgent{}, "", false
	}
	dest = signalRoute(g)
	if g.Kind == sigParentCloseout && !s.agentSupervised(t) { // a request with nothing of its own to check
		dest = taskleader.ToMain
	}
	lead, attached := todoSupervisorAgent(t)
	if !attached && s.agentSupervised(t) {
		lead, _, ok = s.leaderSupervisor(t)
		attached = dest == taskleader.Absorbed || ok && dest == taskleader.ToSupervisor
	}
	if attached {
		if s.selfWorkerSignal(g, lead) {
			// An orphan observation belongs to the dispatcher above the lost leader.
			if g.FaultKind == "session_gone" {
				return lead, taskleader.ToMain, true
			}
			dest = taskleader.Absorbed
		}
		return lead, dest, true
	}
	if g.Kind == sigTodoReady && (t.Supervision == nil || !s.agentSupervised(t)) {
		for _, id := range s.ancestorsOf(t) {
			root, _ := s.todoNow(id)
			if !s.leaderOpen(root) {
				break
			}
			if lead, ok = todoSupervisorAgent(root); ok {
				return lead, taskleader.ToMain, true
			}
		}
	}
	return TodoAgent{}, "", false
}

// leaderRoute resolves the recipient of a supervisor signal or explicit card rung. The caller escalates if the
// supervisor cannot be reached. Signals for the conversation above use digestTo.
func (s *Service) leaderRoute(g superviseSignal) (lead TodoAgent, handled, reachable bool) {
	if g.To != "" && !s.isLeaderRef(g.To) { // a ledger that names the supervisor Agent stamps its reference as To
		return TodoAgent{}, false, false
	}
	t, ok := s.todoNow(g.Todo)
	rung := nativeWorkerQuestion(g) // a card's rung is the supervisor's whatever kind of to-do the card is on
	if !ok || !rung && (isMemberSupervised(t) || signalRoute(g) != taskleader.ToSupervisor) {
		// what the supervisor does not judge goes to the conversation above (digestTo)
		return TodoAgent{}, false, false
	}
	lead, handled, reachable = s.leaderSupervisor(t)
	if reachable && (s.selfWorkerSignal(g, lead) || g.To != "" && g.To != leaderRef(lead.MachineID, lead.SessionID)) {
		return TodoAgent{}, false, false
	}
	return lead, handled, reachable
}

// deliverToLeaderAgent puts the signals list of its workers into leader agent lead's session as supervision messages
// (agents/worker_supervise), deduplicated as a conversation's are; now is when sendDigest took it. True when one went
// in. session.send queues behind a running turn and resumes a closed agent, so nothing is queued here. An offline
// resume completes in the background.
func (s *Service) deliverToLeaderAgent(ctx context.Context, lead TodoAgent, list []superviseSignal, web string, now time.Time) bool {
	delivered := false
	for _, message := range supervision.Messages(list, leaderRef(lead.MachineID, lead.SessionID)) {
		delivered = s.deliverSupervisorMessage(ctx, lead, message, web, now) || delivered
	}
	return delivered
}

// deliverSupervisorMessage sends lead one message, for the signals of list that are still news. One path for every
// outcome: a confirmed message leaves the outbox; an agent that has stopped for good hands its signals to the
// conversation above it at once; anything else goes back to the outbox, to be rendered afresh and sent under the same
// message id later (supervision.Delivery). Nobody else is told of that: the stall watch tells Main, once, when it lasts.
func (s *Service) deliverSupervisorMessage(ctx context.Context, lead TodoAgent, list []superviseSignal, web string, now time.Time) bool {
	ref, urgent := leaderRef(lead.MachineID, lead.SessionID), s.superviseTimings().urgent
	s.supervise.mu.Lock()
	held := s.supervise.HeldUntilLocked(ref)
	s.supervise.mu.Unlock()
	if held.After(now) { // a message to it failed a moment ago: this one waits with it
		s.returnToOutbox(list, ref, now, held)
		return false
	}
	own := ""
	if lt, ok := s.leaderTaskOf(ctx, lead); ok && !isMemberSupervised(lt) {
		own = lt.ID
	}
	ready := supervision.SelectDigest(s.supervisionFlow, list, own, true, func(g superviseSignal) (prompts.SuperviseEntry, bool, bool) {
		// The binding may have changed since routing, including on outbox replay.
		if s.selfWorkerSignal(g, lead) {
			return prompts.SuperviseEntry{}, false, false
		}
		return s.digestEntryChecked(ctx, g, web)
	})
	if len(ready.Retry) > 0 {
		s.restoreDigest(ready.Retry)
	}
	if len(ready.Moot) > 0 {
		s.clearSent(ready.Moot)
		s.ackSupervisePending(ready.Moot)
		s.turnsTold(ctx, ready.Moot)
	}
	entries, kept := ready.Entries, ready.Kept
	if len(entries) == 0 {
		return false
	}
	session, listed, err := s.sessionNow(ctx, lead.MachineID, lead.SessionID)
	if err == nil && listed && !session.Archived {
		s.autoGate().Seen(ref)
	} else if inventory, ok := s.physicalDevices().(interface {
		SessionInventoryCurrent(string, time.Duration) bool
	}); err == nil &&
		(listed && session.Archived || ok && inventory.SessionInventoryCurrent(lead.MachineID, orphanReconnectWait) &&
			s.autoGate().Missed(ref) >= autosupervise.UnlistedMost) {
		s.supervisorGone(ctx, ref, session.Archived)
	}
	if err != nil || !listed || session.Archived {
		s.logf("supervise: task leader %s is not listed; trying again", short(lead.SessionID))
		s.returnToOutbox(kept, ref, now, now.Add(urgent))
		return false
	}
	s.identifyQuietTurns(ctx, entries, kept)
	before := kept
	entries, kept, release, err := s.reserveSupervisionDelivery(s.supervisorRunContext(ctx, lead, kept), entries, kept, now, supervision.LeaderDelivery)
	if err != nil {
		s.logf("supervise: deduplication unavailable; retrying: %v", err)
		s.restoreDigest(kept)
		return false
	}
	if covered := slices.DeleteFunc(slices.Clone(before), func(g superviseSignal) bool {
		return slices.ContainsFunc(kept, func(k superviseSignal) bool { return k.id() == g.id() && k.Key == g.Key })
	}); len(covered) > 0 { // it was told these within the deduplication window
		s.ackSupervisePending(covered)
		s.wakesTold(ctx, covered)
		s.turnsTold(ctx, covered)
	}
	if len(entries) == 0 {
		return false
	}
	if kept, err = s.nameMessage(ctx, lead, kept, now); err != nil {
		release()
		s.logf("supervise: %d signal(s) for task leader %s are not saved under their message; trying again: %v", len(kept), short(lead.SessionID), err)
		s.returnToOutbox(kept, ref, now, now.Add(urgent))
		return false
	}
	ordered := s.withSpecNotices(digestfmt.Sorted(slices.Clone(entries)), ref)
	receipt := s.supervise.seenRules.Prepare(ref, ordered)
	text := prompts.RenderWorkerSuperviseIn(ordered, s.replyLang(ctx, s.hello(ctx).Locale))
	settle := func(ctx context.Context, err error) bool { // dedupMu held
		release()
		if err == nil {
			// A retry may only have found an earlier try there: that text was another, and its reader may have lost it since.
			if kept[0].Delivery.Tries == 1 {
				s.supervise.seenRules.Confirm(receipt)
			}
			s.supervisorTold(ctx, lead, entries, kept)
			return true
		}
		s.logf("supervise: %d signal(s) for task leader %s: %v", len(kept), short(lead.SessionID), err)
		wait := kept[0].Delivery.RetryAfter(urgent)
		switch {
		case refusedWith(err, proto.CodeAgentStopped):
			if s.supervisorGone(ctx, ref, false) { // its to-dos, and their signals, went back to the conversation above
				s.restoreDigest(kept)
				return false
			}
			if kept = s.passUp(ctx, kept); len(kept) == 0 {
				return false
			}
		case nodeDelivered(err) == "none": // nothing was typed: asking again costs nothing
			wait = urgent
		}
		at := time.Now()
		s.returnToOutbox(kept, ref, at, at.Add(wait))
		return false
	}
	if session.Status == proto.StatusOffline {
		go func() {
			ctx := context.WithoutCancel(ctx)
			err := s.sendToLeader(ctx, lead, text, kept, leaderResumeWait)
			s.supervise.dedupMu.Lock()
			defer s.supervise.dedupMu.Unlock()
			settle(ctx, err)
		}()
		return false
	}
	return settle(ctx, s.sendToLeader(ctx, lead, text, kept, 90*time.Second))
}

// returnToOutbox puts signals back to be told supervisor Agent ref from at on, as a part of the message they were in.
func (s *Service) returnToOutbox(signals []superviseSignal, ref string, now, at time.Time) {
	back := slices.Clone(signals)
	for i, g := range back {
		waits := supervision.DeliveryTo(supervision.Signal(g), ref, now)
		waits.Next = at
		back[i].Delivery, back[i].NotBefore = &waits, at
	}
	s.restoreDigest(back)
}

// nameMessage counts a try of the message that carries signals to lead, and saves its identity with each of them in the
// outbox before it goes: its first try names it.
func (s *Service) nameMessage(ctx context.Context, lead TodoAgent, signals []superviseSignal, now time.Time) ([]superviseSignal, error) {
	id, named := supervision.DeliveryID(s.supervisorRunContext(ctx, lead, signals)), slices.Clone(signals)
	for i, g := range named {
		d := supervision.DeliveryTo(supervision.Signal(g), leaderRef(lead.MachineID, lead.SessionID), now)
		d.ID, d.Tries, d.Next = id, d.Tries+1, time.Time{}
		named[i].Delivery, named[i].NotBefore = &d, time.Time{}
	}
	return named, s.saveSupervisePending(func(pending map[string]superviseSignal) {
		for _, g := range named {
			if cur, ok := pending[g.id()]; ok && cur.Key == g.Key {
				cur.Delivery, cur.NotBefore = g.Delivery, g.NotBefore
				pending[g.id()] = cur
			}
		}
	})
}

// passUp turns signals a stopped supervisor Agent will not take into decisions for the conversation above it, in the
// outbox places they had, and returns those with nobody above.
func (s *Service) passUp(ctx context.Context, signals []superviseSignal) (left []superviseSignal) {
	for _, g := range signals {
		up := s.escalateLeaderSignal(ctx, g)
		if up.Todo == "" {
			left = append(left, g)
			continue
		}
		s.queueSignalReplacing(&g, up)
		s.ackSupervisePending([]superviseSignal{g})
		s.turnsTold(ctx, []superviseSignal{g})
	}
	return left
}

// Bound the extra transcript check across the digest. If the input cannot be
// identified, ordinary occurrence deduplication still applies.
func (s *Service) identifyQuietTurns(ctx context.Context, entries []prompts.SuperviseEntry, list []superviseSignal) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for i, g := range list {
		list[i].QuietKey = ""
		if g.SupervisorUp || g.Handoff || g.EarlyReport || g.Calls != 0 || g.ReportSaid != "" || len(g.Evidence) != 0 ||
			g.Session == "" || g.Kind != sigWorkerStopped && !(g.Kind == sigWorkerFault && g.FaultKind == "turn_error") {
			continue
		}
		t, ok := s.todoNow(g.Todo)
		if !ok || t.Supervision == nil {
			continue
		}
		if items, read := s.lastTurnItems(ctx, g.Machine, g.Session); read {
			v := t.Supervision
			list[i].QuietKey = supervision.QuietWorkerKey(items, entries[i], v.Epoch(t), v.State, v.LastReview())
		}
	}
}

func (s *Service) confirmQuietTurns(ctx context.Context, sent []superviseSignal) {
	var quiet []superviseSignal
	for _, g := range sent {
		if g.QuietKey != "" {
			quiet = append(quiet, g)
		}
	}
	if len(quiet) != 0 {
		s.supervisionFlow.ConfirmDigest(ctx, deliverySignals(quiet), nil)
	}
}

// sendToLeader sends text, the message signals are named with, keeping the source permissions they were raised with.
func (s *Service) sendToLeader(ctx context.Context, lead TodoAgent, text string, signals []superviseSignal, wait time.Duration) error {
	ctx = s.supervisorRunContext(supervisionSourceContext(ctx, signals), lead, signals)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	params := sendParams(lead.SessionID, text, false)
	if s.hasTaskDriver(lead.MachineID) {
		if root, ok := s.leaderTaskOf(ctx, lead); ok && root.Supervision != nil {
			params["supervisor_epoch"] = root.Supervision.Revision
		}
	}
	params["client_msg_id"] = supervision.DeliveryID(ctx)
	send := supervision.DeliverWithReceipt
	if len(signals) > 0 && signals[0].Delivery != nil && signals[0].Delivery.Tries > 1 {
		send = supervision.Redeliver
	}
	return send(ctx, s.sessionDriver(lead.MachineID), DeviceSessionSend, params)
}

// supervisorTold records the confirmed message that carried signals, rendered as entries, to lead; dedupMu is held.
func (s *Service) supervisorTold(ctx context.Context, lead TodoAgent, entries []prompts.SuperviseEntry, signals []superviseSignal) {
	if _, _, _, err := s.reserveSupervision(s.supervisorRunContext(ctx, lead, signals), entries, signals, time.Now()); err != nil {
		s.logf("supervise: task leader %s took the message; deduplication not recorded: %v", short(lead.SessionID), err)
	}
	s.confirmQuietTurns(ctx, signals)
	s.ackSupervisePending(signals)
	s.consumeDueChecks(ctx, signals)
	s.wakesTold(ctx, signals)
	s.turnsTold(ctx, signals)
	s.supervise.mu.Lock()
	s.supervise.ToldRecipient(leaderRef(lead.MachineID, lead.SessionID), time.Now())
	s.supervise.mu.Unlock()
	s.logf("supervise: %d signal(s) to task leader %s", len(signals), short(lead.SessionID))
}

func (s *Service) supervisorRunContext(ctx context.Context, lead TodoAgent, signals []superviseSignal) context.Context {
	binding := leaderRef(lead.MachineID, lead.SessionID)
	receipts := make(map[string][]supervision.DeliveryReceipt)
	for _, signal := range signals {
		if task, ok := s.todoNow(signal.Todo); ok {
			revision := 0
			if task.Supervision != nil {
				revision = task.Supervision.Revision
			}
			receipt := supervision.Receipt(supervision.Signal(signal), binding, revision)
			receipt.DeliveryID = cmp.Or(supervision.DeliveryTo(supervision.Signal(signal), binding, time.Time{}).ID, receipt.DeliveryID)
			receipts[task.ID] = append(receipts[task.ID], receipt)
		}
	}
	return supervision.WithDelivery(supervision.WithRunTargets(ctx, s.runTargets(signals, binding)), receipts)
}

// ---- the leader's task_review ----

// leaderTaskReview is task_review called by agent machine/session through its MCP server: only for a task leader.
func (s *Service) leaderTaskReview(ctx context.Context, machine, session string, args json.RawMessage) proto.ToolResult {
	_, agent, ok := s.leaderTask(ctx, machine, session)
	if !ok {
		return proto.TextResult("unknown tool task_review", true)
	}
	v, err := supervision.ReadVerdict(args)
	var a reviewRequest
	if err == nil {
		a, err = reviewOf(v, time.Now())
	}
	res := ""
	if err == nil {
		res, err = s.leaderReview(ctx, agent, a)
	}
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(res, false)
}

// ---- the supervisor's scoped tools ----

// leaderScopedTool dispatches the supervisor's tools by agent machine and session. Only current supervisors can call it.
func (s *Service) leaderScopedTool(ctx context.Context, machine, session, name string, args json.RawMessage) proto.ToolResult {
	root, lead, ok := s.leaderTask(ctx, machine, session)
	if !ok {
		return proto.TextResult("unknown tool "+name, true)
	}
	if name == "todo_get" {
		fields, err := toolFields(name, args)
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		id := strings.TrimSpace(fieldString(fields, "id"))
		inTree := s.leaderSubtree(ctx, root, lead)[id]
		if !inTree && !s.leaderCanReadRelated(ctx, root, lead, id) {
			return proto.TextResult(errLeaderScope.Error(), true)
		}
		result, err := s.toolTodoGetResult(ctx, machine, session, args, inTree)
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		return result
	}
	var res string
	var err error
	switch name {
	case "agent_read":
		res, err = s.leaderAgentRead(ctx, lead, args)
	case "agent_send":
		res, err := s.leaderAgentSend(ctx, lead, args)
		return toolreg.Result(withRefusalReceipt(name, s.lang(ctx), res, err))
	case "task_plan":
		res, err := s.leaderTaskPlan(ctx, root, lead, args)
		return toolreg.Result(withRefusalReceipt(name, s.lang(ctx), res, err))
	case machineexec.Tool:
		res, err = s.leaderMachineExec(ctx, lead, args)
	case "machines_list":
		res, err = s.toolMachinesListFor(ctx, args, true)
	default:
		res, err = s.leaderSubtreeTool(ctx, root, lead, name, args)
	}
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(res, false)
}

func (s *Service) leaderTaskPlan(ctx context.Context, root Todo, lead TodoAgent, args json.RawMessage) (proto.ToolResult, error) {
	if err := s.dispatchToolGuard(ctx, lead.MachineID, lead.SessionID, "task_plan"); err != nil {
		return proto.ToolResult{}, err
	}
	wire, parent, problems := plandecode.Decode(args, prompts.Tool("task_plan").InputSchema, s.briefsOptional)
	if err := planwire.Rejected(problems); err != nil {
		return proto.ToolResult{}, err
	}
	if parent == nil {
		parent = &planwire.Parent{}
	}
	check := taskleader.ScopeInput{PartOf: parent.Ref, Group: parent.Group}
	tasks := make([]PlanTask, len(wire))
	for i, w := range wire {
		t := planTaskOf(w)
		check.Tasks = append(check.Tasks, taskleader.ScopeTask{ReuseTodo: t.ReuseTodo, After: t.After, Supersedes: t.Supersedes,
			RelatedTo: w.RelatedTo, Attachments: w.Attachments, AutoSupervisor: t.AutoSupervisor,
			Role: t.Role, Effects: t.Effects, EffectPhase: t.Phase == effectgate.PhaseEffect})
		problems = appendTaskError(problems, i, conditions.ValidateResources(t.Resources))
		tasks[i] = t
	}
	ref, err := s.checkLeaderPlanScope(ctx, root, lead, check)
	if err != nil {
		return proto.ToolResult{}, planwire.Rejected([]error{err})
	}
	scoped := &supervisorPlan{origin: root.Origin, conversation: cmp.Or(s.conversationAbove(ctx, root), root.Origin),
		caller: leaderRef(lead.MachineID, lead.SessionID), root: root.ID, explicitParent: parent.Ref != "" || parent.Group != ""}
	parent.Ref = ref
	scoped.recheck = func(ctx context.Context) error {
		current, _, active := s.leaderTask(ctx, lead.MachineID, lead.SessionID)
		if !active || current.ID != root.ID || current.Origin != root.Origin {
			return errLeaderScope
		}
		tiers := s.supervisionTiers(ctx)
		for _, task := range tasks {
			if !s.leaderAllowsTier(ctx, tiers, task.workerTier(tiers), lead) {
				return fmt.Errorf("task %q requires a different supervisor. Ask Main to dispatch it", task.Title)
			}
		}
		_, err := s.checkLeaderPlanScope(ctx, current, lead, check)
		return err
	}
	return s.planTasksWithParent(ctx, lead.MachineID, lead.SessionID, tasks, parent, scoped, problems...)
}

func (s *Service) checkLeaderPlanScope(ctx context.Context, root Todo, lead TodoAgent, check taskleader.ScopeInput) (string, error) {
	check.Root, check.RootParent = root.ID, root.PartOf
	check.Tree = s.leaderSubtree(ctx, root, lead)
	check.Open = func(id string) bool {
		t, _ := s.todoNow(id)
		return s.leaderOpen(t) && t.DoneBy != db.DoneBySuperseded
	}
	caller := leaderRef(lead.MachineID, lead.SessionID)
	check.Reusable = func(id string) bool {
		t, _ := s.todoNow(id)
		return s.supervisorMayContinue(t, root.ID, caller)
	}
	check.Tasks = slices.Clone(check.Tasks)
	for i := range check.Tasks {
		task := &check.Tasks[i]
		after := task.After
		if len(after) == 0 && task.ReuseTodo != "" {
			t, _ := s.todoNow(task.ReuseTodo)
			after = t.After
		}
		// Superseded prerequisites follow their replacements when workers start.
		task.After = append(slices.Clone(after), s.standIns("", cleanIDs(after))...)
	}
	parent, err := taskleader.ScopeCheck(check)
	if err != nil {
		return "", err
	}
	t, _ := s.todoNow(parent)
	if parent == root.ID && s.seatOf(t) != root.ID || parent != root.ID && !s.supervisorMayWrite(t, root.ID, caller) {
		return "", fmt.Errorf("part_of %s is outside your supervision seat: %w", parent, errLeaderScope)
	}
	return parent, nil
}

func (s *Service) supervisorMayWrite(t Todo, root, caller string) bool {
	return s.leaderOpen(t) && s.supervisorMayContinue(t, root, caller)
}

func (s *Service) supervisorMayContinue(t Todo, root, caller string) bool {
	supervisor := supervisorOf(t)
	return t.ID != root && (s.leaderOpen(t) || hubClosedTask(&t)) && t.DoneBy != db.DoneBySuperseded &&
		s.seatOf(t) == root && (supervisor == "" || supervisor == caller)
}

func (s *Service) resolveSupervisorPlanGroup(ctx context.Context, scoped *supervisorPlan, root, group string) (taskParent, error) {
	parent, err := s.resolveTaskGroup(ctx, scoped.origin, root, group)
	if err == nil && parent.title == "" {
		if t, _ := s.todoNow(parent.id); !s.supervisorMayWrite(t, scoped.root, scoped.caller) {
			return taskParent{}, fmt.Errorf("group %s is outside your supervision seat: %w", parent.id, errLeaderScope)
		}
	}
	return parent, err
}

// leaderSubtree uses current part-of and worker links. Before an Agent links,
// the current plan records the parent of a worker whose start is being repaired.
func (s *Service) leaderSubtree(ctx context.Context, root Todo, lead TodoAgent) taskleader.Subtree {
	ref := leaderRef(lead.MachineID, lead.SessionID)
	var unlinked []Todo
	todoRead := s.todos.Read()
	links := make([]taskleader.Link, 0, todoRead.Count())
	for _, todo := range todoRead.Entries() {
		if todo.PartOf != "" {
			links = append(links, taskleader.Link{Todo: todo.ID, Parent: todo.PartOf})
			continue
		}
		if agent, found := workerAgent(*todo); found && agent.Active() && agent.Source == sourceWorker && agent.Via != "" {
			links = append(links, taskleader.Link{Todo: todo.ID, Parent: agent.Via})
		} else if !found && todo.ID != root.ID && todo.Supervision != nil && todo.Supervision.Supervisor == ref {
			unlinked = append(unlinked, copyTodoLocked(todo))
		}
	}
	todoRead.Close()
	for _, worker := range unlinked {
		if plan, index, err := s.currentPlanAssignment(ctx, worker); err == nil {
			links = append(links, taskleader.Link{Todo: worker.ID, Parent: plan.Tasks[index].Parent})
		}
	}
	return taskleader.Descendants(root.ID, links)
}

var errLeaderScope = errors.New("This tool only reaches your own to-do and its workers.")

func (s *Service) leaderOwnsWorker(tree taskleader.Subtree, lead TodoAgent, worker Todo) bool {
	if !tree[worker.ID] {
		return false
	}
	cur, supervised, reachable := s.leaderSupervisor(worker)
	return supervised && reachable && cur.MachineID == lead.MachineID && cur.SessionID == lead.SessionID
}

func (s *Service) currentLeaderWorker(ctx context.Context, lead TodoAgent, worker Todo, agent TodoAgent) bool {
	root, _, ok := s.leaderTask(ctx, lead.MachineID, lead.SessionID)
	current, found := s.todoNow(worker.ID)
	if !ok || !found || !s.leaderOwnsWorker(s.leaderSubtree(ctx, root, lead), lead, current) {
		return false
	}
	return s.leaderWorkerLinked(worker.ID, agent)
}

func (s *Service) leaderSubtreeTool(ctx context.Context, root Todo, lead TodoAgent, name string, args json.RawMessage) (string, error) {
	self := leaderRef(lead.MachineID, lead.SessionID)
	fields, err := toolFields(name, args)
	if err != nil {
		return "", err
	}
	switch name {
	case "ask_escalate":
		id := strings.TrimSpace(fieldString(fields, "todo_id"))
		t, ok := s.todoNow(id)
		if !ok || id != root.ID && !s.leaderOwnsWorker(s.leaderSubtree(ctx, root, lead), lead, t) {
			return "", errLeaderScope
		}
		return s.escalateToolAsk(ctx, self, args, func(mid, sid string) bool {
			return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
				return a.Active() && a.Source != sourceLeader && a.SessionID == sid &&
					s.sameMachine(mid, a.MachineID) && s.currentLeaderWorker(ctx, lead, t, a)
			})
		})
	case "interaction_answer":
		return s.leaderWorkerTool(ctx, root, lead, fields)
	default:
		return "", fmt.Errorf("unknown tool %s", name)
	}
}

func (s *Service) leaderWorkerTool(ctx context.Context, root Todo, lead TodoAgent, fields map[string]json.RawMessage) (string, error) {
	match := strings.TrimSpace(fieldString(fields, "session_id"))
	if match == "" {
		return "", errLeaderScope
	}
	tree := s.leaderSubtree(ctx, root, lead)
	var candidates []agentguard.SessionMatch
	links := map[agents.Ref]struct {
		todo  Todo
		agent TodoAgent
	}{}
	for _, worker := range s.todosOf(ctx, "*") {
		if worker.DoneAt != nil || !s.leaderOwnsWorker(tree, lead, worker) {
			continue
		}
		for _, a := range worker.Agents {
			if a.Source == sourceLeader || !strings.HasPrefix(a.SessionID, match) || !s.leaderWorkerLinked(worker.ID, a) {
				continue
			}
			if row, ok := s.agentSession(ctx, a.MachineID, a.SessionID); ok && agentguard.SessionVisible(row) {
				candidates = append(candidates, agentguard.SessionMatch{Machine: Device{ID: a.MachineID}, Session: row})
				links[agents.Ref{Machine: a.MachineID, Session: a.SessionID}] = struct {
					todo  Todo
					agent TodoAgent
				}{worker, a}
			}
		}
	}
	if len(candidates) == 0 {
		return "", errLeaderScope
	}
	resolved, err := agentguard.ResolveSession(match, candidates)
	if err != nil {
		return "", err
	}
	link := links[agents.Ref{Machine: resolved.Machine.ID, Session: resolved.Session.SessionID}]
	answer := interactionAnswer{SessionID: resolved.Session.SessionID, InteractionID: fieldString(fields, "interaction_id"),
		Answers: fields["answers"], Reason: fieldString(fields, "reason")}
	ctx = ownerfence.WithObserver(ctx, s.ownerInputRef(lead.MachineID, lead.SessionID))
	return s.answerToolInteraction(ctx, leaderRef(lead.MachineID, lead.SessionID), answer, resolved.Machine.ID,
		func() bool { return s.currentLeaderWorker(ctx, lead, link.todo, link.agent) })
}

// leaderWorker is to-do id when it is a worker of task leader lead (its ledger names lead's session now), else an
// error the model can act on.
func (s *Service) leaderWorker(ctx context.Context, lead TodoAgent, id string) (Todo, error) {
	t, ok := s.todoNow(id)
	if !ok {
		return Todo{}, fmt.Errorf("no task %q", id)
	}
	root, _, ok := s.leaderTask(ctx, lead.MachineID, lead.SessionID)
	if !ok || !s.leaderOwnsWorker(s.leaderSubtree(ctx, root, lead), lead, t) {
		return Todo{}, fmt.Errorf("task %s is not one of your workers", id)
	}
	return t, nil
}

// workerParentOf also reads the direct parent recorded by a leader's own task plan.
func workerParentOf(todo Todo, root string) string {
	if todo.PartOf == "" && slices.ContainsFunc(todo.Agents, func(a TodoAgent) bool {
		return a.Active() && a.Source == sourceWorker && a.Via == root
	}) {
		return root
	}
	return todo.PartOf
}

// workerAgent is the agent of worker task t to read: its newest active one, else its newest.
func workerAgent(t Todo) (TodoAgent, bool) {
	var pick TodoAgent
	found := false
	for _, a := range t.Agents {
		if a.SessionID == "" || a.Source == sourceLeader { // never the supervisor's own session
			continue
		}
		better := !found || a.Active() && !pick.Active() || a.Active() == pick.Active() && a.LinkedAt.After(pick.LinkedAt)
		if better {
			pick, found = a, true
		}
	}
	return pick, found
}

// An explicit relationship grants a current supervisor peer reads only.
func (s *Service) leaderCanReadRelated(ctx context.Context, root Todo, lead TodoAgent, id string) bool {
	for todo := range s.leaderSubtree(ctx, root, lead) {
		if slices.Contains(s.relatedTodoIDs(todo), id) {
			return true
		}
	}
	return false
}

func (s *Service) leaderReadRelated(ctx context.Context, lead TodoAgent, id, session string, q readsize.Query) (string, error) {
	root, _, current := s.leaderTask(ctx, lead.MachineID, lead.SessionID)
	peer, exists := s.todoNow(id)
	if !current || !exists || !s.leaderCanReadRelated(ctx, root, lead, id) {
		return "", errLeaderScope
	}
	agent, found := workerAgent(peer)
	if session != "" {
		i := slices.IndexFunc(peer.Agents, func(a TodoAgent) bool { return a.SessionID == session && a.DismissedAt == nil })
		if i < 0 {
			return "", errLeaderScope
		}
		agent, found = peer.Agents[i], true
	}
	if !found || agent.DismissedAt != nil || s.isWorkMachine(agent.MachineID) || s.sessionDeleted(ctx, agent.MachineID, agent.SessionID) {
		return "", errLeaderScope
	}
	currentOwner := s.activeTodoOf(s.canonical(agent.MachineID), agent.SessionID)
	if currentOwner != "" && currentOwner != peer.ID {
		return "", errLeaderScope
	}
	return s.readLeaderAgent(ctx, lead, peer.ID, agent, q)
}

// leaderAgentRead is the supervisor's agent_read: the recent exchanges of one of its workers' Agent.
func (s *Service) leaderAgentRead(ctx context.Context, lead TodoAgent, args json.RawMessage) (string, error) {
	a, err := taskleader.DecodeRead(args)
	if err != nil {
		return "", err
	}
	q := readsize.Query{Turns: a.Turns, Since: a.Since, History: a.History, Full: a.Full, Mode: a.Mode, Brief: a.Brief, ReplyVersion: a.ReplyVersion, IncludeToolOutput: a.IncludeToolOutput}
	w, err := s.leaderWorker(ctx, lead, a.TodoID)
	if err != nil {
		answer, peerErr := s.leaderReadRelated(ctx, lead, a.TodoID, a.SessionID, q)
		if errors.Is(peerErr, errLeaderScope) {
			return "", err
		}
		return answer, peerErr
	}
	member, err := s.memberFor(w, a.SessionID)
	if err != nil {
		return "", err
	}
	agent, ok := workerAgent(onlyMember(w, member))
	if !ok {
		return "", fmt.Errorf("worker %s has no Agent yet: the main conversation handles its start", w.ID)
	}
	if !s.currentLeaderWorker(ctx, lead, w, agent) {
		return "", errLeaderScope
	}
	return s.readLeaderAgent(ctx, lead, w.ID, agent, q)
}

func (s *Service) readLeaderAgent(ctx context.Context, lead TodoAgent, todoID string, agent TodoAgent, q readsize.Query) (string, error) {
	m, ok := s.device(ctx, agent.MachineID)
	if !ok {
		return "", fmt.Errorf("to-do %s's computer %s is not connected now", todoID, agent.MachineID)
	}
	c, ok := s.session(ctx, m.ID, agent.SessionID)
	if !ok {
		return "", fmt.Errorf("to-do %s's Agent %s is not listed on %s now", todoID, agent.SessionID, m.Name)
	}
	task, _ := s.todoNow(todoID)
	q.Scope = s.readViews.Bind(ctx, s.canonical(lead.MachineID)+"\x00"+lead.SessionID, "supervisor", todoID, task.Supervision.SpecRevision(), supervisorOf(task), m.ID, c.SessionID)
	return s.agentTranscript(ownerfence.WithObserver(ctx, s.ownerInputRef(lead.MachineID, lead.SessionID)), m, c, q)
}

// leaderAgentSend is the supervisor's agent_send: a message to one of its open workers' Agent (a nudge, an answer, a
// resume after a restart, the order to merge in), never new work. A closed Agent is resumed by it (sendToTask), and
// the message is kept on the worker's page.
func (s *Service) leaderAgentSend(ctx context.Context, lead TodoAgent, args json.RawMessage) (result proto.ToolResult, err error) {
	a, err := taskleader.DecodeSend(args)
	if err != nil {
		return proto.ToolResult{}, err
	}
	policy, err := contextpolicy.Decode(a.ContextPolicy)
	if err != nil {
		return proto.ToolResult{}, err
	}
	if contextpolicy.Empty(policy) && a.Text == "" && !a.Interrupt {
		return proto.ToolResult{}, errors.New("text is empty")
	}
	w, err := s.leaderWorker(ctx, lead, a.TodoID)
	if err != nil {
		return proto.ToolResult{}, err
	}
	if w.DoneAt != nil {
		return proto.ToolResult{}, fmt.Errorf("task %s is closed (%s): the main conversation handles new dispatch", w.ID, cmp.Or(w.DoneReason, "done"))
	}
	member, err := s.memberFor(w, a.SessionID)
	if err != nil {
		return proto.ToolResult{}, err
	}
	agent, ok := workerAgent(onlyMember(w, member))
	if !ok || !agent.Active() || !s.currentLeaderWorker(ctx, lead, w, agent) {
		return proto.ToolResult{}, errLeaderScope
	}
	var binding *proto.LaunchBinding
	if !contextpolicy.Empty(policy) {
		if a.Interrupt {
			return proto.ToolResult{}, contextpolicy.Refuse(contextpolicy.RequiresRebind)
		}
		m, online := s.device(ctx, agent.MachineID)
		c, listed := s.session(ctx, agent.MachineID, agent.SessionID)
		if !online || !listed {
			return proto.ToolResult{}, contextpolicy.Refuse(contextpolicy.Unverified)
		}
		binding, err = s.agentContextSelection(ctx, m, c, "", "", policy, stoppedAgent(c) || agentguard.ExitedTerminal(c))
		if err != nil {
			return proto.ToolResult{}, err
		}
		if a.Text == "" {
			return s.applyAgentContextOnly(ctx, lead.MachineID, lead.SessionID, m, c, binding, a.NextCheckIn != "", args)
		}
		if !contextpolicy.Equal(binding, contextpolicy.Binding(c)) || c.PendingInteractions != 0 {
			return proto.ToolResult{}, contextpolicy.Refuse(contextpolicy.RequiresRebind)
		}
	}
	var nextCheck, floorNote = time.Time{}, ""
	if a.NextCheckIn != "" {
		nextCheck, err = parseParkUntil(a.NextCheckIn, time.Now())
		if err != nil {
			return proto.ToolResult{}, err
		}
	}
	defer func() {
		if err == nil && !nextCheck.IsZero() {
			current, _ := s.todoNow(w.ID)
			agents := s.cachedCheckWorkers(current)
			_, armed, checkErr := s.updateSupervisionGuarded(ctx, w.ID, func(current Todo) bool {
				return current.DoneAt == nil && current.Supervision != nil && current.Supervision.Supervisor == leaderRef(lead.MachineID, lead.SessionID)
			}, func(v *Supervision) bool {
				nextCheck, floorNote = supervision.FloorCheckIn(nextCheck, time.Now(), v.ExpectMinutes)
				v.NextCheckAt, v.CheckNote = &nextCheck, ""
				v.Control.ResetLiveness(agents, time.Now().UTC())
				return true
			})
			if checkErr != nil {
				err = fmt.Errorf("the message was sent, but the next check could not be set: %w", checkErr)
			} else if armed {
				s.supervise.runs.NoteEffect(lead.SessionID, w.ID, supervision.RunSummary{Action: supervision.EffectScheduledCheck, Detail: a.Summary, To: leaderRef(agent.MachineID, agent.SessionID)}, time.Now())
				s.supervise.runs.NoteLook(lead.SessionID, w.ID, todorecord.Look{Says: a.Summary, Until: nextCheck})
				result.Content[0].Text += floorNote
			}
		}
	}()
	ctx = withAgentSend(ctx, a.Text)
	if a.Interrupt {
		m, ok := s.device(ctx, agent.MachineID)
		if !ok {
			return proto.ToolResult{}, fmt.Errorf("worker %s's computer is unavailable", w.ID)
		}
		c, ok := s.session(ctx, m.ID, agent.SessionID)
		if !ok {
			return proto.ToolResult{}, fmt.Errorf("worker %s's Agent is not listed", w.ID)
		}
		return s.interruptSendGuarded(ctx, lead.MachineID, lead.SessionID, m, c, a.Text, args, func() bool {
			return s.currentLeaderWorker(ctx, lead, w, agent)
		})
	}
	if binding == nil {
		if res, handled, err := s.leaderAnswerWorkerQuestion(ctx, lead, w, agent, a.Text); handled {
			return res, err
		}
	}
	sent, err := s.sendTaskInput(withMember(ownerfence.WithObserver(ctx, s.ownerInputRef(lead.MachineID, lead.SessionID)), member),
		onlyMember(w, member), a.Text, false, true, "agent-send-"+randomHex(16), binding)
	if errors.Is(err, errTaskAgentsStopped) {
		return proto.ToolResult{}, fmt.Errorf("worker %s was stopped by the owner and cannot receive messages. The main conversation handles new dispatch", w.ID)
	}
	if err != nil {
		return sent, fmt.Errorf("the message to worker %s did not go: %w", w.ID, err)
	}
	sent.Content[0].Text = fmt.Sprintf("Worker %s (%q): %s.", w.ID, w.Title, sent.Content[0].Text)
	return sent, nil
}

// leaderWorkers are the worker to-dos of to-do root's task leaders (open and closed), oldest first: each worker's row
// names root (via), or its ledger names one of root's leaders.
func (s *Service) leaderWorkers(root Todo) []Todo {
	refs := map[string]bool{}
	for _, a := range root.Agents {
		if a.Source == sourceLeader {
			refs[leaderRef(s.canonical(a.MachineID), a.SessionID)] = true
		}
	}
	todoRead := s.todos.Read()
	var out []Todo
	for _, t := range todoRead.Entries() {
		if t.ID == root.ID {
			continue
		}
		belongs := t.Supervision != nil && refs[t.Supervision.Supervisor]
		for _, a := range t.Agents {
			belongs = belongs || a.Source == sourceWorker && a.Via == root.ID
		}
		if belongs {
			out = append(out, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	slices.SortFunc(out, func(a, b Todo) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	return out
}

// openLeaderWorkers are root's workers still in play.
func (s *Service) openLeaderWorkers(root Todo) []Todo {
	return slices.DeleteFunc(s.leaderWorkers(root), func(t Todo) bool { return !t.InPlay() })
}

// leaderReview binds a scoped caller to the shared review gates. Only Main can commit a terminal verdict.
func (s *Service) leaderReview(ctx context.Context, lead TodoAgent, a reviewRequest) (string, error) {
	a.lead = &lead
	ref := s.ownerInputRef(lead.MachineID, lead.SessionID)
	return s.review(ownerfence.WithObserver(ctx, ref), leaderRef(lead.MachineID, lead.SessionID), a)
}

// rehomeLeaderlessWorkers hands orphaned workers to the conversation above their leader when available.
func (s *Service) rehomeLeaderlessWorkers(ctx context.Context) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return
	}
	s.reclaimRemovedSupervisors(ctx) // a supervisor Agent the owner removed gives its to-dos back
	todoRead := s.todos.Read()
	var workers []Todo
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil && t.Supervision != nil {
			workers = append(workers, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	for _, t := range workers {
		s.rehomeWorker(ctx, t)
	}
}

// rehomeWorker keeps an orphan open until a conversation can take over. An explicit cancellation of the whole request
// takes with it only the workers its task leader dispatched itself (linked by Via): a subtask stays, whoever supervised
// it, as it does when a conversation did.
func (s *Service) rehomeWorker(ctx context.Context, t Todo) (cur Todo, cancelled bool) {
	if t.AwaitingMain() {
		return t, false
	}
	lead, _, ok := s.leaderAbove(t)
	if !ok || lead.ID != "" && s.leaderOpen(lead) { // not leader-supervised, or its leader's task is open
		return t, false
	}
	up, _ := s.supervisorAboveTask(ctx, t)
	cancelledRoot := lead.ID != "" && lead.Cancelled() && t.PartOf == "" && slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
		return a.Source == sourceWorker && a.Via == lead.ID
	})
	if !cancelledRoot && (up == "" || s.isLeaderRef(up)) {
		return t, false
	}
	if cancelledRoot {
		reason := "its to-do was cancelled" // i18n-ignore: done_reason
		s.logf("task %s: %s; cancelled", t.ID, reason)
		if closed, err := s.closeTodo(ctx, t.ID, reviewClose(false, reason), nil); err != nil {
			s.logf("task %s: rehome: %v", t.ID, err)
		} else if closed {
			s.closedWake(ctx, t.ID, "") // the hub cancelled it
		}
		cur, _ = s.todoNow(t.ID)
		return cur, true
	}
	s.logf("task %s: its task leader is gone; %s takes it over", t.ID, up)
	if err := s.setTodoOrigin(ctx, t.ID, up); err != nil {
		s.logf("task %s: rehome: origin: %v", t.ID, err)
		return t, false // nothing changed yet: tried again at the next pass
	}
	var pending bool
	v, _, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		v.Supervise(up, "", "")
		if v.State == reviewRework {
			v.State = reviewPending // what the leader asked for is with the worker: the new supervisor reviews what comes back
		}
		pending = t.ReviewState() == reviewPending
		return true
	})
	if err != nil {
		s.logf("task %s: rehome: %v", t.ID, err)
		return t, false
	}
	if machine, sid, _ := parseLeaderRef(t.Supervision.Supervisor); pending && !s.archiveCloseRequested(machine, sid) {
		s.signal(superviseSignal{Todo: t.ID, Kind: sigWorkerFault, FaultKind: "session_gone", SupervisorUp: true, To: v.Supervisor, Key: reviewKey(&v), Detail: "its task leader is gone; this task is handed to you for review"})
	}
	cur, _ = s.todoNow(t.ID)
	return cur, false
}

// leaderOpen: the leader's own task is open.
func (s *Service) leaderOpen(t Todo) bool { return t.ID != "" && t.DoneAt == nil && !t.Cancelled() }

// mayReviewForLeader: conversation self supervises the task leader that supervises worker task t, so it can review the
// worker (a decision the leader sent up). The worker's supervisor stays the leader's agent: this never takes it over.
func (s *Service) mayReviewForLeader(ctx context.Context, self string, t Todo) bool {
	up, _ := s.supervisorAboveTask(ctx, t)
	if up == "" {
		return false
	}
	return up == self
}

// leaderTaskOf is the open task leader agent lead leads.
func (s *Service) leaderTaskOf(ctx context.Context, lead TodoAgent) (Todo, bool) {
	t, ok := s.taskOfAny(ctx, lead.MachineID, lead.SessionID)
	return t, ok
}

// leaderResumeWait bounds how long resuming a closed leader agent may take before the message goes back to the outbox.
const leaderResumeWait = 3 * time.Minute

// A leader replies to its current option card through the same claim as interaction_answer. The scoped tool
// accepts a label for a single question or a JSON object keyed by question when the card asks several.
func (s *Service) leaderAnswerWorkerQuestion(ctx context.Context, lead TodoAgent, task Todo, worker TodoAgent, text string) (proto.ToolResult, bool, error) {
	cards := s.heldAsks(task.ID, leaderRef(lead.MachineID, lead.SessionID))
	for _, card := range cards {
		if card.Kind != proto.IxQuestion {
			continue
		}
		ix, ok := s.pendingIx(card.ID)
		if !ok || ix.SessionID != worker.SessionID || !s.sameMachine(ix.MachineID, worker.MachineID) {
			continue
		}
		ctx, err := s.supervisoryAction(ctx, lead.MachineID, lead.SessionID, ix.MachineID, ix.SessionID, ix.CreatedAt)
		if err != nil {
			return proto.ToolResult{}, true, err
		}
		raw := json.RawMessage(strings.TrimSpace(text))
		if len(ix.Questions) == 1 && !bytes.HasPrefix(raw, []byte("{")) {
			raw, _ = json.Marshal(map[string]string{ix.Questions[0].Question: text})
		}
		answers, err := ownerfence.InteractionAnswers(ix, raw)
		if err != nil {
			return proto.ToolResult{}, true, err
		}
		if !s.currentLeaderWorker(ctx, lead, task, worker) {
			return proto.ToolResult{}, true, errLeaderScope
		}
		ok, err = s.answerQuestion(ctx, ix.MachineID, ix.SessionID, ix.ID, answers, "")
		if err != nil && !errors.Is(err, errNotPending) {
			return proto.ToolResult{}, true, err
		}
		if !ok {
			return proto.ToolResult{}, true, s.questionOutcome(ctx, ix.MachineID, ix.SessionID, ix.ID, err).ToolError(ix.ID)
		}
		s.askAnswered(ctx, task.ID, leaderRef(lead.MachineID, lead.SessionID), ix, answers, "")
		receipt := proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: ix.MachineID, SessionID: ix.SessionID, InteractionID: ix.ID, Delivery: "delivered"}
		res, err := toolreg.WorkResult(fmt.Sprintf("Answered worker question %s.", ix.ID), receipt, nil)
		return res, true, err
	}
	return proto.ToolResult{}, false, nil
}
