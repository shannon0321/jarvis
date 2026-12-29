package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentrows"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/reuse"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- who does a planned task ----

// nameAgent reads whom task_plan's agent names for planned task t: the Agent that did a to-do, a session, or a new Agent
// and why. caller is who plans t, a conversation or a supervisor Agent. A named Agent keeps its computer and model, so
// the task takes them on.
func (s *Service) nameAgent(ctx context.Context, machine, sessionID, caller string, t *PlanTask) error {
	refuse := func(code, format string, args ...any) error {
		return proto.RefuseWork(code, fmt.Errorf("agent: "+format, args...))
	}
	if why, fresh := strings.CutPrefix(t.who, "new"); fresh && (why == "" || why[0] == ':') {
		if t.NewAgent = clip(oneLine(strings.TrimPrefix(why, ":")), 200); t.NewAgent == "" {
			return refuse(proto.WorkErrorInvalidArguments, `say why it takes a new Agent, such as "new: parallel"`)
		}
		return nil
	}
	if t.who == "" {
		return nil
	}
	if len(t.Workers) > 0 {
		return refuse(proto.WorkErrorInvalidArguments, "a task with workers starts its own Agents")
	}
	named := t.who
	var did TodoAgent
	if strings.HasPrefix(named, "todo_") {
		done, ok := s.todoNow(named)
		if !ok {
			return refuse(proto.WorkErrorInvalidArguments, "there is no to-do %s", named)
		}
		if members := todoWorkingMembers(done); len(members) > 1 {
			return refuse(proto.WorkErrorInvalidArguments, "several Agents work on %s, name one by its session_id; %s", done.ID,
				membership.List(members, func(m membership.Member) string { return memberTitle(done, m.Session) }))
		}
		var worked bool
		if did, worked = workerAgent(done); !worked {
			return refuse(proto.WorkErrorInvalidArguments, "no Agent worked on %s; leave agent out", done.ID)
		}
		named, t.Follows = leaderRef(did.MachineID, did.SessionID), done.ID
	}
	space := s.agentCallerSpace(ctx, machine, sessionID)
	am, c, err := s.findAgentInSpace(ctx, "", named, &space)
	at, _, placed := agentguard.QualifiedSession(named)
	switch {
	case err != nil && placed && !s.computerState(at).listed: // nobody knows yet whether it is there
		return refuse(proto.WorkErrorComputer, "%s: %w", at, errUnlisted)
	case err != nil && t.Follows != "": // nobody to ask any more: a new Agent takes the task, with the record
		t.NewAgent = i18n.T(s.lang(ctx), "assistant-tasks.agent_gone")
		if t.Cwd == "" && did.Cwd != "" {
			if at, ok := s.machineByName(ctx, t.Machine); t.Machine == "" || ok && at.ID == did.MachineID {
				t.Machine, t.Cwd = cmp.Or(t.Machine, did.MachineID), did.Cwd
			}
		}
		return nil
	case err != nil:
		return refuse(proto.WorkErrorInvalidArguments, "%w", err)
	case s.assistantsConversation(ctx, am.ID, c) || am.ID == s.canonical(machine) && c.SessionID == sessionID:
		return refuse(proto.WorkErrorInvalidArguments, "%s is an assistant conversation or your own, no coding Agent to give a task", agentLabel(c))
	case agentguard.ViewOnly(c):
		return refuse(proto.WorkErrorViewOnly, "%s is view-only: %s", agentLabel(c), c.ReadOnlyReason)
	}
	if t.Guarded && !s.roomAllowsWorker(ctx, t.RoomID, c) {
		return refuse(proto.WorkErrorInvalidArguments, "the room requires command approval; start a new check")
	}
	last := s.lastTodoOfAgent(ctx, am.ID, c.SessionID)
	if s.isLeaderRef(caller) && last == "" {
		return refuse(proto.WorkErrorInvalidArguments, "%s has worked on no task: only the main conversation gives it one", agentLabel(c))
	}
	if on, busy := s.openTodoOfAgent(am.ID, c.SessionID); busy && on.ID != t.ReuseTodo {
		if err := othersTask(c, on, caller); err != nil {
			return refuse(proto.WorkErrorAgentBusy, "%w", err)
		}
	}
	if _, err := s.supervisoryAction(ctx, machine, sessionID, am.ID, c.SessionID); err != nil { // the owner spoke to it, and the caller has not read that
		return err
	}
	if at, ok := s.machineByName(ctx, t.Machine); t.Machine != "" && (!ok || at.ID != am.ID) {
		return refuse(proto.WorkErrorComputer, `%s is on %s, not %s; plan the task there, or a new Agent here with "new: <why>"`, agentLabel(c), am.ID, t.Machine)
	}
	launcher := cmp.Or(c.Launcher, c.Agent)
	if t.Tier != "" || t.Model != "" || t.Effort != "" || !contextpolicy.Empty(t.ContextPolicy) {
		asked := *t
		if err := cmp.Or(s.nameTaskLauncher(ctx, sessionID, am, &asked), s.applyTaskTier(ctx, &asked)); err != nil {
			return err
		}
		if !contextpolicy.Empty(t.ContextPolicy) || asked.Launcher != "" && asked.Launcher != launcher || !reuse.SameModel(asked.Model, agentrows.Model(c)) || asked.Effort != "" && c.Effort != "" && asked.Effort != c.Effort {
			return refuse(proto.WorkErrorInvalidArguments, `%s runs on %s %s %s and keeps it; omit tier, model, effort and context_policy, or plan a new Agent with "new: <why>"`,
				agentLabel(c), launcher, agentrows.Model(c), c.Effort)
		}
	}
	role, err := s.roles.Of(ctx, am.ID, c.SessionID)
	if err != nil {
		return err
	}
	if t.AssignedRole != "" && t.AssignedRole != role {
		return refuse(proto.WorkErrorInvalidArguments, `%s does not have the role %s, and keeps its own; leave role out, or plan a new Agent with "new: <why>"`, agentLabel(c), t.AssignedRole)
	}
	t.AssignedRole = role // what the planner may hand on goes by it (planRole)
	t.Follows = cmp.Or(t.Follows, last)
	t.Agent, t.PlannedBy = &agents.Ref{Machine: am.ID, Session: c.SessionID}, agents.Ref{Machine: machine, Session: sessionID}
	t.Wake = wakeActive
	if seatStopped(c) || agentguard.EndedSession(c) {
		t.Wake = wakeResumed
	}
	t.Machine, t.Cwd = am.ID, cmp.Or(t.Cwd, c.Cwd)
	t.Tier, t.Launcher, t.Model, t.Effort, t.Permission = "", launcher, agentrows.Model(c), c.Effort, cmp.Or(c.PermissionMode, proto.ModeBypass)
	return nil
}

// authorProblem refuses the i-th of tasks, a plan's with their to-dos in slots, when it is to verify work by the Agent that
// did it, is on it, or is named for it in a plan.
func (s *Service) authorProblem(ctx context.Context, tasks []PlanTask, slots []string, i int) error {
	t := tasks[i]
	if t.Agent == nil || t.Phase != effectgate.PhaseVerify {
		return nil
	}
	who := reuse.Agent{Machine: t.Agent.Machine, Session: t.Agent.Session}
	named := func(id string, other PlanTask) {
		if id != slots[i] && other.Agent != nil && *other.Agent == *t.Agent {
			who.Work = append(who.Work, reuse.Work{ID: id, Title: other.Title, Text: other.Prompt + "\n" + strings.Join(other.DoneWhen, "\n")})
		}
	}
	for j, other := range tasks {
		named(slots[j], other)
	}
	for _, p := range s.queueCandidatePlans(ctx) {
		if p.State != planStarted {
			continue
		}
		for _, other := range p.Tasks {
			if other.Queue != nil && other.TodoID != "" {
				if todo, ok := s.todoNow(other.TodoID); ok && todo.InPlay() {
					named(other.TodoID, other)
				}
			}
		}
	}
	history := s.agentWork(ctx)
	who.Work = append(who.Work, history.by[[2]string{who.Machine, who.Session}]...)
	task := s.reuseTask(ctx, t)
	planned := task.Checks
	task.Checks = func(id string) bool {
		if j := slices.Index(slots, id); j >= 0 {
			return tasks[j].Phase == effectgate.PhaseVerify
		}
		return planned(id)
	}
	own, authored := reuse.Authored(task, who, slices.Values(history.recent))
	if !authored {
		return nil
	}
	work := own.ID
	if j := slices.Index(slots, own.ID); j >= 0 {
		work = fmt.Sprintf("#%d", j+1)
	}
	return proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf(`agent: %s is the author of %s, which this task verifies; name the reviewer of the last round, or "new: <why>"`, short(who.Session), work))
}

// workHistory is what Agents worked on, by Agent and the latest first: by, all of it, open work before what is closed, and
// named, the closed to-dos whose ID names that Agent (nameAgent). recent are the words of recent to-dos.
type workHistory struct {
	by, named map[[2]string][]reuse.Work
	recent    []string
}

// recentWork is how far back to-dos count when a planned task is compared with them.
const recentWork = 14 * 24 * time.Hour

func (s *Service) agentWork(ctx context.Context) workHistory {
	out := workHistory{by: map[[2]string][]reuse.Work{}, named: map[[2]string][]reuse.Work{}}
	if s.ensureTodosLoaded(ctx) != nil {
		return out
	}
	now := time.Now()
	since := now.Add(-recentWork)
	todoRead := s.todos.Read()
	for _, t := range todoRead.Entries() {
		words := t.Notes + "\n" + t.PRURL
		if t.Supervision != nil {
			words += "\n" + strings.Join(t.Supervision.DoneWhen, "\n")
		}
		if t.CreatedAt.After(since) {
			out.recent = append(out.recent, t.Title+"\n"+words)
		}
		if t.DoneAt == nil && !t.InPlay() {
			continue
		}
		did, _ := workerAgent(*t)
		several := len(todoWorkingMembers(*t)) > 1
		for _, a := range t.Agents {
			if key := [2]string{a.MachineID, a.SessionID}; a.SessionID != "" && a.Source != sourceLeader && a.StartError == "" {
				w := reuse.Work{ID: t.ID, Title: t.Title, Text: words, ClosedAt: *cmp.Or(t.DoneAt, &now)}
				out.by[key] = append(out.by[key], w)
				if t.DoneAt != nil && !several && a.MachineID == did.MachineID && a.SessionID == did.SessionID {
					out.named[key] = append(out.named[key], w)
				}
			}
		}
	}
	todoRead.Close()
	for _, by := range []map[[2]string][]reuse.Work{out.by, out.named} {
		for _, works := range by {
			slices.SortFunc(works, func(a, b reuse.Work) int { return cmp.Or(b.ClosedAt.Compare(a.ClosedAt), cmp.Compare(a.ID, b.ID)) })
		}
	}
	return out
}

// reuseTask is planned task t as it is compared with finished work.
func (s *Service) reuseTask(ctx context.Context, t PlanTask, links ...string) reuse.Task {
	task := reuse.Task{Title: t.Title, Text: t.Prompt + "\n" + strings.Join(t.DoneWhen, "\n"),
		Links: slices.Concat([]string{t.PartOf, t.Supersedes}, t.After, t.RelatedTo, links)}
	if t.Phase == effectgate.PhaseVerify {
		task.Checks = func(id string) bool {
			done, _ := s.todoNow(id)
			plan, i, err := s.currentPlanAssignment(ctx, done)
			return err == nil && plan.Tasks[i].Phase == effectgate.PhaseVerify
		}
	}
	return task
}

// offersMost is how many Agents, and open pieces of work, one planned task is shown.
const offersMost = 3

// offerPlan holds a plan back when somebody already knows the subject of one of its tasks: the caller is shown the free
// Agents that do, on the computer and model the task would run on, and the open work it looks like, and chooses. nil:
// every task says who does it, or nobody knows it. A new Agent on a subject somebody knew gets that to-do as t.Follows. A
// supervisor Agent (scoped) is shown open work of its own tree only.
func (s *Service) offerPlan(ctx context.Context, machine, sessionID string, scoped *supervisorPlan, tasks []PlanTask, parentFirst string) error {
	if !slices.ContainsFunc(tasks, PlanTask.wantsNew) {
		return nil
	}
	type knower struct {
		row  proto.Session
		free bool
	}
	history, now, loc := s.agentWork(ctx), time.Now(), s.location(ctx)
	space, forOwner, on := s.agentCallerSpace(ctx, machine, sessionID), s.isMain(ctx, sessionID), s.agentTodos(ctx)
	reader := s.ownerInputRef(machine, sessionID)
	word := s.mainOwnerInput(ctx, reader)
	unread := func(mid, sid string) bool { // what the owner told that Agent themselves
		a := s.ownerInputs.Action(reader, s.ownerInputRef(mid, sid))
		a.Owner = word
		return s.ownerInputs.Check(a).Seq != 0
	}
	knowers, names := map[[2]string]knower{}, map[string]string{}
	var pool []reuse.Agent
	var sessions []proto.Session
	for _, m := range s.devices(ctx) {
		names[m.ID] = cmp.Or(m.Name, m.ID)
		list, muted, _ := s.sessionsMuted(ctx, m.ID)
		for _, c := range list {
			key := [2]string{m.ID, c.SessionID}
			if c.MachineID = m.ID; !agentguard.SessionVisible(c) || runSpace(c) != space {
				continue
			}
			if m.Reachable {
				sessions = append(sessions, c)
			}
			if works := history.named[key]; len(works) > 0 && now.Sub(works[0].ClosedAt) < agentsEndedWindow {
				knowers[key] = knower{c, m.Reachable && !muted[c.SessionID] && freeAgent(c, on[key], now, forOwner) && !unread(m.ID, c.SessionID)}
				pool = append(pool, reuse.Agent{Machine: m.ID, Session: c.SessionID, Work: works})
			}
		}
	}
	open := s.openWork(ctx, tasks, parentFirst)
	if scoped != nil {
		root, lead, _ := s.leaderTask(ctx, machine, sessionID)
		tree := s.leaderSubtree(ctx, root, lead)
		open, sessions = slices.DeleteFunc(open, func(o reuse.OpenTodo) bool { return !tree[o.ID] }), nil
	}
	var held []prompts.PlanOffer
	for i := range tasks {
		t := &tasks[i]
		if !t.wantsNew() {
			continue
		}
		task := s.reuseTask(ctx, *t, parentFirst)
		offer := prompts.PlanOffer{Title: t.Title}
		for _, m := range reuse.Knows(task, pool, slices.Values(history.recent)) {
			key := [2]string{m.Agent.Machine, m.Agent.Session}
			if _, authored := reuse.Authored(task, reuse.Agent{Machine: m.Agent.Machine, Session: m.Agent.Session, Work: history.by[key]}, slices.Values(history.recent)); authored {
				continue
			}
			who := knowers[key]
			if t.NewAgent == "" && who.free && m.Agent.Machine == t.Machine && t.runsAs(who.row) && len(offer.Agents) < offersMost {
				since, layout := m.Agent.Work[0].ClosedAt.In(loc), "15:04"
				if since.Format(time.DateOnly) != now.In(loc).Format(time.DateOnly) {
					layout = toolTimeLayout
				}
				a := prompts.PlanOfferAgent{Agent: short(m.Agent.Session), Machine: names[m.Agent.Machine], Runs: strings.TrimSpace(cmp.Or(who.row.Launcher, who.row.Agent) + " " + agentrows.Model(who.row)),
					Since: since.Format(layout), Todo: m.Work.ID, Did: clip(oneLine(m.Work.Title), 100), Both: m.Both[:min(offersMost, len(m.Both))]}
				if last := m.Agent.Work[0]; last.ID != m.Work.ID {
					a.Last = clip(oneLine(last.Title), 100)
				}
				offer.Agents = append(offer.Agents, a)
			}
			if t.Follows == "" && task.Checks == nil && !strings.Contains(t.Prompt, m.Work.ID) { // a fresh reviewer is not led by the last one's record
				t.Follows = m.Work.ID
			}
		}
		if t.NewAgent == "" {
			alike := reuse.Alike(task, open, sessions)
			offer.Open = alike[:min(offersMost, len(alike))]
		}
		if len(offer.Agents)+len(offer.Open) > 0 {
			held = append(held, offer)
		}
	}
	if len(held) == 0 {
		return nil
	}
	return proto.RefuseWork(proto.WorkErrorAgentOffered, errors.New(prompts.RenderPlanOffers(held)))
}

// wantsNew: t came from a model's task_plan and would start an Agent on a to-do of its own.
func (t PlanTask) wantsNew() bool {
	return t.asked && t.ReuseTodo == "" && t.Agent == nil && len(t.Workers) == 0
}

// runsAs reports whether t would start on the launcher and model that Agent c runs on.
func (t PlanTask) runsAs(c proto.Session) bool {
	return (t.runs.launcher == "" || t.runs.launcher == cmp.Or(c.Launcher, c.Agent)) && reuse.SameModel(t.runs.model, agentrows.Model(c))
}

// openWork is the open to-dos a plan's tasks are compared with; what a task runs on, belongs to, waits for, replaces or
// relates to is marked: neither it nor its Agents are a copy.
func (s *Service) openWork(ctx context.Context, tasks []PlanTask, parentFirst string) []reuse.OpenTodo {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	links := make([]reuse.PlanLinks, len(tasks))
	for i, t := range tasks {
		links[i] = reuse.PlanLinks{Reuse: t.ReuseTodo, Reserved: t.ReservedTodoID, PartOf: t.PartOf, After: t.After,
			Related: append(slices.Clone(t.RelatedTo), t.Supersedes, parentFirst)}
	}
	own := reuse.LinkedTodos(links)
	var open []reuse.OpenTodo
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if t.DoneAt != nil && !own[t.ID] {
			continue
		}
		o := reuse.OpenTodo{ID: t.ID, Title: t.Title, Text: t.Notes + " " + t.PRURL, Linked: own[t.ID]}
		for _, a := range t.Agents {
			if a.ReleasedAt == nil && a.DismissedAt == nil {
				o.Agents = append(o.Agents, [2]string{a.MachineID, a.SessionID})
			}
		}
		open = append(open, o)
	}
	return open
}

// ---- the named Agent takes its seat ----

// joinsWork reports whether the Agent planned task t names joins its to-do beside Agents at work there, rather than
// taking the seat of ones that rest.
func (s *Service) joinsWork(ctx context.Context, t PlanTask) bool {
	todo, ok := s.todoNow(t.ReuseTodo)
	if t.Agent == nil || !ok || todo.DoneAt != nil {
		return false
	}
	return slices.ContainsFunc(todo.Agents, func(a TodoAgent) bool {
		return a.Active() && a.Source != sourceLeader && a.StartError == "" && (a.MachineID != t.Agent.Machine || a.SessionID != t.Agent.Session) &&
			!s.canReplaceAgent(ctx, a, true)
	})
}

// checkJoin checks that the Agent task t names may join its to-do: caller supervises it, or is the main conversation,
// the Agent is free, and done_when names criteria the to-do has.
func (s *Service) checkJoin(ctx context.Context, sessionID, caller string, t PlanTask) error {
	todo, _ := s.todoNow(t.ReuseTodo)
	supervisor := supervisorOf(todo)
	if supervisor != caller && (supervisor == "" || !s.isMain(ctx, sessionID)) {
		return notReusable(todo.ID, "it is not supervised from here")
	}
	if len(t.After)+len(t.RelatedTo)+len(t.Effects) != 0 || t.Supersedes+t.OnDone+t.Phase != "" || t.AutoSupervisor {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("agent: it joins the Agents at work on %s at once and as that to-do is supervised; leave out after, supersedes, related_to, on_done, supervisor, phase and effects, or plan a task of its own", todo.ID))
	}
	if on, busy := s.openTodoOfAgent(t.Agent.Machine, t.Agent.Session); busy {
		return proto.RefuseWork(proto.WorkErrorAgentBusy, fmt.Errorf("agent: it works on %s (%q) and joins %s once that is closed; name another Agent, or plan this then", on.ID, on.Title, todo.ID))
	}
	_, view, err := s.memberView(supervisor, todo.ID)
	if err != nil {
		return err
	}
	if err := membership.CheckAttach(t.Agent.Machine, t.Agent.Session, view); err != nil {
		return err
	}
	_, err = membership.NewAssignment(cutRunes(oneLine(t.Title), 60), t.DoneWhen, 0, todo.Supervision.DoneWhen)
	return err
}

// startJoin puts the Agent that task i of plan p names beside the Agents at work on its to-do, with its part and criteria.
// It is done within the planner's call, whose answer says when it failed; the others go on.
func (s *Service) startJoin(ctx context.Context, p *TaskPlan, i int) {
	t := &p.Tasks[i]
	ctx, cancel := context.WithTimeout(causality.WithContext(context.WithoutCancel(ctx), t.Causal), taskStartTimeout)
	defer cancel()
	has, err := s.join(ctx, *t, s.isMain(ctx, p.Conversation))
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		s.logf("task %s: join of %s: %v", t.ReuseTodo, short(t.Agent.Session), err)
		t.Error = clip(oneLine(s.startFailureText(ctx, t.Machine, err)), 200)
	} else {
		t.StartedAgents = []agents.Ref{{Machine: has.agent.MachineID, Session: has.agent.SessionID}}
		if has.new { // the named one could not come back
			t.Agent, t.Wake, t.NewAgent = nil, "", i18n.T(s.lang(ctx), "assistant-tasks.agent_not_back")
		}
	}
	if err := s.patchPlanTask(ctx, p.ID, i, func(pt *PlanTask) {
		pt.Agent, pt.Wake, pt.NewAgent, pt.StartedAgents, pt.Error = t.Agent, t.Wake, t.NewAgent, t.StartedAgents, t.Error
	}); err != nil {
		s.logf("plan %s: task %d's join: %v", p.ID, i, err)
	}
}

func (s *Service) join(ctx context.Context, t PlanTask, forOwner bool) (seated, error) {
	todo, _ := s.todoNow(t.ReuseTodo)
	am, c, err := s.findAgent(ctx, t.Agent.Machine, t.Agent.Session)
	if err != nil {
		return seated{}, err
	}
	s.adoptMu.Lock()
	todo, part, err := s.memberJoin(ctx, supervisorOf(todo), todo.ID, am, c, t.Title, t.DoneWhen, 0)
	s.adoptMu.Unlock()
	if err != nil {
		return seated{}, err
	}
	var has seated
	text, err := s.seatWords(ctx, t, c, part+"\n\n"+t.Prompt)
	if err == nil {
		ctx, err = s.supervisoryAction(ctx, t.PlannedBy.Machine, t.PlannedBy.Session, am.ID, c.SessionID)
	}
	if err == nil {
		ctx = knowledge.HandingOver(ctx, s.sessionKey(am.ID, c.SessionID), s.taskPlace(t))
		inputID := "plan-join-" + randomHex(16)
		has, err = s.seat(withMember(ctx, c.SessionID), todo, taskSeatRequest{text: text, inputID: inputID, mode: seatReplace, forOwner: forOwner,
			send: func(ctx context.Context, c proto.Session) error { return s.sendSeatedPlan(ctx, c, text, inputID) }})
	}
	if err != nil && !seatUncertain(err) {
		if undo := s.undoJoin(context.WithoutCancel(ctx), todo.ID, TodoAgent{MachineID: am.ID, SessionID: c.SessionID}, ""); undo != nil {
			s.logf("task %s: member %s: undo: %v", todo.ID, short(c.SessionID), undo)
		}
	}
	return has, err
}

// plannedWord is ctx with the word planned task t gives its Agent, as its planner had it when it was planned: refused when the
// owner told that Agent something later that the planner has not read. What they write to the main conversation later
// speaks for no plan made before it.
func (s *Service) plannedWord(ctx context.Context, t PlanTask) (context.Context, error) {
	planner, at := s.ownerInputRef(t.PlannedBy.Machine, t.PlannedBy.Session), time.Time{}
	if t.Queue != nil {
		at = t.Queue.QueuedAt
	}
	a := s.ownerInputs.Action(planner, s.ownerInputRef(t.Agent.Machine, t.Agent.Session), at)
	if word := s.mainOwnerInput(ctx, planner); !word.At.After(at) {
		a.Owner = word
	}
	a.StartedAt = time.Now()
	ctx = ownerfence.WithAction(ctx, a) // checked again at each write to that Agent
	return ctx, s.ownerInputs.CheckContext(ctx)
}

// agentBehind is the to-do planned task t waits behind while the Agent it names is not free for it: the last task
// planned for that Agent before t, unless that one waits for something else itself, else the to-do the Agent is on. ""
// when it is free. queued are the plans that wait for a start.
func (s *Service) agentBehind(ctx context.Context, t PlanTask, queued []*TaskPlan) string {
	if t.Agent == nil {
		return ""
	}
	earlier := func(a, b PlanTask) bool { // t itself waits behind all the others until it is queued
		if b.Queue == nil {
			return true
		}
		if !a.Queue.QueuedAt.Equal(b.Queue.QueuedAt) {
			return a.Queue.QueuedAt.Before(b.Queue.QueuedAt)
		}
		if a.planID != "" && a.planID == b.planID {
			return a.planIndex < b.planIndex
		}
		return a.TodoID < b.TodoID
	}
	last := PlanTask{}
	for _, p := range queued {
		if p.State != planStarted {
			continue
		}
		for j, peer := range p.Tasks {
			peer.planID, peer.planIndex = p.ID, j
			if peer.Agent == nil || *peer.Agent != *t.Agent || peer.Queue == nil || peer.TodoID == t.TodoID || !earlier(peer, t) || last.TodoID != "" && !earlier(last, peer) {
				continue
			}
			if todo, ok := s.todoNow(peer.TodoID); ok && todo.InPlay() && !reachedSince(todo, peer.Queue.QueuedAt) && len(s.unmetPrerequisites(ctx, peer)) == 0 {
				last = peer
			}
		}
	}
	if last.TodoID != "" {
		return last.TodoID
	}
	if on, busy := s.openTodoOfAgent(t.Agent.Machine, t.Agent.Session); busy && on.ID != t.TodoID && on.ID != t.ReuseTodo && on.ID != t.Supersedes {
		return on.ID
	}
	return ""
}

// waitProblem refuses the first of tasks, a plan's with their to-dos in slots, that would wait for itself: a task waits for
// its prerequisites and for the to-do its named Agent is on, and so does each one that waits in an earlier plan.
func (s *Service) waitProblem(ctx context.Context, tasks []PlanTask, slots []string) (int, error) {
	if !slices.ContainsFunc(tasks, func(t PlanTask) bool { return t.Agent != nil && !t.joins }) {
		return 0, nil
	}
	waits := map[string][]string{}
	add := func(id string, after []string, t PlanTask) {
		waits[id] = slices.Clone(after)
		if t.Agent == nil {
			return
		}
		if on, busy := s.openTodoOfAgent(t.Agent.Machine, t.Agent.Session); busy && on.ID != id && on.ID != t.Supersedes {
			waits[id] = append(waits[id], on.ID)
		}
	}
	for _, p := range s.queueCandidatePlans(ctx) {
		for _, t := range p.Tasks {
			if todo, ok := s.todoNow(t.TodoID); ok && todo.InPlay() && t.Queue != nil {
				add(t.TodoID, s.unmetPrerequisites(ctx, t), t)
			}
		}
	}
	name := map[string]string{}
	for i, t := range tasks {
		if !t.joins {
			add(slots[i], t.After, t)
		}
		if t.ReuseTodo == "" {
			name[slots[i]] = fmt.Sprintf("#%d", i+1) // it has no ID yet
		}
	}
	for i, id := range slots {
		seen := map[string]bool{}
		var leads func(from string) bool
		leads = func(from string) bool {
			seen[from] = true
			return slices.ContainsFunc(waits[from], func(next string) bool { return next == id || !seen[next] && leads(next) })
		}
		for _, first := range waits[id] {
			if first != id && leads(first) {
				return i, proto.RefuseWork(proto.WorkErrorDependencyCycle, fmt.Errorf("agent: this task and %s would wait for each other, as an Agent named for one is still on the other; name a free Agent, or close one of them first", cmp.Or(name[first], first)))
			}
		}
	}
	return 0, nil
}

// endReplacedWork stops what the Agent task t names still does for the to-do t replaces: the stop that closing that one
// asked for leaves an Agent alone once it has its next task.
func (s *Service) endReplacedWork(ctx context.Context, t PlanTask) {
	old, _ := s.todoNow(t.Supersedes)
	if !slices.ContainsFunc(old.Agents, func(a TodoAgent) bool { return a.MachineID == t.Agent.Machine && a.SessionID == t.Agent.Session }) {
		return
	}
	if err := (supervisionCancellation{s}).Cancel(ctx, t.Agent.Machine, t.Agent.Session); err != nil {
		s.logf("task %s: stop %s for %s: %v", old.ID, short(t.Agent.Session), t.TodoID, err)
	}
}

// seatNamed links the Agent plan task t names to its to-do before anything is sent, so that no other task takes it
// meanwhile. The Agents that rested on the to-do leave it. It returns what the Agent is told first: the line that starts
// a new task, and the record of a to-do it takes over.
func (s *Service) seatNamed(ctx context.Context, todo Todo, t *PlanTask) (opening string, err error) {
	s.adoptMu.Lock()
	defer s.adoptMu.Unlock()
	switch behind := s.agentBehind(ctx, *t, s.queueCandidatePlans(ctx)); {
	case behind != "":
		return "", &requestBlocked{[]string{behind}} // another task reached it since the check
	case s.joinsWork(ctx, *t):
		return "", &requestBlocked{} // the Agent it takes over from went back to work
	}
	to := *t.Agent
	if s.activeTodoOf(to.Machine, to.Session) == todo.ID { // it is the to-do's own Agent, or this start is a retry
		return "", nil
	}
	c, _ := s.session(ctx, to.Machine, to.Session)
	next := prompts.TaskNext{Todo: todo.ID}
	if last := s.agentTodos(ctx)[[2]string{to.Machine, to.Session}]; last.closed {
		next.Last, next.Since = last.id, last.at.In(s.location(ctx)).Format(toolTimeLayout)
	}
	if dir := t.Cwd; c.Cwd != "" && dir != c.Cwd {
		next.Cwd = dir
	}
	opening = prompts.RenderTaskNext(next)
	resting := slices.DeleteFunc(slices.Clone(todo.Agents), func(a TodoAgent) bool { return !a.Active() || a.Source == sourceLeader })
	if before, worked := previousWorker(todo, to); worked && t.ReuseTodo != "" {
		prior, _ := s.session(ctx, before.MachineID, before.SessionID)
		opening += "\n\n" + prompts.RenderTaskSuccessor(*s.taskSeatRecord(todo, prior, before))
	}
	t.startedAgent, t.seatPrevious = c.Agent, resting
	err = s.linkPlanAgent(ctx, *t, to.Machine, to.Session, false)
	t.seatPrevious = nil
	if err != nil {
		return "", err
	}
	c.MachineID = to.Machine
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { // what it did before is no work on this
		v.Control.ResetLiveness([]proto.Session{c}, time.Now().UTC())
		return true
	}); err != nil {
		s.logf("task %s: supervision of %s: %v", todo.ID, short(to.Session), err)
	}
	return opening, nil
}

// previousWorker is the Agent that worked on t last, other than the one named.
func previousWorker(t Todo, except agents.Ref) (TodoAgent, bool) {
	t.Agents = slices.DeleteFunc(slices.Clone(t.Agents), func(a TodoAgent) bool {
		return a.StartError != "" || a.MachineID == except.Machine && a.SessionID == except.Session
	})
	return workerAgent(t)
}

// seatWords is what Agent c, which is there already, is told of plan task t: text and whatever else a new Agent's first
// message has.
func (s *Service) seatWords(ctx context.Context, t PlanTask, c proto.Session, text string) (string, error) {
	if t.Agent != nil && t.Guarded && !s.roomAllowsWorker(ctx, t.RoomID, c) {
		return "", i18n.Err("assistant-models.err_permission_mode_unsupported")
	}
	if len(t.Resources) != 0 {
		text += "\n\n" + prompts.RenderTaskResources(t.Resources)
	}
	if len(t.DoneWhen) != 0 && !t.joins { // a member's part names its criteria
		text += "\n\n" + prompts.RenderTaskDoneWhen(t.DoneWhen)
	}
	text, err := s.withStandingAuthorizations(ctx, t.Machine, t.Cwd, text)
	if err != nil {
		return "", err
	}
	if len(t.Attachments)+len(t.Mentioned) > 0 { // they end the message
		text = withAttachments(text, s.handAttachments(ctx, t.AttachFrom, t.Machine, t.Attachments, t.Mentioned))
	}
	return text, nil
}

// ---- possible parents ----

// planParents is what the task_plan tool adds to its answer about the plan's new to-dos that stand alone while an open
// parent of the same conversation has an open subtask planned in their repository; "" when there is none. A hint: only
// the planner knows whether the work serves that parent's goal. A folder outside a repository is
// no sign of it: all kinds of work start in one workspace root.
func (s *Service) planParents(ctx context.Context, self string, tasks []PlanTask) string {
	alone := slices.DeleteFunc(slices.Clone(tasks), func(t PlanTask) bool {
		todo, ok := s.todoNow(t.TodoID)
		return !ok || todo.PartOf != "" || t.ReuseTodo != "" || t.Repo == ""
	})
	if len(alone) == 0 {
		return ""
	}
	parents, parentOf, plans := map[string]prompts.PlanParent{}, map[string]string{}, map[string]bool{}
	todoRead := s.todos.Read()
	for id, t := range todoRead.Entries() {
		if parent := todoRead.Item(t.PartOf); t.DoneAt == nil && parent != nil && parent.DoneAt == nil && parent.Origin == self {
			parents[parent.ID] = prompts.PlanParent{ID: parent.ID, Title: parent.Title, Open: parents[parent.ID].Open + 1}
			parentOf[id], plans[t.PlanID] = parent.ID, true
		}
	}
	todoRead.Close()
	type place struct{ parent, machine, repo string }
	planned := map[place]bool{}
	for id := range plans {
		if p, err := s.loadPlan(ctx, id); err == nil {
			for _, t := range p.Tasks {
				planned[place{parentOf[t.TodoID], t.Machine, t.Repo}] = true
			}
		}
	}
	var found []prompts.PlanParent
	for _, t := range alone {
		for _, id := range slices.Sorted(maps.Keys(parents)) {
			if planned[place{id, t.Machine, t.Repo}] {
				p := parents[id]
				p.Task = t.TodoID
				found = append(found, p)
			}
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "\n\n" + prompts.RenderPlanParents(found)
}
