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

	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
)

const (
	machineFixed    = tasks.MachineFixed
	machineFlexible = tasks.MachineFlexible
)

func (t *PlanTask) normalizeMachinePolicy() (err error) {
	t.MachinePolicy, err = tasks.NormalizeMachinePolicy(t.MachinePolicy, t.backendWorkspace())
	return err
}

// moveTo puts t in directory cwd of machine. What a computer said of the folder t leaves (Repo, directory) is about that
// folder alone and stays behind.
func (t *PlanTask) moveTo(machine, cwd string) {
	if t.Machine != machine || t.Cwd != cwd {
		t.Machine, t.Cwd, t.Repo, t.directory = machine, cwd, "", tasks.Directory{}
	}
}

func (s *Service) placeTask(ctx context.Context, t *PlanTask) bool {
	machine, directory, ok := s.taskWorkflow.Locate(ctx, t.Machine, t.Cwd)
	t.moveTo(machine, directory)
	return ok
}

func (s *Service) healthyPlace(ctx context.Context, t *PlanTask) bool {
	placement, moved := s.taskWorkflow.PlaceHealthy(ctx, tasks.Placement{
		Machine: t.Machine, Directory: t.Cwd, Policy: t.MachinePolicy, Launcher: t.Launcher, Model: t.Model,
		Role: roleOf(t), Project: t.Project, Repo: t.Repo, Why: t.Why, Reroute: t.Reroute,
	})
	t.moveTo(placement.Machine, placement.Directory)
	t.Why, t.Reroute = placement.Why, placement.Reroute
	return moved
}

func (s *Service) leaderOnWorkMachine(t *PlanTask, m Device) error {
	return s.taskWorkflow.CheckLeader(t.Role, m)
}

func (t *PlanTask) noteWhy(note string) {
	t.Why = tasks.NotePlacement(t.Why, note)
}

// admitTaskLauncher applies the owner's machine scope to a task's launcher and workspace: the folder its work is in, and
// the one its Agent opens in.
func (s *Service) admitTaskLauncher(ctx context.Context, t *PlanTask, m Device, launcher string) error {
	for _, dir := range slices.Compact([]string{t.Cwd, t.home()}) {
		if err := s.settings(ctx).LaunchPolicy.Admit(launchpolicy.Dispatch{Machine: m.ID, Home: m.Home, Cwd: dir,
			Launcher: launcher, Tags: launchpolicy.TaskTags(roleOf(t), false, t.Project, t.Repo)}); err != nil {
			return err
		}
	}
	return nil
}

// fitTaskLauncher holds t's resolved launcher (params, resolveStart's) to what m has (fitLauncher): a default m lacks
// is swapped for one it has, which t then names, without a tier that no longer applies, and its why says so. An
// explicit tier (or a policy preset) whose launcher m lacks is refused there instead, with no swap and no start
// (#12032). It also reports what the resolved launcher runs (startAgent: its agent type, and whether it runs with
// Allow all), using the same launcher list rather than another probe.
func (s *Service) fitTaskLauncher(ctx context.Context, t *PlanTask, m Device, own startPick, params map[string]any) (startAgent, error) {
	// The owner's scope for m, when planned and again before each start; a resolved workspace was checked as planned.
	if t.WorkspaceResolved == nil {
		if err := s.admitTaskLauncher(ctx, t, m, t.Launcher); err != nil {
			return startAgent{}, err
		}
	}
	note, agent, err := s.fitNewLauncher(ctx, m, own, params)
	if err != nil {
		return agent, err
	}
	if resolved, _ := params["launcher"].(string); t.WorkspaceResolved == nil && resolved != "" && resolved != t.Launcher {
		if err := s.admitTaskLauncher(ctx, t, m, resolved); err != nil {
			return startAgent{}, err
		}
	}
	if note == "" {
		return agent, nil
	}
	t.Launcher, _ = params["launcher"].(string)
	t.Model, _ = params["model"].(string)
	t.Effort, _ = params["effort"].(string)
	t.Speed, _ = params["speed"].(string)
	t.Tier = ""
	t.startNamed.launcher, t.startNamed.noModel = true, t.Model == ""
	t.noteWhy(note)
	return agent, nil
}

// holdTask records effect commands that its node cannot gate.
func (s *Service) holdTask(ctx context.Context, machine string, t *PlanTask) {
	t.Unenforced = nil
	if nodes, ok := s.physicalDevices().(nodeAnnouncer); len(s.hello(ctx).Agents.EffectGate.Commands) > 0 && (!ok || !nodes.NodeAnnounced(machine, nodeproto.EffectGate)) {
		t.Unenforced = append(t.Unenforced, "effect_commands")
	}
}

// taskDirectoryExists checks the mapped directory before a flexible task changes machines. Missing, denied or
// unreadable paths (including a node too old to answer fs.stat) keep that machine out of the detour.
func (s *Service) taskDirectoryExists(ctx context.Context, machine, dir string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var res struct {
		Stats []struct {
			Path string `json:"path"`
			Kind string `json:"kind"`
		} `json:"stats"`
	}
	if err := s.call(ctx, machine, "fs.stat", map[string]any{"paths": []string{dir}}, &res); err != nil {
		return false
	}
	return len(res.Stats) == 1 && res.Stats[0].Path == dir && res.Stats[0].Kind == "dir"
}

// startTaskAgent starts the agent for t on its machine (another when its launcher does not work there: t says which)
// and answers the machine's id and the session's: the machine it reached is the one the agent is linked to (looking it
// up again after the start could find another, or none). A failed start counts against the launcher there.
func (s *Service) startTaskAgent(ctx context.Context, t *PlanTask, retry bool) (mid, sid string, err error) {
	if t.Causal.Trust != "" {
		ctx = causality.WithContext(ctx, t.Causal)
	}
	t.startedAgent = ""
	t.preparedSession = nil
	defer func() {
		if t.preparedSession != nil && err != nil && !startResultUnknown(err) && (!t.fillsSeat() || !seatUncertain(err)) {
			s.restoreUnpreparedSession(context.WithoutCancel(ctx), t, map[string]any{})
		}
	}()
	if err := s.checkClaimedGatewayStart(ctx, *t); err != nil {
		return "", "", err
	}
	if err := s.checkRequestStart(ctx, *t); err != nil {
		return "", "", err
	}
	if err := t.normalizeMachinePolicy(); err != nil {
		return "", "", err
	}
	// Keep the caller's picks so retries resolve current defaults without inheriting the previous fit.
	if t.callerPick == nil {
		own := t.launchPick()
		t.callerPick = &own
	}
	caller := *t.callerPick
	if t.startFilled.any() {
		t.Launcher, t.Model, t.Effort, t.Speed, t.Tier = caller.launcher, caller.model, caller.effort, caller.speed, caller.tier
		t.Permission, t.Ultracode = caller.permission, copyBool(caller.ultracode)
	}
	t.startFilled, t.startNamed = startFill{}, startNamed{}
	// A self-planning constraint applies only while a policy rule asks for it on this try.
	t.planFirst = false
	params := map[string]any{"model_source": planModelSource(*t), "launcher": t.Launcher, "model": t.Model, "effort": t.Effort, "speed": t.Speed, "tier": t.Tier, "context_policy": t.ContextPolicy}
	// Apply the preset before resolving the start, then apply the other defaults after the fit.
	defaults, withDefaults := s.taskStartDefaults(ctx, t)
	presetNote := ""
	if withDefaults {
		presetNote = s.applyStartPreset(ctx, t, caller, defaults, params)
	}
	// The owner's temporary default, below the caller's own pick and a policy preset; passed over once expired.
	if p, note, ok := s.settings(ctx).LaunchPolicy.Start(launchpolicy.Pick{Launcher: caller.launcher, Model: caller.model, Tier: caller.tier}, time.Now()); ok && !t.startFilled.preset {
		if _, err := s.tierModel(ctx, p.Tier); p.Tier != "" && err != nil {
			t.noteWhy("launch policy passed over: " + err.Error())
		} else { // decided like a preset: not stored as the task's own pick, so a later try follows the policy again
			params["model"], params["tier"], t.Tier, t.startFilled.preset = p.Model, p.Tier, p.Tier, true
			t.noteWhy(note)
		}
	}
	own, err := s.resolveStart(ctx, params)
	if err != nil {
		return "", "", err
	}
	if t.defaulted || t.Launcher == "" {
		own.launcher, t.defaulted = "", true // filled in from a default, by this try or an earlier one
	}
	t.Launcher, _ = params["launcher"].(string)
	t.Model, _ = params["model"].(string)
	t.Effort, _ = params["effort"].(string)
	t.Speed, _ = params["speed"].(string)
	s.healthyPlace(ctx, t)
	m, ok := s.machineByName(ctx, t.Machine)
	if !ok {
		return "", "", fmt.Errorf("unknown machine %q", t.Machine)
	}
	if assistantWorkspace(m, t.Cwd) {
		return "", "", i18n.Err("rpc-errors.agent_assistant_workspace")
	}
	if err := s.leaderOnWorkMachine(t, m); err != nil {
		return "", "", err
	}
	if !m.Reachable {
		return "", "", machineOffline(m.Name)
	}
	if err := s.deferGatewayStart(ctx, t, m, own, params, retry); err != nil {
		return "", "", err
	}
	release, err := s.admitTaskStart(ctx, t)
	if err != nil {
		return "", "", err
	}
	t.admissionRelease = release
	defer func() {
		// A failure before the caller takes ownership of the claim releases it here; the success path keeps it on the
		// task for runPlanTaskStart to release after linking.
		if err != nil && t.admissionRelease != nil {
			t.admissionRelease()
			t.admissionRelease = nil
		}
	}()
	if m.ID != t.Machine { // a flexible reroute inside the gate: every later step must use the machine it landed on
		m, ok = s.machineByName(ctx, t.Machine)
		if !ok {
			return "", "", fmt.Errorf("unknown machine %q", t.Machine)
		}
		if err := s.leaderOnWorkMachine(t, m); err != nil {
			return "", "", err
		}
		if !m.Reachable {
			return "", "", machineOffline(m.Name)
		}
	}
	s.homeSeat(ctx, t) // t has landed: no later step moves it
	fit, err := s.fitTaskLauncher(ctx, t, m, own, params)
	if err != nil {
		return "", "", err
	}
	if err := checkHostLauncher(params, fit); err != nil {
		return "", "", err
	}
	s.selectNativeHost(ctx, m, fit, params)
	t.Model, _ = params["model"].(string)
	if err := checkStartSpeed(params, fit, ""); err != nil {
		return "", "", err
	}
	configuredMode, _ := params["permission_mode"].(string)
	delete(params, "permission_mode")
	switch s.holdTask(ctx, m.ID, t); {
	case t.Permission == "" && configuredMode != "" && fit.supportsPermissionMode(configuredMode):
		t.Permission = configuredMode
	case fit.allowAllOver(t.Permission):
		t.Permission = "bypassPermissions"
	}
	if withDefaults { // only what the task left open, after the fit, which may itself have filled some in
		s.applyStartExtras(ctx, t, caller, defaults, fit.agent, params, presetNote)
	}
	if err := s.validateTaskSelection(ctx, m.ID, own, params); err != nil {
		return "", "", err
	}
	t.Model, _ = params["model"].(string)
	if t.MachinePolicy == machineFixed {
		r, bad := s.launcherUnusableFor(ctx, m.ID, s.startLauncher(ctx, t.Launcher), t.Model)
		// A generic failure of an earlier start does not establish a launcher-wide problem.
		// An explicit retry can retest terminal setup through the requested start itself.
		previousStart := r.Source == healthSourceStart && (r.Kind == errKindOther || r.Kind == errKindTimeout)
		if bad && !previousStart && !(retry && r.Kind == errKindNotInTerminal) {
			return "", "", i18n.Err("assistant-tasks.fixed_launcher_unhealthy", i18n.Args{
				"machine": m.ID, "launcher": t.Launcher, "reason": r.Error,
			})
		}
	}
	if err := s.checkRequestStart(ctx, *t); err != nil {
		return "", "", err
	}
	if t.backendWorkspace() {
		if err := s.admitBackendTask(ctx, t); err != nil {
			return "", "", err
		}
		defer func() {
			if err != nil && !startResultUnknown(err) {
				s.releaseUnusedBackendStart(ctx, t)
			}
		}()
	} else if err := s.taskWorkflow.ValidateDirectory(ctx, t.Machine, t.home(), t.CreateDir); err != nil {
		return "", "", err
	}
	prompt := t.firstWords()
	if part := t.memberPart(); part != nil && t.TodoID != "" {
		// one of several Agents on the to-do: its part first, then the task they share
		if todo, ok := s.todoNow(t.TodoID); ok {
			prompt = s.memberBrief(todo, *memberAssignment(*part, time.Time{})) + "\n\n" + part.Prompt + "\n\n" + prompt
		}
	}
	if len(t.Resources) != 0 {
		prompt += "\n\n" + prompts.RenderTaskResources(t.Resources)
	}
	if t.backendWorkspace() {
		rows, err := json.Marshal(t.WorkspaceResolved.Repositories)
		if err != nil {
			return "", "", err
		}
		prompt += "\n\n" + prompts.RenderWorkspaceRepositories(string(rows))
	}
	if t.planFirst {
		prompt += "\n\n" + prompts.RenderPlanFirstTaskConstraint()
	}
	if len(t.DoneWhen) > 0 { // what the supervisor will check (supervise.go)
		prompt += "\n\n" + prompts.RenderTaskDoneWhen(t.DoneWhen)
	}
	driver, capabilities, err := s.taskStartDriver(ctx, t.Role, m.ID, params)
	if err != nil {
		return "", "", err
	}
	var rules []string
	managedRole := capabilities.SupportsManagedRole(t.Role)
	if t.TodoID != "" && !managedRole && !t.supervising && !s.isWorkMachine(m.ID) {
		if entry := s.taskEntry(ctx, m.ID, fit); entry.Terminal() {
			rules = append(rules, prompts.RenderTaskHandoff(entry))
		}
	}
	if t.Role == roleLeader {
		if !managedRole && t.supervising && fit.harness != nil && !fit.harness.PersonaMcp {
			return "", "", fmt.Errorf("launcher %s does not support the supervisor role", t.Launcher)
		}
		// A task that says which language to answer in gets no supervisor role asking for another one.
		canPlan, _ := s.supervisorInstructionTools(ctx, s.isWorkMachine(m.ID))
		rules = append(rules, prompts.RenderTaskLeader(prompts.TaskLeader{
			Language: replylang.ForTask(s.replyLang(ctx, s.hello(ctx).Locale), t.Title, prompt), CanPlan: canPlan,
		}))
	} else if t.TodoID != "" {
		rules = append(rules, prompts.RenderTaskWorker())
	}
	if len(rules) > 0 && len(t.DoneWhen) == 0 {
		rules = append(rules, prompts.RenderReadScope())
	}
	if !s.isWorkMachine(m.ID) { // the owner's standing rules go along with the work, the Agent's first message once
		block, told := s.knowledge.Brief(ctx, s.taskPlace(*t))
		if block != "" {
			rules = append(rules, block)
		}
		defer func() {
			if err == nil && sid != "" && told != nil {
				told(s.sessionKey(mid, sid))
			}
		}()
	}
	// Prior decisions follow the assignment as user context.
	background := ""
	var repoPaths []string
	if t.backendWorkspace() {
		for _, repo := range t.WorkspaceResolved.Repositories {
			if repo.AbsolutePath == t.Cwd {
				continue
			}
			repoPaths = append(repoPaths, repo.AbsolutePath)
		}
	}
	if decisions := s.todoHandoffDecisionsContext(ctx, t.TodoID); decisions != "" {
		background = strings.TrimSpace(background + "\n\n" + decisions)
	}
	if background != "" {
		prompt += "\n\n" + background
	}
	prompt, err = s.withStandingAuthorizations(ctx, m.ID, t.home(), prompt, repoPaths...)
	if err != nil {
		return "", "", err
	}
	prompt = prompts.WithConversationRole(prompt, strings.Join(rules, "\n\n"))
	// Attachments must end the message.
	if len(t.Attachments)+len(t.Mentioned) > 0 {
		handed := s.handAttachments(ctx, t.AttachFrom, m.ID, t.Attachments, t.Mentioned)
		prompt = withAttachments(prompt, handed)
	}
	// Include stored pictures on every start alongside the owner's attachments.
	if t.TodoID != "" {
		if current, ok := s.todoNow(t.TodoID); ok && len(current.Images) > 0 {
			rows, err := s.todoImageContents(ctx, current)
			if err != nil {
				return "", "", err
			}
			params["images"] = todoProtoImages(rows)
		}
	}
	params["cwd"], params["prompt"] = t.home(), prompt
	if t.CreateDir && (t.Workspace == nil || t.Workspace.Mode == workspaceNone) {
		params["create_dir"] = true
	}
	if t.Role == roleLeader {
		title := t.Title
		if root, ok := s.todoNow(t.TodoID); ok {
			title = root.Title
		}
		params["tab_name"] = s.supervisorSessionTitle(ctx, title)
	}
	if t.Model != "" {
		params["model"] = t.Model
	}
	legacyCatalog := supervision.LegacyCatalogStart(fit.harness, capabilities)
	if managedRole || capabilities.SeparateFirstInput || legacyCatalog {
		if err := s.prepareTaskSession(ctx, t, m.ID, params, capabilities.ManagedIDPrefix, legacyCatalog); err != nil {
			return "", "", err
		}
		if managedRole {
			supervision.BindManagedRole(params, *t.preparedSession)
		} else if legacyCatalog {
			params["session_id"] = t.preparedSession.LogicalID
		}
	}
	if w := t.WorkspaceResolved; w != nil && w.WorkspaceID != "" {
		params["workspace_id"] = w.WorkspaceID
		if w.Created || w.Reused {
			params["reopen_worktree_workspace"] = true
		}
	}
	ctx, unlockTaskSpace, err := s.withTaskSpaceStart(ctx, *t, m, params)
	if err != nil {
		return "", "", err
	}
	defer unlockTaskSpace()

	mode := t.Permission
	if mode == "" { // a plan saved before task_plan settled it, or a task started another way (tasks_permission.go)
		mode = proto.ModeBypass
	}
	if t.Guarded { // whatever the plan, a preset or the launcher's habit say, on a first start and on every later one
		if !fit.supportsPermissionMode(proto.ModeDefault) {
			return "", "", i18n.Err("assistant-models.err_permission_mode_unsupported")
		}
		mode = proto.ModeDefault
	}
	params["permission_mode"] = mode
	if t.Ultracode != nil && *t.Ultracode {
		params["ultracode"] = true
	}
	if t.inPane != "" { // a retry in the tab an earlier try did not start in (start_remedy.go)
		params["in_pane"] = t.inPane
	}
	var res struct {
		Session  proto.Session            `json:"session"`
		Terminal *devicewire.TaskTerminal `json:"task_terminal,omitempty"`
	}
	picked, _ := params["launcher"].(string)
	t.TerminalTarget = taskTerminalTarget{}
	terminalToken := ""
	if t.CloseTabOnAccept && !retry && t.inPane == "" {
		terminalToken = newStartSessionID()
		params["task_terminal_token"] = terminalToken
	}
	// Remember the sessions already there, so a start whose answer never comes back can adopt only the session it
	// created (the same reconciliation startAgent gets, tools.go): a slow link can leave the node building the tab
	// after the hub's wait ends (#6540). Its own short bound keeps a slow list out of the start's wait.
	lctx, lcancel := context.WithTimeout(ctx, agentStartListTimeout)
	knownIDs := s.knownSessionIDs(lctx, m.ID)
	lcancel()
	// Reconcile a reserved start by its exact session ID, since tasks can share a directory.
	expectID, _ := params["session_id"].(string)
	if !managedRole && !legacyCatalog {
		expectID = managedStartSessionID(s.launcherCLI(ctx, m.ID, s.startLauncher(ctx, picked)))
	}
	if expectID == "" && (t.Causal.Trust != "" || t.fillsSeat()) {
		if t.preparedSession != nil {
			expectID = t.preparedSession.LogicalID
		} else {
			expectID = newStartSessionID()
		}
	}
	if t.AssignedRole != "" {
		// A derived role binds before the Agent can call anything, so its session id is reserved.
		if expectID == "" {
			expectID = newStartSessionID()
		}
		s.roles.Reserve(s.canonical(m.ID), expectID, t.AssignedRole)
	}
	if expectID != "" {
		params["session_id"] = expectID
	}
	clearStandardSpeed(params)
	s.setPlanThen(ctx, m.ID, params)
	if err := s.checkRequestStart(ctx, *t); err != nil {
		return "", "", err
	}
	if t.fillsSeat() {
		launch := s.seatLaunchRecord(ctx, *t, m.ID, expectID, fit.agent)
		// A prepared launch is known to its computer by its own ID already (SeparateFirstIntent): its first input finds
		// the session by it.
		if nodes, ok := s.physicalDevices().(nodeAnnouncer); ok && t.preparedSession == nil && nodes.NodeAnnounced(m.ID, nodeproto.CreationReceipt) {
			params["creation_id"], params["incarnation"] = expectID, expectID
		}
		if err := s.taskWorkflow.BeginSeatLaunch(ctx, launch); err != nil {
			if errors.Is(err, db.ErrBindingChanged) {
				err = unconfirmedTaskSeat(err)
			}
			return "", "", err
		}
		t.seatLaunch = launch
		defer func() {
			if err == nil || seatUncertain(err) {
				return // what may have come up stays reserved
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
			defer cancel()
			if res.Session.SessionID == "" {
				if _, listErr := s.launchedSeat(cleanup, launch); listErr == nil {
					err = unconfirmedTaskSeat(err) // its computer lists the Agent all the same: it can have the first input
					return
				}
			}
			if clearErr := s.taskWorkflow.EndSeatLaunch(cleanup, launch); clearErr != nil {
				err = errors.Join(err, clearErr)
			}
		}()
	}
	start := func() error {
		if err := s.checkClaimedGatewayStart(ctx, *t); err != nil {
			return err
		}
		if !t.backendWorkspace() {
			return driver.Prepare(ctx, params, &res)
		}
		return s.startBackendTask(ctx, t, params, &res)
	}
	sentAt := time.Now()
	err = start()
	var skipped string
	var refused bool
	for range 2 {
		if reason, no := s.ultracodeRefusal(ctx, err, params); no {
			skipped, refused = reason, true
			delete(params, "ultracode")
			s.logf("task %s: start: %s; starting without ultracode", t.TodoID, skipped)
			if err := s.checkRequestStart(ctx, *t); err != nil {
				return "", "", err
			}
			err = start()
			continue
		}
		break
	}
	if err != nil {
		var stateErr *gatewayQueueStateError
		if err == errGatewayTaskHandled || errors.As(err, &stateErr) {
			return "", "", err
		}
		s.recordStartFailure(ctx, m.ID, s.startLauncher(ctx, picked), err)
		if t.fillsSeat() && !t.backendWorkspace() && seatUncertain(err) {
			sess, err := s.awaitLaunchedSeat(ctx, t, m, err, sentAt)
			if err != nil {
				return "", "", err
			}
			t.startedAgent = cmp.Or(sess.Agent, fit.agent)
			return m.ID, sess.SessionID, nil
		}
		if !t.backendWorkspace() && startResultUnknown(err) {
			if t.startWithoutReplay() {
				if expectID != "" {
					lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentStartListTimeout)
					session, found := s.adoptStartedSession(lookup, m, s.startLauncher(ctx, picked), t.home(), expectID, nil)
					cancel()
					if found {
						t.startedAgent = cmp.Or(session.Agent, fit.agent)
						return m.ID, session.SessionID, nil
					}
				}
				return "", "", err
			}
			// The node may still have built the tab and launched the agent. Ask the machine itself before this is
			// called a failure: an adopted session returns through the normal success path, so the task is linked
			// once, with no failure receipt, retry or reroute (and no duplicate agent on another computer, #6540).
			if sess, ok := s.adoptTaskStartSession(ctx, m, s.startLauncher(ctx, picked), t.home(), expectID, knownIDs); ok {
				s.logf("task %s: start answered late on %s; adopted session %s from the machine's own list", t.TodoID, m.ID, sess.SessionID)
				t.startedAgent = cmp.Or(sess.Agent, fit.agent)
				return m.ID, sess.SessionID, nil
			}
			// Nothing found, and the link took the answer (it closed, or the machine is not reachable now): the
			// node may not have had the start at all. Wait for the link to come back and look once more; still
			// nothing, the caller starts it once again (#7511). A link that stayed up is a busy node: no retry.
			if s.startLinkDown(ctx, m.ID, err) {
				back := s.waitMachineBack(ctx, m.ID)
				if back {
					// A start that may have reached the node is looked for until the node's own start has run out
					// of time, so a retry never opens a second agent beside one still being built (#6540).
					if sess, ok := s.adoptTaskStartSessionUntil(ctx, m, s.startLauncher(ctx, picked), t.home(), expectID, knownIDs, startMayHaveArrived(err, sentAt)); ok {
						s.logf("task %s: start's link dropped; adopted session %s on %s after it reconnected", t.TodoID, sess.SessionID, m.ID)
						t.startedAgent = cmp.Or(sess.Agent, fit.agent)
						return m.ID, sess.SessionID, nil
					}
				}
				return "", "", startLinkLost{err: err, machine: m.Name, back: back}
			}
		}
		return "", "", err
	}
	if t.backendWorkspace() && res.Session.Cwd != t.Cwd {
		return "", "", taskworkspace.Failure("result_mismatch", "start", t.WorkspaceResolved.OperationID, "", t.Cwd)
	}
	if res.Session.SessionID == "" || (managedRole || legacyCatalog) && res.Session.SessionID != expectID ||
		res.Session.MachineID != "" && res.Session.MachineID != m.ID {
		return "", "", &rpc.Error{Code: "identity_conflict", Message: i18n.T(s.lang(ctx), "assistant-tasks.start_identity_conflict")}
	}
	if terminalToken != "" && res.Terminal != nil && res.Terminal.Token == terminalToken &&
		res.Terminal.SessionID == res.Session.SessionID && res.Terminal.PaneID == res.Session.PaneID && !res.Session.Starting {
		t.TerminalTarget = taskTerminalTarget{Machine: m.ID, TaskTerminal: *res.Terminal}
	}
	ran := s.startLauncher(ctx, picked)
	if res.Session.StartError != "" || res.Session.Starting {
		observed := res.Session
		observed.Launcher = ran
		s.followStarts(ctx, DeviceSessions{MachineID: m.ID, Sessions: []proto.Session{observed}})
		if observed.StartError != "" {
			return "", "", sessionStartErr(observed)
		}
	}
	if !res.Session.Starting {
		s.recordStartSuccess(ctx, m.ID, ran)
	}
	if refused { // only once it started here: a task moved elsewhere after a failed start asks again
		off := false
		t.Ultracode = &off // a retry does not ask again
		if t.callerPick != nil {
			t.callerPick.ultracode = copyBool(t.Ultracode) // nor a policy's later rule: off is the task's own now
		}
		t.noteWhy(i18n.T(s.lang(ctx), "assistant-tasks.ultracode_skipped", i18n.Args{"reason": skipped}))
	}
	t.startedAgent = cmp.Or(res.Session.Agent, fit.agent)
	if t.Role != roleLeader {
		title := t.Title
		if res.Session.HerdrTabName() == "" {
			s.nameStartedAgent(ctx, m.ID, res.Session, title)
		}
	}
	return m.ID, res.Session.SessionID, nil
}

// taskStartAdoptWait bounds how long after an unanswered task start the hub asks the machine for the session its
// node may still be creating: a node's tab.create can land after the hub's wait ended (a tab 23 seconds late in
// #6540's incident). taskStartAdoptPoll is the pause between lists. Vars so tests shorten them instead of sleeping
// through the production bounds.
var (
	taskStartAdoptWait         = 30 * time.Second
	taskStartAdoptPoll         = 2 * time.Second
	taskStartFinalAdoptTimeout = time.Minute
)

// adoptTaskStartSession gives a task start whose answer never came back a second opinion from the target machine's
// own session list, reusing startAgent's adoption rule (adoptStartedSession): the start's own session id is matched
// exactly first, then a session absent from the pre-start snapshot, hub-started, a non-assistant agent of the same
// launcher and directory with a fresh sign of life that no open todo links, newest wins. The start's own context may
// be spent, so the reconciliation runs on a detached one. A pre-start snapshot that failed (nil knownIDs) disables
// only the heuristic: the exact expectID still needs no snapshot. With neither a snapshot nor an exact id nothing can
// be adopted, but a nonzero until still holds the retry while the original request may be running. A machine that
// cannot answer confirms nothing: the caller keeps its failure behavior, and nothing is started elsewhere.
func (s *Service) adoptTaskStartSession(ctx context.Context, m Device, launcher, cwd, expectID string, knownIDs map[string]bool) (proto.Session, bool) {
	return s.adoptTaskStartSessionUntil(ctx, m, launcher, cwd, expectID, knownIDs, time.Time{})
}

// adoptTaskStartSessionUntil is adoptTaskStartSession that keeps looking until until when that is later than
// taskStartAdoptWait from now. For a start that may have reached its node (nonzero until), one final lookup uses a
// fresh context after the polling deadline: the last pre-deadline list can just miss the session (#7772).
func (s *Service) adoptTaskStartSessionUntil(ctx context.Context, m Device, launcher, cwd, expectID string, knownIDs map[string]bool, until time.Time) (proto.Session, bool) {
	if knownIDs == nil && expectID == "" && until.IsZero() {
		return proto.Session{}, false
	}
	return s.taskWorkflow.ReconcileStart(ctx, tasks.AdoptionWindow{
		Minimum: taskStartAdoptWait, Poll: taskStartAdoptPoll, Final: taskStartFinalAdoptTimeout, Until: until,
	}, func(ctx context.Context) (proto.Session, bool) {
		return s.adoptStartedSession(ctx, m, launcher, cwd, expectID, knownIDs)
	})
}

// updatePlanTask keeps the machine, directory and why task i of started plan planID runs with now, its actual launch
// permission, and its ultracode when the start went without it. Of its launcher, model, effort, speed and tier it keeps
// the task's own (storedLaunch), not what a tier, Model configuration › Agents or a start-defaults policy filled in on
// this try: a later start reading the task back must not take those for its own choice (#12618).
func (s *Service) updatePlanTask(ctx context.Context, planID string, i int, t PlanTask) {
	launch := t.storedLaunch()
	if err := s.patchPlanTask(ctx, planID, i, func(pt *PlanTask) {
		pt.Machine, pt.Cwd, pt.Repo, pt.Why = t.Machine, t.Cwd, t.Repo, t.Why
		pt.Reroute, pt.Ultracode = t.Reroute, launch.ultracode
		pt.Workspace, pt.WorkspaceResolved, pt.MachinePolicy = t.Workspace, t.WorkspaceResolved, t.MachinePolicy
		pt.WorkspaceInferred, pt.ReservedTodoID = t.WorkspaceInferred, t.ReservedTodoID
		pt.Launcher, pt.Model, pt.Effort, pt.Speed, pt.Tier = launch.launcher, launch.model, launch.effort, launch.speed, launch.tier
		pt.Permission = launch.permission
		pt.Agent, pt.Wake, pt.NewAgent = t.Agent, t.Wake, t.NewAgent
	}); err != nil {
		s.logf("plan %s: %v", planID, err)
	}
}

// placeSupervisor adapts persisted memberships and read-only device queries to the placement domain.
func (s *Service) placeSupervisor(ctx context.Context, task *PlanTask, planned []PlanTask) {
	if strings.TrimSpace(task.Machine) != "" && strings.TrimSpace(task.Cwd) != "" {
		return
	}
	cfg := s.settings(ctx)
	root := firstNonEmpty(task.TodoID, task.ReuseTodo)
	in := supervision.PlacementInput{Machine: strings.TrimSpace(task.Machine), Directory: strings.TrimSpace(task.Cwd), Controller: cfg.MachineID}
	for _, d := range s.devices(ctx) {
		in.Nodes = append(in.Nodes, supervision.PlacementNode{ID: d.ID, Alias: d.Name, Home: d.Home,
			Eligible: (d.Online || d.Reachable) && !s.isWorkMachine(d.ID)})
	}
	var work []supervision.PlacementWork
	var placements []supervision.RepositoryPlace
	if root != "" {
		for _, row := range s.todosOf(ctx, "*") {
			if row.ID != root && workerParentOf(row, root) != root && !slices.Contains(s.ancestorsOf(row), root) {
				continue
			}
			var sources []supervision.PlanLocation
			if row.PlanID != "" {
				if plan, err := s.loadPlan(ctx, row.PlanID); err == nil && plan != nil {
					for _, entry := range plan.Tasks {
						if entry.TodoID == row.ID && entry.Role != roleLeader {
							sources = append(sources, supervision.PlanLocation{Machine: entry.Machine, Directory: entry.Cwd, Repository: entry.Repo})
							if place := entry.WorkspaceResolved; place != nil {
								for _, repo := range place.Repositories {
									placements = append(placements, supervision.RepositoryPlace{ID: repo.RepoID, Machine: place.Machine, Directory: repo.AbsolutePath, Repository: entry.Repo})
								}
							}
						}
					}
				}
			}
			for _, agent := range row.Agents {
				if row.DoneAt == nil && agent.Active() && agent.Source != sourceLeader {
					work = append(work, supervision.PlacementWork{WorkerPlace: supervision.WorkerPlace{
						Machine: agent.MachineID, Directory: agent.Cwd, Primary: row.ID == root}, Plans: sources})
				}
			}
		}
		for _, worker := range planned {
			if worker.Role != roleLeader && (worker.PartOf == root || worker.ReuseTodo == root || s.partOf(worker.PartOf) == root) {
				work = append(work, supervision.PlacementWork{WorkerPlace: supervision.WorkerPlace{
					Machine: worker.Machine, Directory: worker.Cwd, Primary: worker.ReuseTodo == root}})
			}
		}
	}
	placed := supervision.ObservePlacement(ctx, in, work, placements, supervision.PlacementReader{
		CanonicalMachine: s.effectiveMachine,
		Worktree: func(ctx context.Context, machine, dir string) (proto.WorktreeStatus, error) {
			var status proto.WorktreeStatus
			err := s.call(ctx, machine, "worktree.status", map[string]any{"cwd": dir}, &status)
			return status, err
		},
		Workspaces: func(ctx context.Context, machine string) []proto.Workspace {
			var result proto.WorkspacesResponse
			_ = s.call(ctx, machine, "workspaces.list", map[string]any{}, &result)
			return result.Workspaces
		},
		BoundRepositories: func(ctx context.Context) []string {
			set, _ := s.savedTodoRepositories(ctx, root)
			var ids []string
			for _, binding := range set.Repositories {
				ids = append(ids, binding.RepoID)
			}
			return ids
		},
		DefaultDirectory: func(ctx context.Context, machine string) string {
			if cfg.Main != "" && machine == cfg.mainRouteMachine() {
				if main, ok := s.session(ctx, machine, cfg.Main); ok {
					return main.Cwd
				}
			}
			return ""
		},
		LookupTimeout: repoLookup,
	})
	task.Machine = cmp.Or(task.Machine, placed.Machine)
	task.Cwd = cmp.Or(task.Cwd, placed.Directory)
}

// The owner's standing rules (assistant/knowledge) as the manager hands them to Agents: in a new Agent's first message,
// and ahead of the next message to one once they change. A work computer's Agent is handed none: the assistant's context
// does not reach it.

// taskPlace is where task t is, for the owner's rules it is handed: the repositories recognized for it or named, else
// its folder's Git remote, and its words.
func (s *Service) taskPlace(t PlanTask) knowledge.Place {
	named := t.StandingRepos
	if len(named) == 0 && t.RepoHint != "" {
		named = []string{t.RepoHint}
	}
	return knowledge.Place{Named: named, Origin: s.folderOrigin(t.Machine, t.home()), Title: t.Title, Texts: append([]string{t.Title, t.firstWords()}, t.DoneWhen...)}
}

// planRules records on each task which of the owner's rules and L1 catalog pages it is handed, for its plan and task_plan's answer.
func (s *Service) planRules(ctx context.Context, tasks []PlanTask) {
	for i := range tasks {
		if t := &tasks[i]; !s.isWorkMachine(t.Machine) {
			h := s.knowledge.Handout(ctx, s.taskPlace(*t))
			t.StandingRepos, t.Rules, t.Catalog, t.rulesReceipt = h.Repos, h.Names(), h.CatalogIDs(), h.Receipt()
		}
	}
}

// originWait bounds asking a computer for a folder's Git remote; the rules are recognized from the words without it.
const originWait = 3 * time.Second

// folderOrigin asks, when called, for the canonical Git remote of the folder dir on machine.
func (s *Service) folderOrigin(machine, dir string) func(context.Context) string {
	return func(ctx context.Context) string {
		if machine == "" || dir == "" {
			return ""
		}
		ctx, cancel := context.WithTimeout(ctx, originWait)
		defer cancel()
		var id proto.RepositoryIdentity
		if s.call(ctx, machine, "git.status", map[string]any{"cwd": dir, "identity_only": true}, &id) != nil || id.Version != 1 {
			return ""
		}
		return id.Origin
	}
}

// todoPlace is where to-do t's work is, as far as its record tells: the repositories its Agents were told rules for, or
// else its plan recognized, and its words.
func (s *Service) todoPlace(ctx context.Context, t Todo) knowledge.Place {
	var place knowledge.Place
	for _, a := range t.Agents {
		place.Named = append(place.Named, s.knowledge.Repositories(ctx, s.sessionKey(a.MachineID, a.SessionID))...)
	}
	if t.PlanID != "" && len(place.Named) == 0 {
		if plan, err := s.loadPlan(ctx, t.PlanID); err == nil {
			for _, task := range plan.Tasks {
				if task.TodoID == t.ID {
					place.Named = append(place.Named, task.StandingRepos...)
				}
			}
		}
	}
	place.Title = t.Title
	place.Texts = []string{t.Title}
	if t.Supervision != nil {
		place.Texts = append(place.Texts, t.Supervision.DoneWhen...)
	}
	return place
}

// rulesFirst puts the owner's rules of work at place before prompt, the first message of a new Agent on machine, and
// returns what records that the Agent got them.
func (s *Service) rulesFirst(ctx context.Context, machine, prompt string, place knowledge.Place) (string, func(session string)) {
	if s.isWorkMachine(machine) {
		return prompt, func(string) {}
	}
	prompt, told := s.knowledge.First(ctx, prompt, place)
	return prompt, func(session string) { told(s.sessionKey(machine, session)) }
}

// tellRules is params of a message to a session behind what its Agent is to hear of the owner's rules, and what records
// that it heard once the message arrived (nil: nothing to record). Every message goes this way (call), so a change
// reaches an Agent with whatever is said to it next. Main sees a task's rules in todo_get instead.
func (s *Service) tellRules(ctx context.Context, device, method string, params any) (any, func()) {
	p, ok := params.(map[string]any)
	idKey, textKey := "session_id", "text"
	switch {
	case !ok:
		return params, nil
	case method == DeviceSessionSend || method == DeviceSessionSendOnce:
	case method == DeviceSessionStart && p["resume_session_id"] != nil:
		idKey, textKey = "resume_session_id", "prompt"
	default:
		return params, nil
	}
	id, _ := p[idKey].(string)
	text, _ := p[textKey].(string)
	if id == "" || text == "" || id == s.settings(ctx).Main || s.isWorkMachine(device) {
		return params, nil
	}
	said, told := s.knowledge.Message(ctx, s.sessionKey(device, id), text, func() (knowledge.Place, bool) {
		t, ok := s.openTodoOfAgent(s.canonical(device), id)
		if !ok {
			return knowledge.Place{}, false
		}
		place := s.todoPlace(ctx, t)
		for _, a := range t.Agents {
			if s.sessionKey(a.MachineID, a.SessionID) == s.sessionKey(device, id) {
				place.Origin = s.folderOrigin(a.MachineID, a.Cwd)
			}
		}
		return place, true
	})
	if said == text {
		return params, told
	}
	p = maps.Clone(p) // the caller's message stays as it wrote it, so that a retry does not say the rules twice
	p[textKey] = said
	return p, told
}

// inputDelivered reports that a node's answer to a message says it reached the session: not held for an interaction, not
// expired, not unknown.
func inputDelivered(res json.RawMessage) bool {
	var r agentSendReply
	_ = json.Unmarshal(res, &r)
	return !r.InteractionHeld && r.Input.State != proto.InputHeld && r.Input.State != proto.InputExpired &&
		r.Input.State != proto.InputUnconfirmed
}
