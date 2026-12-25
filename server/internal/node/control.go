package node

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"
	"github.com/shannon0321/jarvis/server/internal/node/sessionplace"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
)

// start launches the selected agent in a new herdr tab and waits for its session: `<launcher> --session-id …` (or
// --resume) for Claude Code, waiting until claude is ready; a Codex launcher of the login shell with the first message
// (external_terminal_command.go); pi, the Cursor CLI and the Antigravity CLI with `--model` and the first message delivered once they
// are up (workagent.go); a compatible CLI, or a launcher the user says runs another agent, without Claude's flags
// (start_agent.go).
// workspaceID puts the tab into an existing space (e.g. "new tab next to this agent"); otherwise the workspace named
// after the directory is reused or created.
// tabName names the herdr tab (hub picks one from the first message when the user gave none); empty: agent-<n>.
// newID is the id a new session gets (startAsync picked it already); empty: a fresh one.
// agentType is the agent the user picked for the launcher (claude, codex, omp, pi, cursor, agy); empty: what
// the launcher runs.
func (n *Node) start(ctx context.Context, cwd, launcher, prompt, resume, workspaceID, mode, effort, tabName, newID, agentType string, options ...modelExecution) (_ *proto.Session, startErr error) {
	if id := cmp.Or(resume, newID); id != "" {
		// Until its process is listed, a read of it is an empty page (startingSession): a Resume keeps the record's
		// first start time, and its transcript may be gone (healClaudeRefusalTranscript) or never written (#11450).
		drop := n.startsBegun.begin(id, n.startWait())
		defer func() {
			if startErr != nil {
				drop()
			}
		}()
	}
	execution := executionOption(options)
	if err := checkStartSpeedValue(execution.Speed, resume); err != nil {
		return nil, err
	}
	if proto.IsExternalLauncher(launcher) {
		return nil, externalRefusal(ctx, "adapter_purpose_unsupported")
	}
	// A start named to a failed start's kept tab holds it from here, sync and async alike: newTab uses it, else it is
	// kept again when the start returns (startremedy.go).
	claim, claimErr := n.claimKeptTab(execution.InPane)
	if claimErr != nil {
		return nil, claimErr
	}
	defer claim.release()
	if claim != nil {
		ctx = context.WithValue(ctx, keptClaimKey{}, claim)
	}
	// The effort is checked against the agent this start actually dispatches: an explicit agentType wins over the
	// launcher's name, so a Claude start refuses ultra even on a launcher named codex.
	kind := n.agentKindOf(launcher, agentType)
	if execution.ResumeChoice && resume != "" {
		if n.codexPath(resume) != "" {
			kind = "codex"
		}
	}
	if resume == "" && n.structuredLauncher(launcher, kind) != "" {
		if adoptedPane(ctx) != nil {
			return nil, refusal("runtime_session", "This launcher opens a managed conversation outside the terminal.", nil)
		}
		s, err, _ := n.runtimeStart(ctx, runtimeStartParams{
			Cwd: cwd, CreateDir: execution.CreateDir, Launcher: launcher, AgentType: kind, Prompt: prompt, SessionID: newID, WorkspaceID: workspaceID,
			Model: execution.Model, PermissionMode: mode, Effort: effort, FirstInputDeferred: execution.FirstInputDeferred, TaskWorker: execution.Source.TaskWorker(),
		})
		return s, err
	}
	if kind == agyAgent {
		return nil, errRuntimeAway("Antigravity")
	}
	if err := n.checkExecution(ctx, launcher, kind, execution); err != nil {
		return nil, err
	}
	var argv []string
	codex := false
	if proto.FasterSpeed(execution.Speed) {
		argv, codex = n.codexLauncher(ctx, launcher)
		if err := execution.applyStartSpeed(launcher, kind, codex); err != nil {
			return nil, err
		}
		if execution.ServiceTier != "" {
			if err := n.checkCodexStartSpeed(ctx, launcher, execution.Model, execution.ServiceTier); err != nil {
				return nil, err
			}
		}
	}
	runs, refused := terminalLauncher(launcher, resume) // the Codex App's launcher runs in no terminal (codexapp_new.go)
	if refused != nil {
		return nil, refused
	}
	launcher = runs
	if resume != "" && validID(resume) && n.codexPath(resume) != "" && !n.isAssistantSession(resume) {
		if _, live := n.agent(resume); !live { // a Codex thread nothing runs (codex_resume.go)
			return n.resumeCodexSession(ctx, resume, launcher, prompt, mode, execution)
		} else if execution.ResumeChoice {
			return nil, refusal("resume_not_allowed", i18n.T(i18n.From(ctx), "rpc-errors.codex_send_already_live"), nil)
		} else if mode == "plan" {
			return nil, readonlyStartUnsupported() // CLI flags cannot constrain a process that is already running.
		}
	}
	if resume != "" && n.externalCodex(resume) {
		return nil, refusal("codex_read_only", "不能用启动器恢复外部 Codex 会话", nil)
	}
	cwd, launcher, err := n.checkStartWith(ctx, cwd, launcher, resume, mode, effort, kind, execution.CreateDir && resume == "", resume != "")
	if err != nil {
		return nil, err
	}
	route := harness.BuiltinStartRoute(kind)
	if route != harness.StartClaude && route != harness.StartCodex {
		return nil, fmt.Errorf("unsupported agent type %q", kind)
	}
	if !proto.FasterSpeed(execution.Speed) {
		argv, codex = n.codexLauncher(ctx, launcher)
	}
	if backend := backendLaunchFrom(ctx); backend != nil && codex && mode != "plan" {
		for _, repo := range backend.executor.journal.Repositories {
			argv = append(argv, "--add-dir", repo.CommonDir)
		}
	}
	if mode == "plan" {
		if codex {
			if argv, err = n.codexReadonlyArgs(launcher, argv, mode); err != nil {
				return nil, err
			}
		} else if kind != "claude" {
			// This launcher path has no verified read-only argument mapping.
			return nil, readonlyStartUnsupported()
		}
	}
	if err := n.checkUltracodeStart(ctx, execution.Ultracode, kind); err != nil {
		return nil, err
	}
	if execution.Model != "" {
		agent, err := n.launcherModelCheck(ctx, launcher, execution.Model)
		if err != nil {
			return nil, err
		}
		if agent != "claude" && agent != "codex" {
			return nil, errors.New("普通 Agent 的启动只支持 Claude Code 或 Codex 启动器")
		}
	}
	if resume != "" {
		if a, ok := n.agent(resume); ok {
			if mode == "plan" && a.Agent == "codex" {
				return nil, readonlyStartUnsupported() // A live thread without a local rollout cannot acquire CLI flags either.
			}
			n.starts.recovered(resume)
			return n.sessionFor(resume, a), nil // already running
		}
		// A claude still alive on the session (Claude's desktop app, another terminal, suspended there) refuses: two
		// writers would corrupt its transcript. Otherwise a Claude session resumes in herdr: a terminal opened in the
		// session's worktree (#5548).
		if r := n.openElsewhereRefusal(resume); r != nil { // open in Claude's desktop app or a terminal (openelsewhere.go)
			return nil, r
		}
		if _, _, known := n.runtimes.belongs(resume); known { // a runtime's session, not a terminal's
			return nil, refusal("runtime_session", "这个会话属于另一个工具，请在那里继续，这次没有启动。", nil)
		}
		// An id this computer has no transcript, record or start of is not one to resume, as `claude --resume` would
		// say: started under it, a new conversation would be listed under the id of another, which the manager tells
		// conversations by (a health chat's: #10941). A first start that failed keeps its start or its record (#861)
		// and starts under its id below.
		if kind == "claude" && !codex && !n.resumeKnown(ctx, resume) {
			return nil, resumeUnknown()
		}
	}

	// New sessions start in the host the start named, else herdr.
	launch, err := n.launcherFor(n.startKind(ctx))
	if err != nil {
		return nil, err
	}
	ws, err := n.tabSpace(ctx, launch, cwd, workspaceID)
	if err != nil {
		return nil, err
	}
	if codex {
		if resume != "" { // a Codex thread is resumed above: this id is not one
			return nil, refusal(codexResumeRefused, "找不到这个 Codex 会话的记录，没法接着它：请在电脑上恢复（codex resume）。", nil)
		}
		return nil, errRuntimeAway("Codex")
	}
	if route != harness.StartClaude { // start_agent.go
		if mode != "" || effort != "" {
			return nil, fmt.Errorf("launcher %s does not support permission mode or effort", launcher)
		}
		execution.Effort = effort
		return n.startOtherAgent(ctx, launch, cwd, launcher, kind, prompt, resume, ws, tabName, execution)
	}
	if err := n.codexFunctionLauncher(ctx, launcher, true); err != nil {
		return nil, err
	}
	id := resume
	if id == "" {
		id = newID
	}
	if id == "" {
		id = identity.NewUUID()
	}
	// Persona's hooks: a plugin, or in --settings for a claude that loads none (hooksplugin.go).
	settings, hooks := n.claudeStartSettings(ctx, launcher, "claude", cwd)
	if execution.Source.Role == "" {
		execution.Source.Role = "task_agent"
	}
	execution.Source = sourceSession(execution.Source, id)
	settings, err = n.sourceClaudeSettings(ctx, launcher, cwd, settings, "", execution.Source)
	if err != nil {
		return nil, err
	}
	// No tier alias on the command line for a gateway provider (#10365): its model for that tier, else its default.
	spec := claudeLaunch{Source: execution.Source, Launcher: launcher, Settings: settings, Hooks: hooks, Model: n.claudeModelArg(launcher, execution.Model),
		Plugins: n.claudeLoadsPlugins(ctx)}
	if backend := backendLaunchFrom(ctx); backend != nil && mode != "plan" {
		for _, repo := range backend.executor.journal.Repositories {
			spec.AdditionalDirs = append(spec.AdditionalDirs, repo.CommonDir)
		}
	}
	lineSpec := spec
	if execution.FastMode {
		lineSpec.Settings, err = n.claudeFastModeSettings(ctx, launcher, settings, cwd)
		if err != nil {
			return nil, speedRefusal("agent_speed_unsupported", "Claude Code fast mode settings could not be prepared without replacing the launcher's settings; nothing started")
		}
	}
	created, err := n.newTab(ctx, launch, cwd, ws, tabName, id) // retire.go
	if err != nil {
		return nil, err
	}
	pane := created.Pane.String()
	if name, starting := n.starts.tabCreated(id, sessionplace.Place{Kind: n.hosts.Ref(pane).Kind, SpaceID: cmp.Or(created.SpaceID, ws), SlotID: created.SlotID}); starting {
		n.notifySessionsSoon() // the hub has its new space now, not once Claude is ready (it waits for the shell, the trust dialog)
		if name != "" {
			_ = renameSlot(ctx, launch, created.SlotID, name) // named while the tab was being made
		}
	}

	// A trailing refused turn would be merged into the first new prompt of a resume, so it is cut first: the file's
	// last turn is then clean again. A session whose only turn was refused loses its file and starts under its id.
	if resume != "" {
		n.healClaudeRefusalTranscript(id)
	}
	// A session whose first start failed (claude never came up) has no transcript to resume: start it under its id.
	args := "--session-id " + id
	if resume != "" && n.transcriptPath(id) != "" {
		args = "--resume " + id
	}
	planThen := planThenOf(mode, execution.PlanThen)
	// herdr told it is Claude (hostherdr.go): a launcher that wraps another binary is otherwise not seen as one. The
	// node's directory in front, the assistant's environment left out (agentenv.go).
	shells := n.startPaneShells(ctx, launch, created)
	if workerArgs := harnesspolicy.ClaudeTaskWorkerArgs(mode, execution.Source.TaskWorker()); len(workerArgs) != 0 {
		args += " " + strings.Join(workerArgs, " ")
	}
	line := n.claudeCommandLine(lineSpec, args+modeFlags(mode, effort)+planThenFlags(mode, planThen), shellQuote)
	cmd := withHerdrAgent(typedHerdrAgent(launch, "claude", shells...), line)
	cmd = n.agentStartCommand(cmd, shellQuote, shells...)
	if cdFirst(ctx) { // a launcher switch in a shell that is not in the conversation's folder (launcher_switch.go)
		cmd = cdThen(cwd, cmd, shells...)
	}
	n.notePaneStart(launcher) // not in the agent sandbox unless a managed launcher (agentsandbox.go)
	st := sessions.Record{ModelSource: execution.Source, Pane: pane, Launcher: launcher, Cwd: cwd, StartedAt: time.Now().UTC(), Model: execution.Model, ModelFingerprint: execution.Fingerprint,
		PlanThen: planThen, AwaitingFirstMessage: resume == "" && strings.TrimSpace(prompt) == ""}
	if prev, ok := n.state.Get(id); ok && resume != "" {
		if !prev.StartedAt.IsZero() { // a branch (fork.go) has none: it starts now
			st.StartedAt = prev.StartedAt
		}
		st.Ultracode = prev.Ultracode
		// A switch to another launcher still waits for the next message (launcher_switch.go): a Resume on the launcher
		// the agent ran on keeps it; the switch's own start leaves it for the switch to clear.
		st.PendingSwitch = prev.PendingSwitch
		st.EngineHistory = prev.EngineHistory   // the conversation's earlier stretches (engine_switch.go)
		st.PendingHandoff = prev.PendingHandoff // a handoff still waiting for a message to go in front of (send.go)
	}
	if legs, ok := engineHistoryOf(ctx); ok { // a switch from the other engine starts this one (engine_switch.go)
		st.EngineHistory = legs
	}
	n.putAgentState(ctx, launch, id, st)
	n.noteModes(id, mode, effort) // shown before the first prompt writes them down
	// The fresh shell at rest first: a question its startup files ask would eat the typed line's head (#2570).
	if err := n.settleShell(ctx, pane); err != nil {
		return nil, n.startTabFailed(ctx, launch, created, ws, id, err)
	}
	n.beginUltracodeProcess(id, resume != "", true, time.Now())
	typed, err := n.typeStart(ctx, launch, created, ws, id, cmd, shells...) // typedstart.go
	if err != nil {
		return nil, err
	}
	probe := n.probeFor(ctx, id, launcher, shells)
	probe.typed(typed)
	probe.acceptBypass = mode == proto.ModeBypass || planThen == proto.ModeBypass
	a, err := n.waitReady(ctx, pane, probe)
	if rejected := (*startLineRejected)(nil); errors.As(err, &rejected) {
		// Nothing of it ran: typed once more as it was, once the shell is at rest again. A second refusal ends the start.
		n.logf("start %s: %v; typing it again", id, err)
		err = n.retypeStart(ctx, pane, typed)
		if err == nil {
			a, err = n.waitReady(ctx, pane, probe)
		}
	}
	typed.done()
	if err != nil {
		return nil, n.startTabFailed(ctx, launch, created, ws, id, err)
	}
	if b := backendLaunchFrom(ctx); b != nil && a.Cwd != b.executor.journal.Plan.RootPath {
		if resume == "" {
			err := b.executor.recordLaunchSession(id)
			n.closeNewTab(ctx, launch, created, ws)
			if err != nil {
				return nil, err
			}
		}
		return nil, taskworkspace.Failure("result_mismatch", "start", b.executor.journal.OperationID, "", b.executor.journal.Plan.RootPath)
	}
	n.bindPane(pane, id)
	n.starts.recovered(id)
	_ = launch.NameAgent(ctx, created.Pane, "j-"+id[:6])
	n.holdResume(ctx, launch, pane, id, spec) // herdr's restore resumes it through the launcher (herdrresume.go)
	// The goal goes after the first prompt is in (startgoal.go): only a new Claude's here; a Codex's in startCodex's
	// caller above.
	goal := ""
	if kind == "claude" && resume == "" {
		goal = execution.Goal
	}
	// Before the first prompt; never a failed start: Claude is up, and ultracode_note says why it is not on.
	if n.startUltracode(ctx, id, pane, execution.Ultracode) && prompt != "" {
		// The command may still sit in the input box: the first prompt would be typed after it and sent with it. Left
		// to the user as one held back by a dialog is (firstPrompt).
		if err := n.ultracodeBoxClear(ctx, pane); err != nil {
			why := lostUltracode
			if rpcCode(err) == screen.DialogOpen {
				why = lostDialog
			}
			n.logf("start %s: first message held back after ultracode: %v", id, err)
			n.sessionDomain().RecordLostInput(id, why, time.Now())
			prompt = ""
		}
	}
	if prompt == "" && goal != "" {
		n.logf("start %s: no first message went in, so no goal is set", id)
	}
	if prompt != "" {
		if err := n.sendTerminalFirst(ctx, pane, id, prompt, a, goal); err != nil {
			if adoptedPane(ctx) != nil && !errors.Is(err, host.ErrNotDelivered) && !errors.Is(err, host.ErrNoAgent) {
				return nil, unconfirmedStart(err) // a switch's message (engine_switch.go) may be in the claude
			}
			return nil, err
		}
	}
	return n.sessionFor(id, *a), nil
}

// resumeUnknown refuses a resume of an id the computer never had (resumeKnown), or one an extension may not resume
// here (resumeOutsideHealth): the same words for both, so the refusal does not say which. The hub words it in the
// request's language by its code (apierr).
func resumeUnknown() error {
	return refusal(proto.CodeResumeUnknown, i18n.T(i18n.Default, "rpc-errors.resume_unknown"), nil)
}

// resumeKnown: this computer has something of conversation id to resume: its transcript, a start of it (one that
// failed included), a Claude process of it that it saw (a hook's SessionStart before a first message wrote the
// transcript, ultracode.go), or its record (once the hub's copy of the records has come, or the start's time is up).
func (n *Node) resumeKnown(ctx context.Context, id string) bool {
	if n.transcriptPath(id) != "" || n.starts.get(id) != nil {
		return true
	}
	n.mu.Lock()
	m, seen := n.modes[id]
	n.mu.Unlock()
	if seen && m.Ultracode != nil {
		return true
	}
	_ = n.state.Loaded(ctx)
	_, ok := n.state.Get(id)
	return ok
}

// resumeOutsideHealth: this computer knows where conversation id started, and every directory it knows it by is
// outside every space (identity.InSpace) and the Agent folders kept out of Persona. The hub asks it (session.start's
// resume_outside_health) for a resume an extension's token names that its computer does not list (#10941): a quiet chat
// leaves the list after a week, or sooner on a busy computer, and a stopped Agent takes no message, so a resume is the
// only way back to one the extension started.
//
// Where it started is read only from what no resume rewrites: its transcript's or rollout's head (where it started and
// last was, the assistant's own health project too). Its terminal record, a start of it and its running agent only add directories to
// refuse on: a resume writes a terminal record anew with the folder the resume names, and the apps name a run's latest
// folder, so once a health run's transcript is gone its record alone could say outside (#12097). One it has nothing of,
// nothing else of, or a transcript whose head names no directory, is refused like one of the space: either would let
// the extension start a conversation the manager takes for another, or run one of the space outside it.
func (n *Node) resumeOutsideHealth(ctx context.Context, id string) bool {
	var dirs []string
	started := false
	if p := n.transcriptPath(id); p != "" {
		st, err := os.Stat(p)
		if err != nil {
			return false
		}
		m := n.meta(p, st)
		if m.start == "" {
			return false
		}
		dirs = append(dirs, m.start, m.cwd, n.assistantDirOfProject(filepath.Base(filepath.Dir(p))))
		started = true
	}
	if r := n.starts.get(id); r != nil {
		dirs = append(dirs, r.session.Cwd)
	}
	if a, ok := n.agent(id); ok {
		dirs = append(dirs, a.Cwd, a.ForegroundCwd)
	}
	if n.state != nil {
		if n.state.Loaded(ctx) != nil {
			return false // its record, which may say the space, is not in yet
		}
		if st, ok := n.state.Get(id); ok {
			dirs = append(dirs, st.Cwd)
		}
	}
	for _, d := range dirs {
		if d != "" && (identity.InSpace(d) || n.cwdBlocked(d)) {
			return false
		}
	}
	return started
}

// retypeStart types a start's line again into pane once its shell is at rest (settleShell), after leaving the
// continuation prompt a cut quote left it at (Ctrl-C).
func (n *Node) retypeStart(ctx context.Context, pane string, typed *typedStart) error {
	if err := n.settleShell(ctx, pane); err != nil {
		return err
	}
	if shown, err := n.readPane(ctx, pane, "visible", 60); err == nil && shellContinuation.MatchString(lastLine(shown)) {
		_ = n.sendKeys(ctx, pane, "ctrl+c")
		if err := n.settleShell(ctx, pane); err != nil {
			return err
		}
	}
	return typed.again(ctx)
}

// startTabFailed is the error of a start that failed in the tab it made, created, and closes the tab: an agent that
// came up after the start gave up would sit there unbound, and a retry opens another. Two failures keep it for
// keptStartWait instead, with where it is (withKeptTab): a shell waiting on its startup question (shell_waiting),
// which someone may answer, and a claude whose own screen stopped before its input box (agent_start_stalled), which
// someone may look at. A line the shell did not take twice is start_line_rejected. The tab's last lines go with the
// error: in its data (screen) for a coded one, else after its text.
func (n *Node) startTabFailed(ctx context.Context, launch host.Launcher, created *host.Created, ws, id string, err error) error {
	pane := created.Pane.String()
	shown, _ := n.readPane(ctx, pane, "recent-unwrapped", 30)
	tail := lastLines(shown, 12)
	keep := func(e error) error {
		if adoptedPane(ctx) != nil { // the user's own pane ("Run Agent Here"): theirs to keep, never closed later
			return e
		}
		return withKeptTab(e, pane, n.keepStartTab(launch, created, ws, id))
	}
	var stalled *terminal.StalledError
	var rejected *startLineRejected
	switch {
	case rpcCode(err) == proto.CodeShellWaiting:
		return keep(err)
	case errors.As(err, &stalled):
		return keep(refusal(proto.CodeAgentStartStalled, fmt.Sprintf("%v\n%s", err, tail), map[string]any{"screen": tail}))
	case errors.As(err, &rejected):
		n.closeNewTab(ctx, launch, created, ws)
		return refusal(proto.CodeStartLineRejected, fmt.Sprintf("%v, twice; the tab is closed\n%s", err, tail),
			map[string]any{"line": rejected.line, "screen": tail})
	}
	n.closeNewTab(ctx, launch, created, ws)
	if rpcCode(err) != "" { // the tab's shell said why (shellmiss.go): its tail would only repeat the command
		return err
	}
	return fmt.Errorf("%w\n%s", err, tail)
}

// worktreeRoots lists the configured worktree checkout roots on this machine that must never be auto-created by start.
func (n *Node) worktreeRoots() []string {
	var roots []string
	if n.home != "" {
		if dir := herdr.WorktreesDir(n.home); dir != "" {
			roots = append(roots, dir)
		}
	}
	if n.hosts != nil {
		for _, h := range n.hosts.All() {
			if w, ok := h.(host.Worktreer); ok && n.home != "" {
				if dir := w.WorktreesDir(n.home); dir != "" {
					roots = append(roots, dir)
				}
			}
		}
	}
	return roots
}

func (n *Node) resolveStartDir(ctx context.Context, cwd string, createDir, resuming bool) (string, error) {
	return harness.ResolveStartDirectory(cwd, harness.StartDirectoryOptions{
		Home:          n.home,
		StateDir:      n.dir,
		WorktreeRoots: n.worktreeRoots(),
		CreateDir:     createDir && !resuming,
		Resuming:      resuming,
		Lang:          i18n.From(ctx),
		CheckParentReadable: func(parent string) error {
			return n.folderReadable(ctx, parent)
		},
	})
}

// checkStart validates a start's arguments and returns the directory (~ expanded, home when empty) and launcher.
// agentType is the agent the start dispatches (start's kind: an explicit agent_type wins); empty: the launcher's own.
func (n *Node) checkStart(cwd, launcher, resume, mode, effort, agentType string) (string, string, error) {
	return n.checkStartWith(context.Background(), cwd, launcher, resume, mode, effort, agentType, false, resume != "")
}

func (n *Node) checkStartWith(ctx context.Context, cwd, launcher, resume, mode, effort, agentType string, createDir, resuming bool) (string, string, error) {
	if proto.IsExternalLauncher(launcher) {
		return "", "", externalRefusal(ctx, "adapter_purpose_unsupported")
	}
	if launcher == "" {
		launcher = "claude"
	}
	if !shellcmd.NameRe.MatchString(launcher) {
		return "", "", fmt.Errorf("invalid launcher %q", launcher)
	}
	if resume != "" && !validID(resume) && n.agyResumeIdentity(resume) == "" {
		return "", "", fmt.Errorf("invalid session id %q", resume)
	}
	if err := n.validLauncherModes(ctx, launcher, n.agentKindOf(launcher, agentType), mode, effort); err != nil {
		return "", "", err
	}
	cwd, err := n.resolveStartDir(ctx, cwd, createDir, resuming)
	if err != nil {
		return "", "", err
	}
	return cwd, launcher, nil
}

// tabLabels are the names of the workspace's tabs.
func (n *Node) tabLabels(ctx context.Context, launch host.Launcher, ws string) map[string]bool {
	taken := map[string]bool{}
	h, ok := launch.(host.Host)
	if !ok {
		return taken
	}
	if snap, err := h.Snapshot(ctx); err == nil {
		for _, t := range snap.Slots {
			if t.SpaceID == ws {
				taken[t.Label] = true
			}
		}
	}
	return taken
}

// tabLabel is the name a new tab gets: the given one (one line, at most 32 characters), else agent-<n>; a name the
// workspace already has gets -2, -3….
func tabLabel(name string, taken map[string]bool) string {
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > 32 {
		name = strings.TrimSpace(string(r[:32]))
	}
	if name == "" {
		for i := 1; ; i++ {
			if l := fmt.Sprintf("agent-%d", i); !taken[l] {
				return l
			}
		}
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		if l := fmt.Sprintf("%s-%d", name, i); !taken[l] {
			return l
		}
	}
}

// workspaceFor reuses the workspace named after the project directory (the user keeps one workspace per project).
func (n *Node) workspaceFor(ctx context.Context, launch host.Launcher, cwd string) (string, error) {
	var startErr error
	if _, ok := launch.(*herdrHost); ok {
		startErr = n.ensureHerdr(ctx, "start or resume a session") // herdrstart.go
	}
	wss, err := launch.Spaces(ctx)
	if err != nil {
		// Nothing was started or typed: say so, and what to do, instead of herdr's own words (the app showed
		// "herdr workspace list: exec: \"herdr\": executable file not found").
		name := proto.EngineHerdr
		msg := fmt.Sprintf("这台电脑上的 %s 没在运行（或没装），不能在这里新开或接着会话，这次没有发送。"+
			"要从手机接着电脑上开着的会话，在那边继续；要从手机新开，先在这台电脑上装好并打开 %s。", name, name)
		if startErr != nil && !errors.Is(startErr, errHerdrNotInstalled) {
			msg = fmt.Sprintf("这台电脑上的 %s 没在运行，自动启动也没成功，不能在这里新开或接着会话，这次没有发送。"+
				"请在这台电脑上打开 %s 再试；原因见详情。", name, name)
		}
		return "", refusal(engineMissing, msg,
			map[string]any{"detail": herdrMissingDetail(err, startErr)})
	}
	base := filepath.Base(cwd)
	for _, w := range wss {
		if !n.isInteractiveSpace(w) && w.Label == base {
			return w.ID, nil
		}
	}
	return "", nil
}

func (n *Node) sessionFor(id string, a host.Agent) *proto.Session {
	s := &proto.Session{
		SessionID: id, Cwd: a.Cwd, Status: a.AgentStatus, PaneID: a.PaneID, TabID: a.TabID,
		WorkspaceID: a.WorkspaceID, AgentName: a.Name, Title: a.Title, Agent: a.Agent, UpdatedAt: time.Now().UTC(), // just started
	}
	_ = n.refreshHosts(context.Background())
	n.placeIn(s, a)
	n.decorate(s)
	s.PermissionMode, s.Effort = n.modesOf(id)
	if why := n.lostFirstPrompt(id, s.Status); why != "" { // terminal_first_input.go
		s.Status, s.AttentionReason = proto.StatusBlocked, why
	}
	return s
}

// close quits any Claude running in the machine's engine (started by Persona or by hand) and closes its pane: herdr
// closes its tab, or in a split tab only its own pane, so the other panes survive; herdr-core ends its terminal.
// Its user-action callers hold the recovery and typing locks, including retire's already-checked turn.
func (n *Node) close(ctx context.Context, id string) error {
	return n.closeWithCause(ctx, id, proto.StopUser)
}

// closeWithCause is close recording cause: the user's (saved and read back before anything is closed), or an
// automatic one (idle, task_completed: #10355), which is recorded only once the close went through, as an automatic
// stop's is (retire.go).
func (n *Node) closeWithCause(ctx context.Context, id string, cause proto.StopCause) (err error) {
	if err := n.switchingRefusal(id); err != nil { // a launcher switch, maybe on the last connection's Node
		return err
	}
	if cause == proto.StopUser {
		if err := n.saveStopCause(ctx, id, proto.StopUser); err != nil {
			return err
		}
		defer n.state.Stopped(id, proto.StopUser)
	} else {
		n.state.Stopped(id, proto.StopUnknown) // an automatic close that fails grants no recovery
		defer func() {
			if err == nil {
				n.state.Stopped(id, cause)
				n.notifySessionsSoon()
			}
		}()
	}
	a, ok := n.agent(id)
	if !ok {
		if st, mine := n.state.Get(id); mine {
			return n.closeAfterExit(ctx, id, st)
		}
		return fmt.Errorf("这个 Agent 不在这台电脑的终端里运行，没法从手机关闭")
	}
	if n.lifecycle != nil && validID(id) {
		defer func() {
			if err != nil {
				return
			}
			at := time.Now()
			e := proto.LifecycleObservation{Session: id, Kind: proto.LifecycleSessionExited, At: at,
				Source: "inventory", Ref: proto.LifecycleRef(at.UTC().Format(time.RFC3339Nano))}
			if writeErr := n.lifecycle.Append(e); writeErr != nil {
				n.logger.Printf("lifecycle session close: %v", writeErr)
			}
		}()
	}
	org, ref, err := paneCap[host.Organizer](n, a.PaneID) // a host that cannot close it is not interrupted first
	if err != nil {
		return err
	}
	_ = n.sendKeys(ctx, a.PaneID, "ctrl+c")
	time.Sleep(200 * time.Millisecond)
	_ = n.sendKeys(ctx, a.PaneID, "ctrl+c")
	time.Sleep(500 * time.Millisecond)
	return org.Close(ctx, ref, a.WorkspaceID, a.TabID)
}

// exitCommand: the message is Claude's or Codex's own command to quit (/exit, /quit).
func exitCommand(text string) bool {
	switch strings.TrimSpace(text) {
	case "/exit", "/quit":
		return true
	}
	return false
}

// exitAgent is a message that only says to quit: a running agent is stopped as session.stop does (its tab stays with
// the shell, retire.go), and one already stopped is left as it is rather than resumed in a new tab just to quit there.
// It runs inside send's turn for the session, so it does not take the typing lock again as stop does.
func (n *Node) exitAgent(ctx context.Context, id string) error {
	// Recorded as an exit, not the user's Stop: the session ended (the owner's close-on-end setting, #10355, closes
	// its terminal; a Stop keeps it). Neither permits a supervisor resume.
	if err := n.saveStopCause(ctx, id, proto.StopExit); err != nil {
		return err
	}
	defer n.state.Stopped(id, proto.StopExit)
	a, ok := n.agent(id)
	if !ok {
		return nil
	}
	_, err := n.quitAgent(ctx, id, a.PaneID)
	return err
}
