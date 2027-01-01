package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	claudecontext "github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

const assistantShellReady = "__PERSONA_ASSISTANT_SHELL_READY__"

// assistantStartWait: how long a send that started a fresh process waits for its first output before answering. A
// launcher that cannot start (its node socket gone, a shell error) exits within a second or two; the message written
// to it is lost, so the send fails with what it printed instead of leaving the message at "Delivering" for good.
const assistantStartWait = harness.EarlyExitWindow

// A launcher whose command is missing for a moment is started again a few times before the send fails (#2581):
// Claude Code's auto-updater reinstalls it with npm, which moves the old install away and writes the new one about
// 2.5 s later, and a machine with old long-running claude processes reinstalls every minute or two. A start in that
// window got "command not found: claude" and the user saw "send to claude: write |1: file already closed".
var (
	assistantStartRetries    = harness.LaunchRetries
	assistantStartRetryDelay = harness.LaunchRetryDelay
)

// awaitStart waits up to d for a freshly spawned process to start; one that exits first failed to start, and the
// error says what it printed. Still starting after d counts as started (a slow SessionStart hook).
func (p *assistantProc) awaitStart(d time.Duration) error {
	switch assistantrt.AwaitStartup(p.ready, p.exited, d) {
	case assistantrt.ExitedBeforeStart:
		return p.startFailure()
	case assistantrt.StillStarting:
		if proto.IsExternalLauncher(p.launcher) {
			if child := p.child(); child.PID != 0 {
				_ = osproc.StopGroup(child.PID, true)
			}
			return externalRefusal(context.Background(), "adapter_timeout")
		}
	}
	return nil
}

// startFailure is the error for a fresh process that exited before it started: how long it lived and its last stderr
// lines. It waits a little for the process to exit and its stderr to be read to the end: a write to it fails as soon
// as it is gone, before the output saying why has been read.
func (p *assistantProc) startFailure() error {
	assistantrt.WaitForFailureOutput(p.exited, p.stderrDone)
	lines := p.startupLog.Tail()
	if proto.IsExternalLauncher(p.launcher) {
		code := "adapter_unavailable"
		if len(lines) > 0 {
			code = externalStderrCode(lines[len(lines)-1])
		}
		if code == "" {
			code = "adapter_unavailable"
		}
		return externalRefusal(context.Background(), code)
	}
	tail := strings.Join(lines, " | ")
	if tail == "" {
		tail = "没有输出"
	}
	return fmt.Errorf("%s 没有启动起来（%s 后退出），消息没有送达：%s", p.launcher, time.Since(p.born).Round(100*time.Millisecond), tail)
}

// missingCommand: the process exited because its shell found no such command (exit status 127, "command not found"),
// as while Claude Code is being reinstalled.
func (p *assistantProc) missingCommand() bool {
	select {
	case <-p.exited:
	default:
		return false
	}
	var state *os.ProcessState
	if p.cmd != nil {
		state = p.cmd.ProcessState
	}
	return assistantrt.CommandMissing(state, p.startupLog.Tail())
}

// startRefusal is err, the failed start of p, coded when what is missing is plain from what it printed:
// Claude Code itself (claude_missing: the shell has no claude, or `personad launch` found
// none), or the launcher (launcher_missing: a ~/.zshrc function or alias that is gone). The hub says it in plain words
// and keeps err's text as the detail (apierr.Call); nothing was delivered.
func (p *assistantProc) startRefusal(err error) error {
	code := missingFrom(p.launcher, p.startupLog.Tail(), p.missingCommand())
	if code == "" {
		return err
	}
	data, _ := json.Marshal(map[string]string{"delivered": "none", "launcher": p.launcher})
	return &rpc.Error{Code: code, Message: err.Error(), Data: data}
}

// missingFrom codes what a failed start was missing by the shells' own not-found lines (shellmiss.go parseShellMiss).
func missingFrom(launcher string, lines []string, notFound bool) string {
	return assistantrt.MissingCommandCode(launcher, lines, notFound, func(line string) string {
		if miss, ok := parseShellMiss(line); ok {
			return miss.Word
		}
		return ""
	})
}

// spawnAssistant starts the conversation's process for its launcher's agent: claude -p (spawnClaude) or codex
// app-server (spawnCodex). A new Codex conversation (id "") gets its id from Codex.
func (n *Node) spawnAssistant(id, cwd, launcher string, resume bool, options ...modelExecution) (*assistantProc, error) {
	done, err := n.reload.enter()
	if err != nil {
		return nil, err
	}
	defer done()
	startCtx := cmp.Or(executionOption(options).StartupContext, context.Background())
	agent, err := n.assistantAgent(startCtx, launcher)
	if err != nil {
		if recovery, _ := assistantRecoveryOf(startCtx); recovery != nil {
			return nil, err
		}
		agent = "claude"
	}
	if agent != "claude" && id != "" && (n.guestOf(id) != nil || n.guestKindOf(id) == guestMeeting) {
		// A guest (a meeting's room too) runs on Claude Code only, whatever starts its process: on a launcher that runs
		// another agent by now it would get that agent's tools and the owner's setup. assistant.send refuses it before
		// this; a compaction (assistant_compact.go) resumes a process that is not running through here alone.
		return nil, errGuestAgent
	}
	if agent == "codex" {
		if recovery, _ := assistantRecoveryOf(startCtx); recovery != nil {
			return nil, errAssistantRecoveryCancelled
		}
		// Codex chooses a new ID on thread/start. A missing rollout must
		// never turn a send to an existing session into a different chat.
		if id != "" && !resume {
			return nil, resumeUnknown()
		}
		return n.spawnCodex(id, cwd, launcher, resume, options...)
	}
	if id == "" {
		id = identity.NewUUID()
	}
	return n.spawnClaude(id, cwd, launcher, resume, options...)
}

// claudeAssistantMCPAndTools are a conversation's --mcp-config and tool permission flags.
func (n *Node) claudeAssistantMCPAndTools(id, cwd string, legacyMCP bool, origin string) []string {
	if guest := n.guestOf(id); guest != nil { // assistant_guest.go: nothing else of the below
		return n.guestMCPAndTools(id, guest, legacyMCP)
	}
	// The per-process MCP config scopes assistant tools to the conversation they act for.
	env := assistantMCPEnv(id, n.dir)
	servers := map[string]any{"persona": map[string]any{
		"command": n.bin, "args": []string{"mcp"}, "env": env,
	}}
	// The extensions' MCP servers whose command is on this machine (assistant_mcp.go).
	extra, allow, deny := assistantMCPServers(n.assistantLark(context.Background()).MCPServers)
	if origin == proto.OriginRoom {
		allow = nil // a colleague's words are behind its turns: the extensions' tools ask like any other
	}
	for name, server := range extra {
		servers[name] = server
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": compat.MCPRegistrationServers(servers, legacyMCP)})
	toolFlags := []string{"--mcp-config", string(mcp), "--allowedTools", strings.Join(append([]string{n.assistantTools(legacyMCP)}, allow...), ","), "--tools", assistantBuiltinTools}
	// One --disallowedTools with a word per rule (it takes several, up to the next flag): a path may hold a comma.
	if len(deny) > 0 {
		deny = []string{strings.Join(deny, ",")}
	}
	deny = append(deny, n.trackDenyRules(cwd)...) // trackdeny.go
	if len(deny) > 0 {
		toolFlags = append(toolFlags, append([]string{"--disallowedTools"}, deny...)...)
	}
	return toolFlags
}

// assistantCLICommand runs the selected launcher in the owner's shell. The
// managed launcher gets its settings outside the sandbox and wraps its own CLI.
func (n *Node) assistantCLICommand(shell, launcher, cwd string, args, env []string) *exec.Cmd {
	profile := claudeprofile.ShellSetup(shellcmd.EnvValue(env, "CLAUDE_CONFIG_DIR"), scriptPath)
	argv := append([]string{shell, "-ic", "echo " + assistantShellReady + "; " + n.launcherScript(launcher, profile), "persona"}, args...)
	if _, managed := n.managedLauncher(launcher); !managed {
		base := env
		argv, env, _ = wrapAgent("assistant", n.home, n.dir, cwd, settingsArgs(args),
			func() *sandbox.StatusReason { return claudeInnerReason(args, base, cwd, n.home, n.claudeConfigDirs()) }, argv, env, n.logger.Printf)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = cwd, env
	return cmd
}

func (n *Node) spawnClaude(id, cwd, launcher string, resume bool, options ...modelExecution) (*assistantProc, error) {
	execution := executionOption(options)
	startCtx := cmp.Or(execution.StartupContext, context.Background())
	if proto.IsExternalLauncher(launcher) {
		startCtx = externalStartContext(execution)
		if err := startCtx.Err(); err != nil {
			return nil, externalAdapterError(startCtx, err)
		}
	}
	if err := n.checkExecution(startCtx, launcher, "claude", execution); err != nil {
		return nil, err
	}
	if err := n.checkExternalAssistant(startCtx, id, launcher, execution); err != nil {
		return nil, err
	}
	if err := n.prepareAssistantCwd(cwd, execution.Strict); err != nil {
		return nil, err
	}
	guest := n.guestOf(id) != nil // a guest, a meeting's room too (assistant_guest.go)
	var err error
	execution.ConfigDir, err = n.assistantProfileSelection(startCtx, id, launcher, execution.ConfigDir, resume)
	if err != nil {
		return nil, err
	}
	configDir := n.assistantConfigDir(launcher, execution.ConfigDir)
	configPath := n.assistantConfigPath(execution.ConfigDir)
	if n.guestOf(id) != nil {
		// Guests never load owner source settings; only create their private profile.
		if err := os.MkdirAll(configPath, 0o700); err != nil {
			return nil, err
		}
	} else if err := n.prepareAssistantProfile(configPath); err != nil {
		return nil, err
	}
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages"}
	// Persona's hooks: a plugin, or in --settings for a claude that loads none (hooksplugin.go).
	settings, hooks := n.claudeStartSettings(startCtx, launcher, "assistant", cwd, configPath)
	if !guest {
		var sourceErr error
		settings, sourceErr = n.sourceClaudeSettings(startCtx, launcher, cwd, settings, configPath, sourceSession(assistantModelSource(execution), id))
		if sourceErr != nil {
			return nil, sourceErr
		}
	}
	launchContext, err := harness.MessagesContext().Bind(execution.ContextBinding)
	if err != nil {
		return nil, err
	}
	args = append(args, launchContext.Argv...)
	compaction := n.assistantCompactionPolicy(launcher, cwd, settings, execution)
	if hooks == "" && n.launcherOwnSettings(startCtx, launcher) != "" {
		compaction.ownSettings = ""
	}
	toolSearch := n.assistantToolSearch(launcher, execution.Model, compaction)
	compaction.toolSearchOff = toolSearch.forceOff
	if toolSearch.forceOff {
		n.logger.Printf("assistant %s: starts with every tool loaded: %s refused tool search for model %q", short(id), launcher, execution.Model)
	}
	if !guest {
		compaction.skills = n.assistantSkillsPlugin(startCtx, launcher, compaction.profile, cwd)
	}
	var settingsErr error
	settings, settingsErr = n.assistantCompactionSettings(id, cwd, settings, compaction, launchContext.Env...)
	if settingsErr != nil {
		return nil, settingsErr
	}
	if n.guestKindOf(id) == guestMeeting && !guest {
		return nil, errRoomRecord // a meeting's room never runs with the assistant's tools
	}
	startEnv := []string{"PERSONA_ASSISTANT=1"}
	if guest { // none of the owner's Claude Code setup (assistant_guest.go)
		if settings, settingsErr = n.guestSettingsFile(id, cwd, configPath, settings, hooks == ""); settingsErr != nil {
			return nil, settingsErr
		}
		settings, settingsErr = n.sourceClaudeSettings(startCtx, launcher, cwd, settings, configPath, sourceSession(assistantModelSource(execution), id))
		if settingsErr != nil {
			return nil, settingsErr
		}
		args = append(args, guestSettingArgs()...)
	} else {
		flags, env := claudecontext.DirectoryInstructions(cwd) // the assistant's: the standing rules and About me
		if !n.assistantDirectoryPrepared(cwd) {                // a task's, which the owner chose
			var err error
			if flags, env, err = claudecontext.ProjectInstructions(n.dir, cwd, claudecontext.ExcludesInstructions(compaction.profile, cwd)); err != nil {
				n.logger.Printf("assistant %s: its project's instructions: %v", short(id), err)
			}
		}
		args, startEnv = append(args, flags...), append(startEnv, env...)
	}
	if settings != "" {
		args = append(args, "--settings", settings)
	}
	for _, plugin := range []string{hooks, compaction.skills} {
		if plugin != "" {
			args = append(args, "--plugin-dir", plugin)
		}
	}
	// Snapshot the connection capability once for the MCP config and its permission lists. Historical tool_use
	// blocks under the old namespace remain valid on a resume with only Persona offered (verified on Claude Code 2.1.322);
	// an old hub that still addresses the legacy namespace keeps the alias.
	legacyMCP := !n.hubSupportsPersonaContracts()
	origin := execution.Origin
	if st, ok := n.state.Get(id); ok && origin == "" {
		origin = st.Origin
	}
	args = append(args, n.claudeAssistantMCPAndTools(id, cwd, legacyMCP, origin)...)
	model := execution.Model
	if model == "" && resume && execution.Fingerprint != "" && !guest {
		// The model configuration names none: the launcher's default, not the model the session ran on last
		// (assistant_resume_model.go). A guest keeps what it started on.
		model = n.resumeModel(startCtx, launcher, cwd, settings, configPath)
	}
	if model != "" {
		model = n.claudeModelArg(launcher, model) // no tier alias for a gateway (#10365); "" its default
	}
	if model = cmp.Or(launchContext.Model, model); model != "" {
		args = append(args, "--model", model)
	}
	// bypassPermissions only takes as a flag at start; the other modes are set with a control request (syncAssistantModes).
	var startMode, wantMode string
	if wantMode, _ = n.modesOf(id); wantMode == proto.ModeBypass {
		startMode = wantMode
		args = append(args, "--permission-mode", wantMode)
	}
	if resume {
		args = append(args, "--resume", id)
	} else {
		args = append(args, "--session-id", id)
	}
	// Tool search by where the requests go (toolSearchFor, #10365): personad mcp marks the Persona tools used all the
	// time alwaysLoad, the rest and other MCP servers' tools wait behind ToolSearch (#5838, #7317). On Anthropic's own
	// API, ENABLE_TOOL_SEARCH=true lifts Claude Code's hold-off for a conversation that ran without ToolSearch (one from
	// before #5839), which would otherwise load every tool until it is compacted. Behind a gateway true would also lift
	// Claude Code's own rule that keeps tool search off there, so a gateway gets false (every tool up front), and a
	// start that cannot tell where its requests go gets nothing: Claude Code decides, as before #7371. A value the
	// node inherited never reaches claude.
	if toolSearch.env != "" {
		startEnv = append(startEnv, toolSearchEnv+"="+toolSearch.env)
	}
	env := identity.Environment(shellcmd.WithoutEnv(os.Environ(), []string{toolSearchEnv}), append(startEnv, compaction.env()...)...)
	env = identity.Environment(n.claudeProcessEnv(env, configDir), launchContext.Env...)
	gateEnv, releaseGates := n.assistantLarkEnv(cwd, id) // its addresses at the gate proxy go with the process
	if guest {
		releaseGates()
		gateEnv, releaseGates = nil, func() {} // no commands to gate: it has no Bash
	}
	cleanupMCP := func() {}
	cleanupAdapter := func() {}
	started := false
	defer func() {
		if !started {
			cleanupMCP()
			cleanupAdapter()
			releaseGates()
		}
	}()
	env = identity.Environment(env, gateEnv...)
	shell, err := interactiveShell()
	if err != nil {
		return nil, err
	}
	args, cleanupMCP, err = assistantCLIMCPFlags(args)
	if err != nil {
		return nil, fmt.Errorf("prepare assistant MCP config: %w", err)
	}
	var cmd *exec.Cmd
	if proto.IsExternalLauncher(launcher) {
		cmd, cleanupAdapter, err = n.externalCLICommand(startCtx, id, launcher, cwd, execution, args, env)
		if err != nil {
			cleanupAdapter = func() {}
			return nil, err
		}
	} else {
		cmd = n.assistantCLICommand(shell, launcher, cwd, args, env)
	}
	// So stop() can kill the whole group; a session of its own, or the interactive shell stops for good reaching for the
	// terminal of a node that has one (#3265).
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	msysCmdLine(cmd)
	pipes, err := assistantrt.OpenProcessPipes(cmd, true)
	if err != nil {
		return nil, err
	}
	instructions := instructionsDigest(cwd, "claude")
	var startAdapter func(io.WriteCloser) error
	if proto.IsExternalLauncher(launcher) {
		startAdapter = func(stdin io.WriteCloser) error { return startExternalCommand(startCtx, cmd, stdin) }
	}
	if startErr := pipes.Start(startAdapter); startErr != nil {
		if proto.IsExternalLauncher(launcher) {
			return nil, externalAdapterError(startCtx, startErr)
		}
		return nil, fmt.Errorf("start %s: %w", launcher, startErr)
	}
	started = true
	processExecution := execution
	processExecution.StartupContext = nil // a live or resident process must never keep the completed RPC's context
	// Effort is deliberately unconfirmed here: --effort cannot express auto and
	// launcher environment/policy can override a flag. syncAssistantModes must
	// receive its ACK before the user's first input, just as for live changes.
	p := &assistantProc{id: id, agent: "claude", launcher: launcher, cwd: cwd, cmd: cmd, stdin: pipes.Stdin, exited: make(chan struct{}), ready: make(chan struct{}),
		stderrDone: make(chan struct{}), born: time.Now(), lastActive: time.Now(), mode: startMode, canBypass: startMode == proto.ModeBypass, model: processExecution, fingerprint: n.executionFingerprint(launcher, processExecution),
		instructions: instructions, personaMCPOnly: !legacyMCP, origin: execution.Origin, declaredWindow: compaction.declared(),
		toolSearch: toolSearch, endpoint: compaction.endpoint, loaded: []string{}}
	row := proto.Session{}
	harness.StartContext(&row, id, execution.ContextBinding)
	harness.DeclareContextWindow(&row, compaction.capacity)
	p.liveContext = row.Facets
	kept := n.keepAssistant(p)
	go watchAssistantStderr(n.logger, p, pipes.Stderr)
	liveAssistants.Track(p)
	output := make(chan struct{})
	go func() {
		defer close(output)
		n.readAssistant(p, pipes.Stdout)
	}()
	liveAssistants.WatchExit(p, cmd, p.exited, func() {
		pipes.FinishOutput(output) // awaitStart: exited without a line printed is proof that no input ran
		if proto.IsExternalLauncher(launcher) && !osproc.SweepGroup(cmd.Process.Pid, externalAdapterGroupSweep) {
			n.logger.Printf("assistant %s: external process group cleanup budget exhausted", short(id))
		}
		cleanupMCP()
		cleanupAdapter()
		releaseGates()
	}, func() {
		if n.keeper != nil {
			n.keeper.forget(p) // exited between two connections
		}
		n := p.ownerOr(n)
		n.mu.Lock()
		var recovery *assistantTurnRecovery
		if n.procs[id] == p {
			delete(n.procs, id)
			recovery = n.recoveries[id] // a current process that exits without a result must not leave a working placeholder
		}
		n.mu.Unlock()
		if recovery != nil {
			n.finishAssistantRecoveryOnExit(p, recovery)
			return
		}
		n.emitDelta(id, "")
		n.notifySessions()
	})
	if !kept {
		p.stop()
		return nil, errConnectionEnded
	}
	if proto.IsExternalLauncher(launcher) {
		ctx, cancel := context.WithTimeout(startCtx, 5*time.Second)
		err := p.control(ctx, map[string]any{"subtype": "initialize"})
		cancel()
		if err != nil || startCtx.Err() != nil {
			_ = osproc.StopGroup(cmd.Process.Pid, true)
			// The same waiter owns descendant cleanup and private settings. Bound the join; an exhausted budget is
			// unknown cleanup evidence, never a reason to claim the process group is empty.
			select {
			case <-p.exited:
			case <-time.After(externalAdapterGroupSweep + externalAdapterPipeGrace):
				n.logger.Printf("assistant %s: external initialization cleanup budget exhausted", short(id))
			}
			if startCtx.Err() != nil {
				return nil, externalAdapterError(startCtx, startCtx.Err())
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, externalRefusal(startCtx, "adapter_timeout")
			}
			return nil, p.startFailure()
		}
	}
	return p, nil
}

func watchAssistantStderr(logger *log.Logger, p *assistantProc, stderr io.ReadCloser) {
	var normalize func(string) string
	if proto.IsExternalLauncher(p.launcher) {
		normalize = externalStderrCode
	}
	p.startupLog.Watch(stderr, p.stderrDone, logger, short(p.id), p.launcher, p.born, time.Now, normalize)
}

// claudeAssistantDelivery scopes the Node's process and settings ports to a single input and its startup retries.
type claudeAssistantDelivery struct {
	node                   *Node
	process                *assistantProc
	timing                 assistantSendTiming
	id, cwd                string
	launcher               string
	execution              modelExecution
	recovery               *assistantTurnRecovery
	resume                 bool
	retryMode, retryEffort string
	initialModes           <-chan error
}

func (d *claudeAssistantDelivery) CheckAdmission(ctx context.Context) error {
	if proto.IsExternalLauncher(d.launcher) && ctx.Err() != nil {
		return externalAdapterError(ctx, ctx.Err())
	}
	return nil
}

func (d *claudeAssistantDelivery) Born() time.Time { return d.process.born }

func (d *claudeAssistantDelivery) SyncModes(ctx context.Context) error {
	if initial := d.initialModes; initial != nil {
		d.initialModes = nil
		return <-initial
	}
	return d.node.syncAssistantModes(ctx, d.process)
}

func (d *claudeAssistantDelivery) BeginInput(ctx context.Context) bool {
	p := d.process
	p.mu.Lock()
	defer p.mu.Unlock()
	wasBusy := p.busy
	p.busy = true
	p.turnError, p.turnErrorKind = "", ""
	p.lastActive = time.Now()
	p.partial.Reset()
	p.model.NewModelChoice = d.execution.NewModelChoice
	if d.recovery != nil || !wasBusy {
		p.turnRecovery = d.recovery
	}
	if d.recovery == nil && !wasBusy {
		p.ownerTurn = ownerDeliveryOf(ctx) != nil
	}
	return wasBusy
}

func (d *claudeAssistantDelivery) WriteInput(input assistantrt.Input, wasBusy bool) error {
	sentAt := time.Now()
	if err := d.process.writeInput(input); err != nil {
		return err
	}
	if !wasBusy {
		d.node.ttft.arm(d.id, sentAt, "")
	}
	d.node.commitModelChoice(d.id, d.execution)
	return nil
}

func (d *claudeAssistantDelivery) AwaitStart(wait time.Duration) (ready bool, err error) {
	if err := d.process.awaitStart(wait); err != nil {
		return false, err
	}
	select {
	case <-d.process.ready:
		return true, nil
	default:
		return false, nil
	}
}

func (d *claudeAssistantDelivery) StartFailure() error          { return d.process.startFailure() }
func (d *claudeAssistantDelivery) MissingCommand() bool         { return d.process.missingCommand() }
func (d *claudeAssistantDelivery) StartRefusal(err error) error { return d.process.startRefusal(err) }
func (d *claudeAssistantDelivery) Stop()                        { d.node.stopAssistantProcess(d.id) }
func (d *claudeAssistantDelivery) PublishModes()                { d.node.notifySessionsSoon() }
func (d *claudeAssistantDelivery) BackgroundForeground()        { d.node.backgroundForeground(d.process) }
func (d *claudeAssistantDelivery) Mark(phase string, ok bool)   { d.timing.mark(phase, ok) }

func (d *claudeAssistantDelivery) LogRetry(err error, attempt int, delay time.Duration) {
	d.node.logf("assistant %s: %s (attempt %d), starting it again in %s", short(d.id), err, attempt, delay)
}

func (d *claudeAssistantDelivery) Restart(ctx context.Context) error {
	n := d.node
	n.noteModes(d.id, d.retryMode, d.retryEffort)
	n.persistModes(d.id, d.retryMode, d.retryEffort)
	p, err := n.spawnAssistant(d.id, d.cwd, d.launcher, d.resume && n.transcriptPath(d.id) != "", d.execution)
	if err != nil {
		return err
	}
	d.process = p
	n.noteAssistantRecoveryProcess(ctx, p)
	return nil
}
