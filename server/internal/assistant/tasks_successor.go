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
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

var errTaskAgentsStopped = errors.New("every agent of this task has stopped and is read-only: nothing was sent")

func liveTaskAgents(agents []proto.Session) []proto.Session {
	return slices.DeleteFunc(agents, stoppedAgent)
}

type taskSeatMode uint8

const (
	seatDeliver taskSeatMode = iota
	seatResume
	seatReplace
)

type taskSeatRequest struct {
	text, inputID, why string
	plan               *PlanTask
	retry              bool
	mode               taskSeatMode
	forOwner           bool
	guard              func(Todo) bool
	binding            *proto.LaunchBinding
	send               func(context.Context, proto.Session) error
	hint               proto.Session
}

type seated struct {
	agent   proto.Session
	new     bool
	receipt proto.ToolResult
}

// seat delivers to the task's occupant or starts its replacement under the same task start claim.
func (s *Service) seat(ctx context.Context, t Todo, req taskSeatRequest) (result seated, err error) {
	if req.plan == nil && req.mode != seatDeliver {
		deadline := time.Now().Add(taskStartWait())
		for {
			start, claimed := s.claimTaskStart(t.ID)
			if claimed {
				defer func() {
					_, uncertain := errors.AsType[*uncertainTaskStart](err)
					s.taskWorkflow.FinishStart(t.ID, start, result.agent, uncertain)
				}()
				break
			}
			c, uncertain, completed := start.Wait(time.Until(deadline))
			switch {
			case !completed:
				return seated{}, i18n.Err("assistant-tasks.route_starting")
			case uncertain:
				return seated{}, i18n.Err("assistant-tasks.route_waited_unconfirmed")
			default:
				req.hint = c
				ctx = context.WithoutCancel(ctx)
			}
			if !time.Now().Before(deadline) {
				return seated{}, i18n.Err("assistant-tasks.route_starting")
			}
		}
	}
	current, ok := s.todoNow(t.ID)
	if !ok {
		return seated{}, managerstore.ErrTodoNotFound
	}
	if current.Origin != t.Origin || req.guard != nil && !req.guard(current) {
		return seated{}, managerstore.ErrTodoCompleted
	}
	if req.mode == seatReplace {
		resolved, launch, recoverErr := s.reconcileTaskSeat(ctx, current)
		own := req.plan != nil && launch.PlanID != "" && launch.PlanID == req.plan.planID && launch.PlanIndex == req.plan.planIndex
		switch {
		case recoverErr != nil && own:
			return seated{}, unconfirmedTaskSeat(recoverErr)
		case recoverErr != nil:
			return seated{}, recoverErr
		case resolved.SessionID != "" && own:
			return seated{agent: resolved}, nil // the launch carried this plan's text: its Agent has it already
		case resolved.SessionID != "":
			current, _ = s.todoNow(t.ID)
			req.hint = resolved
		}
	}
	if req.plan == nil {
		member, _ := ctx.Value(memberKey{}).(string)
		if member != "" {
			current = onlyMember(current, member)
			if len(current.Agents) == 0 || !current.Agents[0].Active() {
				return seated{}, managerstore.ErrTodoChanged
			}
		} else {
			current, err = s.forMember(ctx, current)
			if err != nil {
				return seated{}, err
			}
		}
	}
	t = current
	c, previous, err := s.seatOccupant(ctx, t, req)
	if err != nil {
		return seated{}, err
	}
	usable, err := s.seatMatches(ctx, t, req.plan, c)
	if err != nil {
		return seated{}, err
	}
	if c.SessionID != "" && usable {
		if req.hint.SessionID != "" {
			current, _ := s.todoNow(t.ID)
			if !taskSeatLinked(current, c) {
				return seated{}, managerstore.ErrTodoChanged
			}
		}
		if exitText(req.text) && seatStopped(c) {
			return seated{}, i18n.Err("assistant-tasks.route_agents_exited")
		}
		if !seatStopped(c) {
			err := req.send(ctx, c)
			if err == nil || req.plan == nil || sendUnknown(err) {
				return seated{agent: c}, err
			}
			cause, ended := proto.StopUnknown, false
			if errCode(err) == proto.CodeAgentStopped { // it ended since its computer listed it
				cause, ended = s.stoppedAfterSend(ctx, c.MachineID, c.SessionID)
			}
			if !ended && !req.givesUp(err) {
				return seated{agent: c}, err
			}
			for _, a := range t.Agents {
				if a.Active() && a.MachineID == c.MachineID && a.SessionID == c.SessionID {
					previous = append(previous, a)
				}
			}
			if ended {
				c = endedAgent(c, cause)
			}
		}
		if req.mode != seatDeliver && seatStopped(c) {
			receipt, reused, resumeErr := s.resumeTaskSeat(ctx, t, c, req)
			if reused || resumeErr != nil {
				return seated{agent: c, receipt: receipt}, resumeErr
			}
		}
	}
	if req.mode != seatReplace {
		return seated{}, errTaskAgentsStopped
	}
	if exitText(req.text) || t.Cancelled() {
		return seated{}, i18n.Err("assistant-tasks.route_agents_exited")
	}
	if req.plan != nil {
		return s.launchTaskSeat(ctx, t, c, previous, req.plan, req.retry)
	}
	if len(previous) == 0 {
		return seated{}, agentUnavailable("assistant-tasks.route_no_agent")
	}
	prior := previous[0]
	for _, link := range previous {
		if link.MachineID == c.MachineID && link.SessionID == c.SessionID {
			prior = link
			break
		}
	}
	task, err := s.taskSeatPlan(ctx, t, c, prior, req.text)
	if hubClosedTask(&t) {
		task.seatClosedAt = t.DoneAt
	}
	if err != nil {
		return seated{}, err
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskStartTimeout)
	defer cancel()
	result, err = s.launchTaskSeat(sctx, t, c, previous, &task, false)
	if task.admissionRelease != nil {
		defer task.admissionRelease()
	}
	linkCtx, linkCancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer linkCancel()
	if err == nil {
		return result, s.fillTaskSeat(linkCtx, t, task, result.agent)
	}
	if _, uncertain := errors.AsType[*uncertainTaskStart](err); uncertain && hubClosedTask(&t) {
		s.reopenSeatedTask(linkCtx, t, result.agent)
	}
	return result, err
}

// fillTaskSeat puts the Agent a message on task t started in its seat: linked in place of the Agents it replaces, the
// accepted task open again, its held-back first input delivered. Each step can run again until the launch is ended.
func (s *Service) fillTaskSeat(ctx context.Context, t Todo, task PlanTask, agent proto.Session) error {
	if err := s.linkPlanAgent(ctx, task, agent.MachineID, agent.SessionID, true); err != nil {
		return unconfirmedTaskSeat(err)
	}
	if sameSeatClosure(t, task.seatClosedAt) {
		s.reopenSeatedTask(ctx, t, agent)
	}
	s.ensureSupervisor(ctx, t.ID)
	if err := s.deliverTaskFirstInput(ctx, t.ID, agent.MachineID, agent.SessionID, task.preparedSession); err != nil {
		return unconfirmedTaskSeat(err)
	}
	if err := s.taskWorkflow.EndSeatLaunch(ctx, task.seatLaunch); err != nil {
		return unconfirmedTaskSeat(err)
	}
	return nil
}

func seatStopped(c proto.Session) bool {
	return stoppedAgent(c) || agentguard.ExitedTerminal(c) ||
		c.Capabilities != nil && c.Capabilities.StopCause == proto.StopUser ||
		c.Archived && (c.Capabilities == nil || !c.Capabilities.Send)
}

// seatOccupant projects the retained links and the machine's current observations together. An absent row
// is replaceable only after an explicit deletion or removal of its computer.
func (s *Service) seatOccupant(ctx context.Context, t Todo, req taskSeatRequest) (proto.Session, []TodoAgent, error) {
	var live, stopped []proto.Session
	var previous []TodoAgent
	lists := machineSessions{}
	supervisorSeat := len(todoWorkingMembers(t)) == 0
	if req.plan != nil {
		supervisorSeat = req.plan.Role == roleLeader
	}
	for _, a := range t.Agents {
		if !a.Active() || a.StartError != "" {
			continue
		}
		lead := isTodoSupervisorRow(t, a)
		if lead && !supervisorSeat || req.plan != nil && supervisorSeat && !lead {
			continue
		}
		l := s.listIn(ctx, lists, a.MachineID)
		if l.err != nil && !errors.Is(l.err, ErrNoDevice) {
			return proto.Session{}, nil, i18n.Err("assistant-tasks.route_offline")
		}
		i := slices.IndexFunc(l.list, func(c proto.Session) bool { return c.SessionID == a.SessionID })
		var c proto.Session
		switch {
		case i >= 0:
			c = l.list[i]
		case req.hint.MachineID == a.MachineID && req.hint.SessionID == a.SessionID && !s.sessionDeleted(ctx, a.MachineID, a.SessionID):
			// The completed start is positive evidence for this current link until the inventory catches up.
			c = req.hint
		case errors.Is(l.err, ErrNoDevice) || s.sessionDeleted(ctx, a.MachineID, a.SessionID):
			previous = append(previous, a)
			continue
		default:
			return proto.Session{}, nil, i18n.Err("assistant-tasks.route_offline")
		}
		c.MachineID = cmp.Or(c.MachineID, a.MachineID)
		if owner := s.activeTodoOf(c.MachineID, c.SessionID); owner != "" && owner != t.ID {
			return proto.Session{}, nil, managerstore.ErrTodoAgentAssigned
		}
		if seatStopped(c) {
			stopped = append(stopped, c)
			previous = append(previous, a)
		} else {
			live = append(live, c)
		}
	}
	if len(live) > 0 {
		c := pickTaskAgent(live)
		matches, err := s.seatMatches(ctx, t, req.plan, c)
		if err != nil || matches {
			return c, nil, err
		}
		stopped = append(stopped, c)
		for _, running := range live {
			if !seatReplaceable(running, true) {
				return proto.Session{}, nil, notReusable(t.ID, "its agent is still working on the previous model or workspace")
			}
			for _, a := range t.Agents {
				if a.Active() && a.MachineID == running.MachineID && a.SessionID == running.SessionID {
					previous = append(previous, a)
					break
				}
			}
		}
	}
	slices.SortStableFunc(previous, func(a, b TodoAgent) int { return b.LinkedAt.Compare(a.LinkedAt) })
	if len(stopped) > 0 {
		return pickTaskAgent(stopped), previous, nil
	}
	return proto.Session{}, previous, nil
}

// seatMatches reports whether c, an Agent of task t, can take plan as it is. The workspace is the same when its seat's link
// recorded the requested folder and it sits there or in that folder's main checkout.
func (s *Service) seatMatches(ctx context.Context, t Todo, plan *PlanTask, c proto.Session) (bool, error) {
	if plan == nil || c.SessionID == "" || plan.Agent != nil && plan.Agent.Machine == c.MachineID && plan.Agent.Session == c.SessionID {
		return true, nil // the Agent the planner named does it as it is
	}
	if plan.NewAgent != "" {
		return false, nil // the planner wants a new one
	}
	linked := ""
	for _, a := range t.Agents {
		if a.Active() && a.MachineID == c.MachineID && a.SessionID == c.SessionID {
			linked = a.Cwd
		}
	}
	if plan.AssignedRole != "" {
		role, err := s.roles.Of(ctx, s.canonical(c.MachineID), c.SessionID)
		if err != nil || role != plan.AssignedRole {
			return false, err
		}
	}
	return plan.Machine == c.MachineID && plan.Cwd == tasks.SeatCheckout(plan.Repo, linked, c) &&
		(plan.Launcher == "" || plan.Launcher == c.Launcher) &&
		(plan.Model == "" || plan.Model == c.Model || c.RequestedModel != nil && plan.Model == *c.RequestedModel) &&
		(plan.Effort == "" || plan.Effort == c.Effort) && (plan.Permission == "" || plan.Permission == c.PermissionMode) &&
		plan.Tier == "" && plan.ContextPolicy == nil && plan.Speed == "" && plan.Ultracode == nil &&
		len(plan.Workers) == 0, nil
}

func (s *Service) resumeTaskSeat(ctx context.Context, t Todo, c proto.Session, req taskSeatRequest) (proto.ToolResult, bool, error) {
	m, ok := s.device(ctx, c.MachineID)
	if !ok || !m.Reachable {
		return proto.ToolResult{}, false, machineOffline(c.MachineID)
	}
	if observer, ok := ownerfence.ObserverOf(ctx); ok {
		var err error
		ctx, err = s.supervisoryAction(ctx, observer.Machine, observer.Session, c.MachineID, c.SessionID)
		if err != nil {
			return proto.ToolResult{}, false, err
		}
	}
	var delegated bool
	var err error
	if req.mode == seatResume {
		delegated, err = s.resumeCheck(ctx, t.Origin, m, c, false)
	} else {
		delegated, err = s.resumeEligibility(ctx, m, c, req.forOwner)
	}
	if err != nil {
		if proto.WorkRefusalCode(err) == proto.WorkErrorResumeRefused || seatResumeImpossible(err) {
			return proto.ToolResult{}, false, nil
		}
		return proto.ToolResult{}, false, err
	}
	params := sendParamsWithInputID(c.SessionID, s.withTodoDecisions(ctx, t.ID, req.text), req.inputID)
	if req.binding != nil {
		putAgentContext(params, req.binding)
	}
	receipt, err := s.resumeAndSendOnTask(ctx, t.Origin, m, c, delegated, params, cmp.Or(req.why, s.moreWorkReason(ctx)), req.text, "", t.ID)
	if req.givesUp(err) && !sendUnknown(err) {
		return proto.ToolResult{}, false, nil
	}
	return receipt, true, err
}

func seatResumeImpossible(err error) bool {
	switch errCode(err) {
	case proto.CodeNoFolder, proto.CodeWorkdirGone, proto.CodeResumeUnknown, "resume_not_allowed":
		return true
	}
	return false
}

// givesUp reports whether err says that the Agent cannot do what req asks. A planned task also leaves one whose full
// context could not be compacted; any other sender is told so.
func (req taskSeatRequest) givesUp(err error) bool {
	return seatResumeImpossible(err) || req.plan != nil && errCode(err) == proto.CodeCompactFailed
}

func (s *Service) taskSeatPlan(ctx context.Context, t Todo, c proto.Session, prior TodoAgent, text string) (PlanTask, error) {
	machine := cmp.Or(c.MachineID, prior.MachineID)
	task := PlanTask{Title: t.Title, TodoID: t.ID, ReuseTodo: t.ID, Machine: machine,
		Cwd: cmp.Or(c.Cwd, prior.Cwd), Repo: c.RepoRoot, Launcher: cmp.Or(c.Launcher, c.Agent, prior.Agent),
		Model: c.Model, Effort: c.Effort, Permission: cmp.Or(c.PermissionMode, proto.ModeDefault), Prompt: text, PartOf: t.PartOf, After: t.After}
	if c.Cwd != "" && c.Cwd == c.RepoRoot {
		task.Cwd = cmp.Or(prior.Cwd, task.Cwd)
	}
	if c.RequestedModel != nil {
		task.Model = *c.RequestedModel
	}
	if p, i, err := s.currentPlanAssignment(ctx, t); err == nil {
		before := p.Tasks[i]
		known := before.Machine == machine && before.knowsSeat(prior, cmp.Or(prior.Cwd, c.Cwd))
		if known && (c.RepoRoot == "" || c.Cwd == before.Repo) {
			task.Cwd, task.Repo = before.Cwd, before.Repo
		}
		task.Phase = before.Phase
	}
	if prior.Source == sourceLeader {
		task.Role = roleLeader
	} else if prior.Source == sourceWorker {
		task.Parent = prior.Via
	}
	role, err := s.roles.Of(ctx, s.canonical(prior.MachineID), prior.SessionID)
	task.AssignedRole = role
	return task, err
}

// knowsSeat reports whether the folder of t, a task as its plan has it, is the one Agent a works in. a's link puts it in
// cwd: that folder, or only its main checkout when a is t's own Agent, which opens there. Another member has a folder of
// its own, maybe in another repository.
func (t *PlanTask) knowsSeat(a TodoAgent, cwd string) bool {
	part, given := t.memberPart(), a.Assignment
	own := part == nil && given == nil || part != nil && given != nil && part.Title == given.Title
	return t.Repo != "" && (cwd == t.Cwd || cwd == t.Repo && own)
}

func (s *Service) launchTaskSeat(ctx context.Context, todo Todo, prior proto.Session, previous []TodoAgent, task *PlanTask, retry bool) (seated, error) {
	task.seatPrevious, task.seatRecord = previous, &prompts.TaskSuccessor{}
	if task.Agent != nil && task.Repo == "" && task.Cwd == prior.Cwd { // its folder was gone when it was planned
		task.Repo = prior.RepoRoot
	}
	if len(previous) != 0 && (task.Agent == nil || task.ReuseTodo != "") {
		task.Title = todo.Title
		index := slices.IndexFunc(previous, func(a TodoAgent) bool {
			return a.MachineID == prior.MachineID && a.SessionID == prior.SessionID
		})
		link := previous[max(0, index)]
		if task.Agent != nil { // the one named for it cannot come back; the record is of the Agent before
			if before, worked := previousWorker(todo, *task.Agent); worked {
				link = before
				prior, _ = s.session(ctx, link.MachineID, link.SessionID)
			}
		}
		task.seatRecord = s.taskSeatRecord(todo, prior, link)
	} else if follows, ok := s.todoNow(task.Follows); ok || task.Agent != nil {
		did, _ := workerAgent(follows)
		if task.Agent != nil {
			did = TodoAgent{MachineID: task.Agent.Machine, SessionID: task.Agent.Session}
		}
		if c, there := s.session(ctx, did.MachineID, did.SessionID); task.Agent != nil || !there { // it cannot go on, or be read
			task.seatRecord = s.taskSeatRecord(follows, c, did)
			task.seatRecord.Todo, task.seatRecord.Earlier = "", follows.ID
		} else {
			task.seatRecord.Follows, task.seatRecord.FollowsTitle, task.seatRecord.FollowsAgent = follows.ID, follows.Title, did.SessionID
		}
	}
	mid, sid, err := s.startTaskAgent(ctx, task, retry)
	if task.fillsSeat() && seatUncertain(err) {
		return seated{}, unconfirmedTaskSeat(err)
	}
	return seated{agent: proto.Session{MachineID: mid, SessionID: sid, Cwd: task.home(), Agent: task.startedAgent}, new: sid != ""}, err
}

// homed reports whether t's Agent fills a seat, whose home is its repository's main checkout. A workspace prepared for the
// task and a folder its start creates open as they are.
func (t *PlanTask) homed() bool {
	return t.seatRecord != nil && !t.CreateDir
}

// home is the folder t's Agent opens in. Cwd stays the one the work is in, on whichever computer t lands.
func (t *PlanTask) home() string {
	if t.homed() && t.directory.Is(t.Machine, t.Cwd) {
		return t.directory.Home()
	}
	return t.Cwd
}

// homeSeat has the computer t landed on say where its folder's repository is. Dispatch asked already, unless t moved since
// or was read back from its plan. Without an answer the Agent opens in the folder itself.
func (s *Service) homeSeat(ctx context.Context, t *PlanTask) {
	if !t.homed() || t.directory.Is(t.Machine, t.Cwd) {
		return
	}
	if said := s.taskWorkflow.ResolveRepository(ctx, t.Machine, t.Cwd, t.Repo); said.Is(t.Machine, t.Cwd) {
		t.directory, t.Repo = said, said.Repository
	}
}

// firstWords are t's text as its Agent gets it: behind the record of the seat it takes over, and the worktree its work is
// in when it opens elsewhere.
func (t *PlanTask) firstWords() string {
	if t.seatRecord == nil {
		return t.Prompt
	}
	record := *t.seatRecord
	if t.home() != t.Cwd {
		record.Worktree = t.Cwd
	}
	if record.Todo == "" && record.PreviousID == "" && record.Worktree == "" && record.Follows == "" {
		return t.Prompt
	}
	record.Text = t.Prompt
	return prompts.RenderTaskSuccessor(record)
}

func (s *Service) taskSeatRecord(t Todo, prior proto.Session, link TodoAgent) *prompts.TaskSuccessor {
	p := &prompts.TaskSuccessor{Todo: t.ID, Title: t.Title, Notes: clip(t.Notes, 2000), Previous: cmp.Or(prior.Title, link.Title),
		PreviousID: link.SessionID, LastReply: clip(prior.LastText, 2000), Lead: link.Source == sourceLeader}
	if brief, ok := s.briefOfTodo(t.ID); ok {
		p.Brief = brief.ID
	}
	if t.Supervision != nil {
		p.Criteria = t.Supervision.DoneWhen
	}
	return p
}

// Keep the node's original result available to callers while giving the owner a localized explanation.
type uncertainTaskStart struct {
	i18n.Message
	cause error
}

func unconfirmedTaskSeat(err error) error {
	if _, doubted := errors.AsType[*uncertainTaskStart](err); doubted {
		return err
	}
	return &uncertainTaskStart{Message: i18n.Message{Key: "assistant-tasks.route_start_unconfirmed", Args: i18n.Args{"reason": err}}, cause: err}
}

func (e *uncertainTaskStart) Unwrap() error { return e.cause }

// seatUncertain reports whether a failed seat start may have reached an Agent all the same.
func seatUncertain(err error) bool {
	_, doubted := errors.AsType[*uncertainTaskStart](err)
	return doubted || sendUnknown(err) || errCode(err) == "identity_conflict"
}

func (s *Service) claimTaskStart(id string) (*tasks.Start, bool) {
	return s.taskWorkflow.ClaimStart(id)
}

func (s *Service) endTaskStart(id string, start *tasks.Start, agent proto.Session) {
	s.taskWorkflow.FinishStart(id, start, agent, false)
}

func (s *Service) taskStartOnWay(id string) bool {
	_, starting := s.taskWorkflow.StartStatus(id)
	return starting
}

var taskStartWait = func() time.Duration { return taskStartTimeout + time.Minute }

func (s *Service) startPlannedSeat(ctx context.Context, plan *PlanTask, retry, forOwner bool) (string, string, error) {
	t, ok := s.todoNow(plan.TodoID)
	if !ok && plan.TodoID != "" { // removed since it was planned: its Agent would work for nobody
		return "", "", managerstore.ErrTodoNotFound
	}
	if !plan.fillsSeat() {
		result, err := s.launchTaskSeat(ctx, t, proto.Session{}, nil, plan, retry)
		return result.agent.MachineID, result.agent.SessionID, err
	}
	if err := s.checkRequestStart(ctx, *plan); err != nil {
		return "", "", err
	}
	text := plan.Prompt
	var c proto.Session
	if plan.Agent != nil {
		var err error
		if ctx, err = s.plannedWord(ctx, *plan); err != nil {
			return "", "", err // nothing of it is stopped or linked
		}
		s.endReplacedWork(ctx, *plan)
		opening, err := s.seatNamed(ctx, t, plan)
		if err != nil {
			return "", "", err
		}
		t, _ = s.todoNow(plan.TodoID)
		text = strings.TrimSpace(opening + "\n\n" + text)
		c, _ = s.session(ctx, plan.Agent.Machine, plan.Agent.Session)
		ctx = knowledge.HandingOver(ctx, s.sessionKey(plan.Agent.Machine, plan.Agent.Session), s.taskPlace(*plan)) // the rules of its repository come along
	}
	text, err := s.seatWords(ctx, *plan, c, text)
	if err != nil {
		return "", "", err
	}
	// An Agent that goes on takes the plan's lineage as a new one does. The input ID makes this its own turn: a resume
	// without one reads as the session's opening input again and keeps that turn's trust (causalSend).
	ctx = causality.WithContext(ctx, plan.Causal)
	inputID := fmt.Sprintf("plan-input-%s-%d", plan.planID, plan.planIndex)
	result, err := s.seat(ctx, t, taskSeatRequest{plan: plan, retry: retry, text: text, inputID: inputID, mode: seatReplace, forOwner: forOwner,
		send: func(ctx context.Context, c proto.Session) error {
			return s.sendSeatedPlan(ctx, c, t.ID, text, inputID)
		},
	})
	plan.seatReused = err == nil && !result.new
	switch {
	case plan.Agent == nil:
	case result.new:
		plan.Agent, plan.Wake, plan.NewAgent = nil, "", i18n.T(s.lang(ctx), "assistant-tasks.agent_not_back")
	case err != nil && !seatUncertain(err): // nothing reached it: the to-do is not its own
		leave := slices.DeleteFunc(slices.Clone(t.Agents), func(a TodoAgent) bool {
			return !a.Active() || a.MachineID != plan.Agent.Machine || a.SessionID != plan.Agent.Session
		})
		if undo := s.releaseStoppedAgents(context.WithoutCancel(ctx), t.ID, leave); undo != nil {
			s.logf("task %s: let %s go: %v", t.ID, short(plan.Agent.Session), undo)
		}
	}
	return result.agent.MachineID, result.agent.SessionID, err
}

// fillsSeat: t goes to an Agent that is there already, or into the place of one. Its start is claimed and what it
// launches reserved, so that nothing is sent or launched twice.
func (t PlanTask) fillsSeat() bool { return t.ReuseTodo != "" || t.Agent != nil }

func (s *Service) sendSeatedPlan(ctx context.Context, c proto.Session, todoID, text, inputID string) error {
	params := sendParamsWithInputID(c.SessionID, s.withTodoDecisions(ctx, todoID, text), inputID)
	if contextFull(c) && agentguard.Compactable(c) {
		params["compact_if_full"] = true
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), compactSendWait) // longer than a start gets
		defer cancel()
	}
	return s.call(ctx, c.MachineID, DeviceSessionSend, params, nil)
}

// seatReplaceable keeps a worker's seat while input can still reach it.
// A dormant runtime can resume on send but has no running turn to displace.
func seatReplaceable(c proto.Session, allowIdle bool) bool {
	if c.Undelivered != nil && slices.ContainsFunc(*c.Undelivered, func(m proto.UndeliveredMessage) bool {
		return m.State == proto.UndeliveredWaiting
	}) {
		return false
	}
	idle := c.Status == proto.StatusIdle || c.Status == proto.StatusDone
	return (c.Archived || notRunning(c) || allowIdle && idle) && !c.Starting && !c.BackgroundWorking &&
		c.PendingInteractions == 0 && !c.AwaitsReply && !c.OwnerNeedsYou && len(c.Queued) == 0
}

// Restore is fenced with reopening so an in-flight native archive cannot leave
// a task reopened with its still-archived occupant.
func (s *Service) prepareTaskReopen(ctx context.Context, t Todo) (func(), error) {
	c, previous, err := s.seatOccupant(ctx, t, taskSeatRequest{})
	if err != nil {
		return nil, err
	}
	if c.SessionID == "" {
		if len(previous) == 0 {
			return nil, agentUnavailable("assistant-tasks.route_no_agent")
		}
		return func() {}, nil
	}
	release, err := s.prepareAgentSessionInput(ctx, c.MachineID, c.SessionID)
	if seatResumeImpossible(err) {
		return func() {}, nil
	}
	return release, err
}

func (s *Service) seatLaunchRecord(ctx context.Context, task PlanTask, machine, session, agent string) managerstore.TaskSeatLaunch {
	source, via := task.linkSource()
	launch := managerstore.TaskSeatLaunch{
		Agent: managerstore.TodoAgentRow{TodoID: task.TodoID, MachineID: machine, SessionID: session, Agent: agent,
			Title: task.Title, Cwd: task.Cwd, Source: source, Via: via},
		PlanID: task.planID, PlanIndex: task.planIndex, Causal: managerstore.CausalFrom(ctx),
		Role: task.AssignedRole, ClosedAt: task.seatClosedAt, CanSettleAt: time.Now().Add(nodeStartBudget),
	}
	if b := task.preparedSession; b != nil {
		launch.LaunchID = b.LaunchID
	}
	for _, old := range task.seatPrevious {
		launch.Previous = append(launch.Previous, managerstore.TodoAgentRow{MachineID: old.MachineID, SessionID: old.SessionID, LinkedAt: old.LinkedAt})
	}
	return launch
}

// seatNotStarted is why a reserved launch brought up no Agent, as its computer says.
type seatNotStarted struct{ error }

func (e seatNotStarted) Unwrap() error { return e.error }

// launchedSeat asks the computer of a reserved launch what became of it: the Agent that came up, or seatNotStarted once
// none did. Any other error leaves the launch open.
func (s *Service) launchedSeat(ctx context.Context, launch managerstore.TaskSeatLaunch) (proto.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, agentStartListTimeout)
	defer cancel()
	next := launch.Agent
	none := seatNotStarted{i18n.Err("assistant-tasks.start_not_recorded", i18n.Args{"machine": s.machineName(next.MachineID)})}
	rows, err := s.sessions(ctx, next.MachineID)
	if errors.Is(err, ErrNoDevice) {
		return proto.Session{}, none
	}
	if err != nil {
		return proto.Session{}, unconfirmedTaskSeat(err)
	}
	i := slices.IndexFunc(rows, func(c proto.Session) bool { return tasks.SeatSession(launch, c) })
	if i < 0 {
		if s.sessionDeleted(ctx, next.MachineID, next.SessionID) ||
			!time.Now().Before(launch.CanSettleAt) && s.nodeNeverStartedSeat(ctx, next) {
			return proto.Session{}, none
		}
		return proto.Session{}, i18n.Err("assistant-tasks.route_waited_unconfirmed")
	}
	c := rows[i]
	if c.Starting {
		return proto.Session{}, i18n.Err("assistant-tasks.route_starting")
	}
	if c.StartError != "" {
		return proto.Session{}, seatNotStarted{sessionStartErr(c)}
	}
	c.MachineID = next.MachineID
	return c, nil
}

// awaitLaunchedSeat looks for the Agent of t's reserved launch on m, whose answer was lost with cause. A plan's start runs
// in the background and waits as any plan start does: the ordinary window, and after a dropped link until the computer is
// back and its own start budget is over. A message somebody waits for and a start that waited for its prerequisites get
// one look. Nothing is launched again, and a launch that stays open is settled later (settleSeatLaunches).
func (s *Service) awaitLaunchedSeat(ctx context.Context, t *PlanTask, m Device, cause error, sentAt time.Time) (proto.Session, error) {
	var none seatNotStarted
	look := func(ctx context.Context) (proto.Session, bool) {
		c, err := s.launchedSeat(ctx, t.seatLaunch)
		return c, err == nil || errors.As(err, &none)
	}
	wait := func(until time.Time) (proto.Session, bool) {
		return s.taskWorkflow.ReconcileStart(ctx, tasks.AdoptionWindow{
			Minimum: taskStartAdoptWait, Poll: taskStartAdoptPoll, Final: taskStartFinalAdoptTimeout, Until: until}, look)
	}
	var found proto.Session
	settled := false
	if t.planID == "" || t.startWithoutReplay() {
		found, settled = look(context.WithoutCancel(ctx))
	} else if found, settled = wait(time.Time{}); !settled && s.startLinkDown(ctx, m.ID, cause) && s.waitMachineBack(ctx, m.ID) {
		found, settled = wait(startMayHaveArrived(cause, sentAt))
	}
	switch {
	case none.error != nil:
		return proto.Session{}, none.error
	case !settled:
		return proto.Session{}, unconfirmedTaskSeat(cause)
	}
	s.logf("task %s: start answered late on %s; its reserved launch is %s", t.TodoID, m.ID, found.SessionID)
	return found, nil
}

// reconcileTaskSeat checks a reserved identity before any caller considers a second launch: the Agent it brought up takes
// the seat, and one that never came up lets the seat go.
func (s *Service) reconcileTaskSeat(ctx context.Context, t Todo) (proto.Session, managerstore.TaskSeatLaunch, error) {
	launch, err := s.taskWorkflow.SeatLaunch(ctx, t.ID)
	if err != nil || launch.Agent.SessionID == "" {
		return proto.Session{}, launch, err
	}
	agent, err := s.launchedSeat(ctx, launch)
	if _, none := errors.AsType[seatNotStarted](err); none {
		return proto.Session{}, launch, s.taskWorkflow.EndSeatLaunch(ctx, launch)
	}
	if err == nil {
		err = s.fillLaunchedSeat(ctx, t, launch, agent)
	}
	if err != nil {
		return proto.Session{}, launch, err
	}
	return agent, launch, nil
}

// fillLaunchedSeat ends a reserved launch whose Agent was found after its answer was lost, as the answer would have.
func (s *Service) fillLaunchedSeat(ctx context.Context, t Todo, launch managerstore.TaskSeatLaunch, agent proto.Session) error {
	conversation, task, err := s.launchedTask(ctx, t, launch, agent)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(causality.WithContext(context.WithoutCancel(ctx), task.Causal), taskFailTimeout)
	defer cancel()
	if launch.PlanID != "" {
		_, err = s.finishPlanStart(ctx, conversation, task, agent.MachineID, agent.SessionID, nil, time.Now(), false)
	} else {
		err = s.fillTaskSeat(ctx, t, task, agent)
	}
	if err != nil {
		return unconfirmedTaskSeat(err)
	}
	s.retractStartUnknown(ctx, t.ID)
	return nil
}

type seatPreparedStore interface {
	TaskSessionBinding(context.Context, string) (*assistantwire.SessionBinding, error)
}

// launchedTask is what a reserved launch was for, as its start had it, and the conversation it belongs to.
func (s *Service) launchedTask(ctx context.Context, t Todo, launch managerstore.TaskSeatLaunch, agent proto.Session) (string, PlanTask, error) {
	var task PlanTask
	conversation, next := t.Origin, launch.Agent
	if launch.PlanID != "" {
		plan, err := s.loadPlan(ctx, launch.PlanID)
		if err != nil {
			return "", task, err
		}
		if launch.PlanIndex >= len(plan.Tasks) {
			return "", task, errTaskNotInPlan
		}
		conversation, task = plan.Conversation, plan.Tasks[launch.PlanIndex]
	}
	task.planID, task.planIndex = launch.PlanID, launch.PlanIndex
	task.TodoID, task.ReuseTodo, task.Title = next.TodoID, next.TodoID, next.Title
	task.Machine, task.Cwd, task.startedAgent = next.MachineID, next.Cwd, next.Agent
	task.AssignedRole, task.Causal = launch.Role, causality.FromLineage(launch.Causal)
	task.Role, task.Parent = "", ""
	switch next.Source {
	case sourceLeader:
		task.Role = roleLeader
	case sourceWorker:
		task.Parent = next.Via
	}
	for _, old := range launch.Previous {
		task.seatPrevious = append(task.seatPrevious, TodoAgent{MachineID: old.MachineID, SessionID: old.SessionID, LinkedAt: old.LinkedAt})
	}
	task.seatLaunch, task.seatClosedAt = launch, launch.ClosedAt
	task.seatReused = t.HoldsSeat(TodoAgent{MachineID: agent.MachineID, SessionID: agent.SessionID, Source: next.Source, Via: next.Via}, task.seatPrevious)
	if t.DoneAt != nil && !sameSeatClosure(t, launch.ClosedAt) {
		return conversation, task, nil // the task ended meanwhile: its Agent is owed no input
	}
	if store := storeOf[seatPreparedStore](s)(); store != nil {
		binding, err := store.TaskSessionBinding(ctx, cmp.Or(launch.LaunchID, next.SessionID))
		if err != nil {
			return "", task, err
		}
		if binding != nil && (binding.State == assistantwire.SessionReady || binding.State == assistantwire.SessionPrepared) {
			task.preparedSession = binding
		}
	}
	return conversation, task, nil
}

// launchedSeats are the sessions of machine that a task's reserved launch brought up, with that task's ID.
func (s *Service) launchedSeats(ctx context.Context, machine string, sessions []proto.Session) map[string]string {
	launches, err := s.taskWorkflow.SeatLaunches(ctx)
	if err != nil {
		s.logf("tasks: open seat launches: %v", err)
	}
	seats := map[string]string{}
	for _, launch := range launches {
		if !s.sameMachine(launch.Agent.MachineID, machine) {
			continue
		}
		for _, c := range sessions {
			if tasks.SeatSession(launch, c) {
				seats[c.SessionID] = launch.Agent.TodoID
			}
		}
	}
	return seats
}

// settleSeatsSoon settles the launches of seats (launchedSeats) that no start waits for any more and whose Agent is on no
// task yet. A launch on its way ends itself, and what a seated Agent is still owed waits for the next round of
// settleSeatLaunches.
func (s *Service) settleSeatsSoon(machine string, seats map[string]string) {
	for session, id := range seats {
		if s.taskStartOnWay(id) || s.activeTodoOf(machine, session) != "" {
			continue
		}
		s.taskStarting.Add(1)
		go func() {
			defer s.taskStarting.Add(-1)
			s.settleTaskSeat(s.runCtx(), id)
		}()
	}
}

// seatSettleWindow bounds how long past its computer's own start budget a reserved launch is looked for unasked. After it
// the launch stays reserved and told as unconfirmed; a session list that shows its Agent, a message or a plan settles it.
const seatSettleWindow = admissionQueueMaxWait

// settleSeatLaunches is one round over the reserved launches whose answer was lost.
func (s *Service) settleSeatLaunches(ctx context.Context) {
	if s.ensureTodosLoaded(ctx) != nil {
		return
	}
	launches, err := s.taskWorkflow.SeatLaunches(ctx)
	if err != nil {
		s.logf("tasks: open seat launches: %v", err)
		return
	}
	for _, launch := range launches {
		if time.Now().Before(launch.CanSettleAt.Add(seatSettleWindow)) {
			s.settleTaskSeat(ctx, launch.Agent.TodoID)
		}
	}
}

// settleTaskSeat ends task id's reserved launch once no start waits for it: its Agent takes the seat, or the task shows
// that none came up. It never launches; a launch that is still open past its computer's budget is told as unconfirmed.
func (s *Service) settleTaskSeat(ctx context.Context, id string) {
	start, claimed := s.claimTaskStart(id)
	if !claimed {
		return
	}
	var agent proto.Session
	var doubt error
	defer func() { s.taskWorkflow.FinishStart(id, start, agent, doubt != nil) }()
	t, ok := s.todoNow(id)
	launch, err := s.taskWorkflow.SeatLaunch(ctx, id)
	if err != nil {
		s.logf("task %s: read its launch: %v", id, err)
	}
	if !ok || err != nil || launch.Agent.SessionID == "" {
		return
	}
	found, err := s.launchedSeat(ctx, launch)
	if none, ok := errors.AsType[seatNotStarted](err); ok {
		s.tellSeatNotStarted(ctx, t, launch, none.error)
		return
	}
	if doubt = err; doubt != nil {
		if !time.Now().Before(launch.CanSettleAt) {
			s.signalSeatUnconfirmed(id, launch.Agent.MachineID, i18n.T(s.lang(ctx), "assistant-tasks.request_unconfirmed"))
		}
		return
	}
	if doubt = s.fillLaunchedSeat(ctx, t, launch, found); doubt != nil {
		s.logf("task %s: seat the agent of its late launch: %v", id, doubt)
		return
	}
	agent = found
	s.logf("task %s: its launch answered late; %s/%s has the seat", id, found.MachineID, short(found.SessionID))
}

// tellSeatNotStarted lets the seat of a launch that brought up no Agent go, and shows it: a plan's task as a failed start,
// a message's on the task's card.
func (s *Service) tellSeatNotStarted(ctx context.Context, t Todo, launch managerstore.TaskSeatLaunch, cause error) {
	conversation, task, err := s.launchedTask(ctx, t, launch, proto.Session{})
	if err == nil {
		err = s.taskWorkflow.EndSeatLaunch(ctx, launch)
	}
	if err != nil {
		s.logf("task %s: end its launch: %v", t.ID, err)
		return
	}
	s.logf("task %s: its launch on %s brought up no agent: %v", t.ID, launch.Agent.MachineID, cause)
	if launch.PlanID != "" {
		task.seatLaunch = managerstore.TaskSeatLaunch{}
		_, _ = s.finishPlanStart(ctx, conversation, task, "", "", cause, launch.CanSettleAt.Add(-nodeStartBudget), false)
		return
	}
	s.retractStartUnknown(ctx, t.ID)
	s.noteOnTask(ctx, conversation, t.ID, i18n.T(s.lang(ctx), "assistant-tasks.failed_start", i18n.Args{"reason": s.startFailureText(ctx, launch.Agent.MachineID, cause)}))
}

// seatUnconfirmed tells that plan task t may or may not have reached an Agent: on the task's card, and to who supervises
// it. Nothing is sent or started again. Its launch, when it was one, stays reserved for settleSeatLaunches.
func (s *Service) seatUnconfirmed(ctx context.Context, conversation string, t PlanTask, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer cancel()
	s.logf("task %s: seat launch unconfirmed: %v", t.TodoID, cause)
	if t.Queue != nil && !t.Queue.Claimed { // it got past the admission gate: that wait is over
		s.clearAdmissionQueue(ctx, t.planID, t.planIndex, t.TodoID)
	}
	text := i18n.T(s.lang(ctx), "assistant-tasks.request_unconfirmed")
	if t.seatLaunch.Agent.SessionID == "" { // it went to an Agent already there
		text = i18n.T(s.lang(ctx), "assistant-tasks.seat_send_unconfirmed", i18n.Args{"reason": oneLine(i18n.Localize(cause, s.lang(ctx)))})
	}
	s.noteOnTask(ctx, conversation, t.TodoID, text)
	s.signalSeatUnconfirmed(t.TodoID, t.Machine, text)
}

// signalSeatUnconfirmed raises the one signal of a task's unconfirmed start. Its Agent found later takes it back
// (retractStartUnknown).
func (s *Service) signalSeatUnconfirmed(id, machine, text string) {
	s.signal(superviseSignal{Todo: id, Machine: machine, Kind: sigWorkerFault, FaultKind: taskleader.FaultStartUnknown,
		Key: "start-unknown@" + id, Detail: text, At: time.Now()})
}

// noteOnTask puts a line of Persona's own on the card of task id.
func (s *Service) noteOnTask(ctx context.Context, conversation, id, text string) {
	if _, err := s.appendFeed(ctx, conversation, feedRouted, id, map[string]string{"text": text, "from": routedFromAssistant}); err != nil {
		s.logf("task %s: feed: %v", id, err)
	}
}

func taskSeatLinked(t Todo, c proto.Session) bool {
	return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
		return a.Active() && a.MachineID == c.MachineID && a.SessionID == c.SessionID
	})
}

// No transcript alone proves nothing. The node reports unknown_session only after
// it has loaded its records and excluded live and starting sessions.
func (s *Service) nodeNeverStartedSeat(ctx context.Context, next managerstore.TodoAgentRow) bool {
	params := map[string]any{"session_id": next.SessionID, "limit": 1}
	err := s.call(ctx, next.MachineID, assistantwire.DeviceSessionItems, params, nil)
	refusal, ok := errors.AsType[*rpc.Error](err)
	if !ok || refusal.Code != proto.CodeNotFound {
		return false
	}
	var reply struct {
		Reason string `json:"reason"`
	}
	return json.Unmarshal(refusal.Data, &reply) == nil && reply.Reason == proto.NotFoundUnknownSession
}

func sameSeatClosure(t Todo, at *time.Time) bool {
	return at != nil && hubClosedTask(&t) && t.DoneAt.Equal(*at)
}
