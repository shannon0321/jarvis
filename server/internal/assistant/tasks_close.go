package assistant

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Stopping the agents of finished tasks. Once a task opened from an
// assistant conversation is done — by the user or by the assistant's judge (done.go) — its agents that have stayed
// still for a while are stopped: the node quits the agent process and keeps its terminal, the shell it ran in (node
// retire.go, session.stop; #4754; the node closes that terminal itself only after its grace period, #10111). The todo keeps the agents
// (machine, session id, directory) and the node keeps how each was started (launcher, model, modes), so reading one
// goes on from its transcript and its terminal stays open on its computer.
//
// Never stopped: an agent that works, waits for the user (a question, a plan, a permission, any dialog) or has
// background shells, subagents, a /loop or a server running; one linked to a task that is still open; an assistant
// conversation; a session another tool owns (the node refuses: session.stop with retire). Agents the user started by
// hand and never linked to a task are no task's, so nothing here touches them. The owner's
// closed_todo_idle_close_minutes sets how long they wait, turns the pass off, or widens it to every closed to-do
// (idlereap.ClosedTodoPolicy).

var (
	// taskCloseIdle is how long a done task's agent must have been still (and the task done) before it is closed,
	// while the owner set no closed_todo_idle_close_minutes.
	taskCloseIdle = 3 * time.Minute
	// taskCloseEvery is how often the assistant looks for agents to close (tests shorten them).
	taskCloseEvery = time.Minute
	// taskCloseRetry is how long a node's refusal stands for an agent that did not change: a node updated meanwhile
	// may close it now (a deploy restarts the hub first and the resident node once it is idle: the old one is asked,
	// which does not know session.retire).
	taskCloseRetry = 10 * time.Minute
)

// taskCloseRefused: (machine, session) → its node's last refusal, so it is not asked every minute while unchanged.
type taskCloseRefused = idlereap.Refusals[[2]string]

// doneSeen: (machine, session) → what the pass saw of a done task's agent since the task was done (#10311).
type doneSeen = idlereap.Sightings[[2]string]

func (s *Service) taskCloseLoop(ctx context.Context) {
	t := time.NewTicker(taskCloseEvery)
	defer t.Stop()
	refused := taskCloseRefused{}
	doneSeen := doneSeen{}
	idleSeen := idleSeen{}
	endedSeen := endedSeen{}
	var archived, reaped time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.closeDoneTaskAgents(ctx, refused, doneSeen)
		s.archiveClosedSupervisors(ctx) // idle supervisor sessions of terminal to-dos (agent_archive_auto.go)
		s.closeIdleAgents(ctx, refused, idleSeen)
		s.closeEndedAgentTerminals(ctx, endedSeen) // Agents that quit, with close_ended_terminals on (agent_terminal_close.go)
		s.orphanWatch(ctx, time.Now())             // open to-dos whose agents are all gone (tasks_orphan.go)
		now := time.Now()
		if now.Sub(reaped) >= time.Hour {
			reaped = now
			s.reclaimOrphanWorktrees(ctx, now)
		}
		if now.Sub(archived) >= autoArchiveEvery {
			archived = now
			s.archiveClosedSessions(ctx, now) // closed sessions idle for days (agent_archive_auto.go)
		}
	}
}

// doneTaskAgent is an agent of a done task, with when the task was done.
type doneTaskAgent struct {
	todo, machine, session, cwd string
	doneAt                      time.Time
}

func (s *Service) doneTaskSnapshot(p idlereap.ClosedTodo) []doneTaskAgent {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	var out []doneTaskAgent
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil || !p.Covers(true, t.Origin != "") {
			continue
		}
		for _, a := range t.Agents {
			if a.ReleasedAt != nil || a.DismissedAt != nil {
				continue
			}
			if _, open := todoRead.FindActiveOwner([2]string{a.MachineID, a.SessionID}); !open {
				out = append(out, doneTaskAgent{todo: t.ID, machine: a.MachineID, session: a.SessionID, cwd: a.Cwd, doneAt: *t.DoneAt})
			}
		}
	}
	return out
}

// closeDoneTaskAgents retires closed-task agents.
func (s *Service) closeDoneTaskAgents(ctx context.Context, refused taskCloseRefused, seen doneSeen) {
	if !s.todosLoaded() && (s.todoDB() == nil || s.ensureTodosLoaded(ctx) != nil) {
		return
	}
	defer s.closeDoneTaskSpaces(ctx, time.Now(), seen)
	policy := idlereap.ClosedTodoPolicy(s.settings(ctx).ClosedTodoIdleCloseMinutes, taskCloseIdle)
	agents := s.doneTaskSnapshot(policy)
	if len(agents) == 0 {
		clear(seen)
		return
	}
	now := time.Now()
	reachable := map[string]bool{}
	for _, d := range s.devices(ctx) {
		reachable[d.ID] = d.Reachable
	}
	lists := map[string]map[string]proto.Session{}
	done := make(map[[2]string]bool, len(agents))
	for _, a := range agents {
		key := [2]string{a.machine, a.session}
		done[key] = true // an unreachable machine keeps what was seen
		if !reachable[a.machine] {
			continue
		}
		c, ok := s.doneTaskAgentRow(ctx, lists, a)
		if !ok {
			continue
		}
		w := seen.See(key, a.doneAt, idlereap.SessionRecovering(c), idlereap.Running(c), now)
		if w.Resumed || w.Running.IsZero() || !policy.On {
			continue
		}
		since := a.doneAt
		if w.Running.After(since) {
			since = w.Running
		}
		if !retirableAfter(c, since, now, policy.Idle) || refused.Skip(key, c.UpdatedAt, now, taskCloseRetry) {
			continue
		}
		if s.retireAgent(ctx, refused, policy.Audit(a.todo, since, c.UpdatedAt, now), a.machine, c, now) {
			seen.Stop(key, now)
		}
	}
	for k := range seen {
		if !done[k] {
			delete(seen, k)
		}
	}
}

// doneTaskAgentRow is a's session as the apps get it (the state and the cards waiting count). With the fleet in this
// process it is the row a's node lists, decorated alone (listedSession): one only the archive keeps is offline, never
// retirable, so a task done long ago whose agent's session is gone costs a lookup each pass, not its machine's whole
// list (#3197). Otherwise each machine is listed once a pass, into lists: nil there says it could not be read.
func (s *Service) doneTaskAgentRow(ctx context.Context, lists map[string]map[string]proto.Session, a doneTaskAgent) (proto.Session, bool) {
	if s.fleetOn() && a.machine != DeviceAll {
		m, ok := s.fleetMachine(a.machine)
		if !ok {
			return proto.Session{}, false // sessions.list: no such machine, no sessions
		}
		return s.listedSession(m.ID, a.session)
	}
	list, ok := lists[a.machine]
	if !ok {
		if got, err := s.sessions(ctx, a.machine); err == nil {
			list = map[string]proto.Session{}
			for _, c := range got {
				list[c.SessionID] = c
			}
		}
		lists[a.machine] = list
	}
	c, ok := list[a.session]
	return c, ok
}

// retireAgent asks c's node to stop its agent and keep its terminal (session.stop with retire) and remembers a
// refusal; who names the reason in the log. True when the node answered: the agent is not running any more.
func (s *Service) retireAgent(ctx context.Context, refused taskCloseRefused, who, machine string, c proto.Session, now time.Time) bool {
	key := [2]string{machine, c.SessionID}
	var res struct {
		Stopped bool `json:"stopped"`
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	cause := proto.StopTaskCompleted
	if who == "idle" {
		cause = proto.StopIdle
	}
	// A done task ends its Agent's session: with the owner's close-on-end setting its terminal goes too (#10355,
	// agent_terminal_close.go). An idle stop is no end: that Agent keeps its terminal either way.
	closeIt := c.PaneID != "" && cause == proto.StopTaskCompleted && !agentCloseBusy(c) && s.closeEndedTerminals(ctx)
	var err error
	if closeIt {
		res.Stopped, err = s.closeEndedTerminal(cctx, machine, c.SessionID, cause)
	} else {
		err = s.call(cctx, machine, deviceSessionStop, map[string]any{"session_id": c.SessionID, "retire": true, "stop_cause": cause}, &res)
	}
	cancel()
	var re *rpc.Error
	switch {
	case err == nil:
		delete(refused, key)
		switch {
		case res.Stopped && closeIt:
			s.logf("%s: closed agent %s/%s and its terminal (close_ended_terminals)", who, machine, c.SessionID)
		case res.Stopped:
			s.logf("%s: stopped agent %s/%s (its terminal stays)", who, machine, c.SessionID)
		}
		return res.Stopped
	case errors.As(err, &re):
		if refused.Record(key, c.UpdatedAt, now, err.Error()) {
			s.logf("%s: agent %s/%s left open: %v", who, machine, c.SessionID, err)
		}
	default:
		s.logf("%s: close agent %s/%s: %v", who, machine, c.SessionID, err)
	}
	return false
}

// reclaimOrphanWorktrees supplies the ledger's complete directory references. The node checks its live inventory
// and Git state independently. A legacy node only implements owner-driven removal.
func (s *Service) reclaimOrphanWorktrees(ctx context.Context, now time.Time) {
	devices := s.physicalDevices()
	nodes, ok := devices.(nodeAnnouncer)
	if !ok || s.ensureTodosLoaded(ctx) != nil {
		return
	}
	machines := map[string]*proto.WorktreeReclaim{}
	for _, d := range devices.List() {
		if d.Reachable && !s.isWorkMachine(d.ID) && nodes.NodeAnnounced(d.ID, nodeproto.WorktreeReclaim) {
			machines[d.ID] = &proto.WorktreeReclaim{Protected: []string{}}
		}
	}
	if len(machines) == 0 {
		return
	}
	add := func(machine, cwd string, protect bool) {
		if req := machines[s.effectiveMachine(machine)]; req != nil && cwd != "" {
			req.Directories = append(req.Directories, cwd)
			if protect {
				req.Protected = append(req.Protected, cwd)
			}
		}
	}
	read := s.todos.Read()
	var todos []Todo
	for _, t := range read.Entries() {
		todos = append(todos, copyTodoLocked(t))
	}
	read.Close()
	plans := map[string]*TaskPlan{}
	for _, t := range todos {
		protect := t.DoneAt == nil || !idlereap.WorktreeQuiet(now, *t.DoneAt)
		for _, space := range t.Spaces {
			add(space.MachineID, space.Space, protect)
		}
		for _, a := range t.Agents {
			add(a.MachineID, a.Cwd, protect)
		}
		if !protect || t.PlanID == "" {
			continue
		}
		plan := plans[t.PlanID]
		if plan == nil {
			var err error
			plan, err = s.loadPlan(ctx, t.PlanID)
			if errors.Is(err, errPlanNotFound) {
				continue
			}
			if err != nil {
				s.logf("worktree reclaim: read plan %s: %v", t.PlanID, err)
				return
			}
			plans[t.PlanID] = plan
		}
		for _, task := range plan.Tasks {
			if firstNonEmpty(task.TodoID, task.ReuseTodo, task.ReservedTodoID) == t.ID {
				add(task.Machine, task.Cwd, true)
				if workspace := task.WorkspaceResolved; workspace != nil {
					add(firstNonEmpty(workspace.Machine, task.Machine), workspace.Path, true)
				}
				for _, worker := range task.Workers {
					add(firstNonEmpty(worker.Machine, task.Machine), firstNonEmpty(worker.Cwd, task.Cwd), true)
				}
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(machines)) {
		req := machines[id]
		slices.Sort(req.Directories)
		req.Directories = slices.Compact(req.Directories)
		slices.Sort(req.Protected)
		req.Protected = slices.Compact(req.Protected)
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		var removed []string
		err := s.nodeCall(callCtx, id, proto.MethodWorktreeReclaim, req, &removed)
		cancel()
		if err != nil {
			s.logf("worktree reclaim on %s: %v", id, err)
		}
		for _, path := range removed {
			s.logf("worktree reclaim: removed clean merged worktree on %s at %s", id, path)
		}
	}
}
