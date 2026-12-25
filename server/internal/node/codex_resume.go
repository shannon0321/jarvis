package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/terminal"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Resuming a Codex thread nothing runs, from the phone (#5220): a message to it, or a resume (session.start with
// resume), brings it back in a new tab of the engine with `codex resume <id>` (resumeCodex). One Persona
// started comes back with the launcher, directory, model and effort it ran with (an effort Codex's config already runs
// is left out of the words, as at the start); one started elsewhere (`codex` in a terminal, since closed) lists as a
// Codex history row and comes back in the directory its rollout names, through the launcher the caller picked when
// that one runs Codex, else plain codex. Afterwards it is Persona's like any other: retired and resumed again the same
// way.
//
// Only a thread nothing has open: no app-server owns it (codex_remote.go: sends go there), no process holds its
// rollout (a Codex CLI still running it, the Codex App's own app-server: a second writer would fork it), not the
// Codex App's chat (codex_desktop.go), not a subagent or a program's run. And only in the default Codex home, whose
// thread ids are the session ids: a thread of another home is listed under an opaque key (codexSourceID).

const codexResumeRefused = "codex_resume"

// codexResumeHold is how long a resume that was not confirmed (the Codex did not show in its tab in time) keeps
// another from starting: it may still come up, and a second would write the same thread.
const codexResumeHold = 2 * time.Minute

// codexResumes: thread id → when its last unconfirmed resume started.
var codexResumes sync.Map

// codexResumable: thread id is a Codex history row that may be resumed in a terminal of this machine's engine.
func (n *Node) codexResumable(ctx context.Context, id string) bool {
	return n.codexResumableIn(ctx, id, nil)
}

// codexResumableIn is codexResumable within a list pass (listPass).
func (n *Node) codexResumableIn(ctx context.Context, id string, pass *listPass) bool {
	src, ok := n.codexSource(id)
	if !ok || src.path == "" || src.thread != id || n.codexBlocked(id) || n.isAssistantSessionIn(id, pass) || n.ownedAssistantSource(src.thread) {
		return false
	}
	if _, live := n.agent(id); live {
		return false
	}
	if _, err := hostCapFor[host.Launcher](n, n.startKind(ctx)); err != nil {
		return false
	}
	n.codices.mu.Lock()
	held := n.codices.liveRollouts[id] != ""
	n.codices.mu.Unlock()
	if held {
		return false
	}
	if _, _, err := n.codexOwner(id); !errors.Is(err, errCodexNoOwner) {
		return false
	}
	if n.codexRemoteConnecting(src.home) { // its app-server may own the thread once it is back
		return false
	}
	// Archiving can move the rollout after discovery. Check origin and metadata
	// against the same current file, without trusting a vanished file's header.
	if _, err := pass.stat(src.path); errors.Is(err, os.ErrNotExist) {
		src.path = rolloutPathIn(src.home, src.thread, pass)
		if src.path == "" {
			return false
		}
	}
	if o := codexOrigins.Read(src.path); o.Desktop || o.Exec || o.Subagent || o.Parent != "" {
		return false
	}
	m := metaOf(src.home, src.path)
	return !m.Subagent && m.Cwd != ""
}

// codexRemoteConnecting: an app-server of home is configured but not connected yet.
func (n *Node) codexRemoteConnecting(home string) bool {
	n.codices.mu.Lock()
	var remotes []*codexRemote
	for _, c := range n.codices.remotes {
		remotes = append(remotes, c)
	}
	n.codices.mu.Unlock()
	for _, c := range remotes {
		c.mu.Lock()
		connecting := c.spec.Home == home && !c.ready
		c.mu.Unlock()
		if connecting {
			return true
		}
	}
	return false
}

// codexHeldNow: a Codex process has the rollout at path open right now, or the processes could not all be read. The
// list's holders come from a scan up to 30 seconds old (discoverCodex): a Codex opened on the computer since, or a
// resume still starting, would be a second writer of the thread.
func (n *Node) codexHeldNow(path string) bool {
	open, complete := n.codexOpenNow(path, false)
	return open || !complete
}

// codexOpenNow says whether a Codex process has the rollout at path open right now (cliOnly: a Codex CLI, not an
// app-server, which keeps a thread it has loaded), and whether every process could be listed and read (complete).
func (n *Node) codexOpenNow(path string, cliOnly bool) (open, complete bool) {
	n.codices.mu.Lock()
	scan, checked := n.codices.scan, n.codices.checked
	n.codices.mu.Unlock()
	var procs []codexProcess
	listed := true
	switch {
	case checked != nil:
		procs, listed = checked()
	case scan != nil:
		procs = scan()
	default:
		return false, true
	}
	if cliOnly {
		procs = slices.DeleteFunc(procs, func(p codexProcess) bool { return p.endpoint != "" })
	}
	rollouts, read := scanOpenRollouts(procs)
	complete = listed && read
	for _, paths := range rollouts {
		for _, p := range paths {
			if filepath.Base(p) == filepath.Base(path) {
				return true, complete
			}
		}
	}
	return false, complete
}

// codexResumeLauncher is the launcher a thread started outside Persona is resumed with: the caller's when it runs
// Codex in this machine's own Codex home, else plain codex. One on another app-server (--remote) would have that one
// load the thread; one that sets CODEX_HOME looks for the thread in another home.
func (n *Node) codexResumeLauncher(ctx context.Context, launcher string) string {
	if launcher == "" || launcher == "claude" {
		return "codex"
	}
	argv, ok := n.codexLauncher(ctx, launcher)
	if !ok || codexprofile.OnRemote(argv) {
		return "codex"
	}
	for _, w := range argv {
		if strings.HasPrefix(w, "CODEX_HOME=") {
			return "codex"
		}
	}
	return launcher
}

// paneOf is the pane bound to session id, "" for none.
func (n *Node) paneOf(id string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	for pane, sid := range n.panes {
		if sid == id {
			return pane
		}
	}
	return ""
}

// resumeCodexThread resumes Codex thread id with text as its next message ("" for none): with what Persona started
// it with when it did, otherwise in its rollout's directory through launcher (when it runs Codex) or plain codex.
// What it was resumed with is kept, so the next time it comes back the same way.
func (n *Node) resumeCodexThread(ctx context.Context, id, launcher, text string, images []proto.Image, mode string, options ...modelExecution) error {
	st, mine := n.state.Get(id)
	pick := executionOption(options)
	if pick.ResumeChoice {
		meta := n.metaOf(id)
		st.Model = cmp.Or(pick.Model, meta.model, st.Model)
		st.ModelEffort = cmp.Or(pick.Effort, meta.effort, st.ModelEffort)
		st.AppMode = codex.ResumePermission(st.AppMode, meta.sandbox, meta.mode)
	}
	previousMode := st.AppMode
	if mode != "" {
		st.AppMode = "" // An explicit non-plan choice restores the launcher's own permission behavior.
		if mode == "plan" {
			st.AppMode = mode
		}
	}
	complete := mine && st.Launcher != "" && st.Cwd != ""
	busy := refusal(codexResumeRefused, "这个 Codex 会话正在电脑上运行（或还在启动），这次没有发送：等它出现在列表里再发。", nil)
	if at, ok := codexResumes.Load(id); ok && time.Since(at.(time.Time)) < codexResumeHold {
		return busy
	}
	if path := n.codexPath(id); path != "" && n.codices != nil && n.codexHeldNow(path) {
		return busy
	}
	if !complete {
		src, ok := n.codexSource(id)
		if !ok || src.path == "" {
			return refusal(codexResumeRefused, "Codex 会话请在电脑上恢复（codex resume）：找不到它的会话记录。", nil)
		}
		st.Launcher = n.codexResumeLauncher(ctx, launcher)
		st.Cwd = metaOf(src.home, src.path).Cwd
	}
	err := n.resumeOtherWith(ctx, id, st, text, images)
	if maybeDelivered(err) && n.paneOf(id) != "" { // a tab runs it (one never made holds nothing off)
		codexResumes.Store(id, time.Now())
	} else {
		codexResumes.Delete(id)
	}
	if pick.ResumeChoice && err == nil {
		st.ConfirmModel("codex", st.Model, st.ModelEffort, true)
	}
	if (!complete || st.AppMode != previousMode || pick.ResumeChoice) && (err == nil || maybeDelivered(err)) {
		// Kept even when the start was not confirmed: the Codex may be up in its tab by now, and it is Persona's.
		if a, ok := n.agent(id); ok {
			st.Pane = a.PaneID
		} else {
			st.Pane = n.paneOf(id)
		}
		n.state.Put(id, st)
	}
	return err
}

// resumeCodexSession is session.start's resume of a Codex thread that is not running: resumed like a message would
// resume it, without one unless the start brings its first.
func (n *Node) resumeCodexSession(ctx context.Context, id, launcher, prompt, mode string, execution modelExecution) (*proto.Session, error) {
	defer n.typing.lock(id)() // not while a message to it is resuming it too
	if a, ok := n.agent(id); ok {
		if mode == "plan" {
			return nil, readonlyStartUnsupported() // A concurrent start cannot receive new CLI permission flags.
		}
		return n.sessionFor(id, a), nil
	}
	st, mine := n.state.Get(id)
	if !n.codexResumable(ctx, id) && (n.externalCodex(id) || !mine || st.Launcher == "" || st.Cwd == "") {
		return nil, refusal(codexResumeRefused, "这个 Codex 会话正被别的程序打开，或不是在终端里开的：请在电脑上恢复（codex resume）。", nil)
	}
	if err := n.resumeCodexThread(ctx, id, launcher, prompt, nil, mode, execution); err != nil {
		return nil, err
	}
	a, ok := n.agent(id)
	if !ok {
		return nil, fmt.Errorf("Codex 没有接上会话 %s", id)
	}
	return n.sessionFor(id, a), nil
}

// resumeOtherWith resumes an externally opened Codex session using its recorded launcher and model.
func (n *Node) resumeOtherWith(ctx context.Context, id string, st sessions.Record, text string, images []proto.Image) error {
	if st.TaskID != "" {
		ctx, _ = withTaskSpace(ctx, st.TaskID, st.WorkspaceID, st.WorkspaceLabel)
	}
	if r := n.notRunningRefusal(ctx, id); r != nil {
		return r
	}
	launch, err := n.launcherFor(n.startKind(ctx))
	if err != nil {
		return err
	}
	if fi, err := os.Stat(st.Cwd); err != nil || !fi.IsDir() {
		return fmt.Errorf("directory %s does not exist", st.Cwd)
	}
	argv, ok := n.codexLauncher(ctx, st.Launcher)
	if !ok {
		return i18n.Err("node-codex-start.resume_launcher_changed", i18n.Args{"launcher": st.Launcher})
	}
	if argv, err = n.codexReadonlyArgs(st.Launcher, argv, st.AppMode); err != nil {
		return err // Refuse conflicting permissions before creating a workspace, tab or attachment.
	}
	if st.AppMode == proto.ModeBypass {
		argv = n.codexBypassArgv(st.Launcher, argv)
	}
	argv = codexExecutionArgs(argv, n.codexOwnEffort(ctx, argv, codexPaneEnv(launch), st.Cwd, modelExecution{Model: st.Model, Effort: st.ModelEffort}))
	if home, thread, ok := n.codexThread(id); ok && codexArchived(home, n.codexPath(id)) {
		// Restore through Codex itself before its TUI can block the first prompt on an archive confirmation.
		restored, err := n.codexArchive(ctx, id, home, thread, false)
		if err != nil {
			return err
		}
		if restored.Native != nativeArchiveDone {
			return refusal(nativeArchiveFailed, "Codex cannot restore its archived session: "+restored.Reason, nil)
		}
	}
	paths, err := n.saveImages(images)
	if err != nil {
		return err
	}
	if len(paths) > 0 {
		text = strings.TrimSpace(text) + "\n\n<attached_images>\n" + strings.Join(paths, "\n") + "\n</attached_images>"
	}
	ws, err := n.tabSpace(ctx, launch, st.Cwd, "")
	if err != nil {
		return err
	}
	tab := n.resumeTabName(id)
	return uncertain(n.resumeCodex(ctx, launch, id, st, argv, text, ws, tab))
}

// Resume already knows the thread and only waits for it to reappear in the host.
var codexResumeWait = 60 * time.Second

func (n *Node) resumeCodex(ctx context.Context, launch host.Launcher, id string, st sessions.Record, argv []string, prompt, ws, tabName string) error {
	argv = terminal.ResumeArgs(argv, st.Cwd, id, codexprofile.OnRemote(argv))
	start := codexStartFile{Source: sourceSession(st.ModelSource, id), Argv: argv, Prompt: prompt, Agent: herdrAgentFor(launch, "codex"), Dir: st.Cwd}
	launcherCache.Lock()
	alias, shell := launcherCache.codex[st.Launcher]
	launcherCache.Unlock()
	if shell && (len(alias) != 1 || alias[0] != st.Launcher) && n.bundledCodexPath(st.Launcher) == "" && n.declaredCommand(st.Launcher) == nil {
		argsAt := terminal.ResumeAliasArgs(argv, alias, withoutModelArgs)
		if argsAt < 0 {
			return i18n.Err("node-codex-start.resume_launcher_changed", i18n.Args{"launcher": st.Launcher})
		}
		start.ShellLauncher, start.ShellArgsAt = st.Launcher, argsAt
	}
	b, _ := json.Marshal(start)
	return terminal.Resume(ctx, terminal.ResumeRequest{
		Tab:      terminal.Tab{Session: id, Directory: st.Cwd, Workspace: ws, Title: tabName},
		StateDir: n.dir, StartFile: b, InPane: adoptedPane(ctx) != nil,
		HasPrompt: prompt != "", Timeout: codexResumeWait,
	}, codexResumeHost{node: n, launch: launch}, codexClock{})
}

type codexResumeHost struct {
	node   *Node
	launch host.Launcher
}

func (h codexResumeHost) Open(ctx context.Context, req terminal.Tab) (terminal.ResumePane, error) {
	created, err := h.node.newTab(ctx, h.launch, req.Directory, req.Workspace, req.Title, req.Session)
	if err != nil {
		return nil, err
	}
	return codexResumePane{host: h, created: created, workspace: req.Workspace}, nil
}

func (h codexResumeHost) Bind(pane, session string) { h.node.bindPane(pane, session) }

func (h codexResumeHost) Observed(ctx context.Context, session, pane string) bool {
	if h.node.refreshHosts(ctx) != nil {
		return false
	}
	agent, ok := h.node.agent(session)
	return ok && agent.PaneID == pane
}

type codexResumePane struct {
	host      codexResumeHost
	created   *host.Created
	workspace string
}

func (p codexResumePane) ID() string { return p.created.Pane.String() }

func (p codexResumePane) SettleShell(ctx context.Context) error {
	return p.host.node.settleShell(ctx, p.ID())
}

func (p codexResumePane) Run(ctx context.Context, path string) (func(), error) {
	n, launch := p.host.node, p.host.launch
	shells := n.startPaneShells(ctx, launch, p.created)
	command := n.agentStartCommand(shellQuote(n.bin)+" codex-start "+shellQuote(path), shellQuote, shells...)
	return n.runAgentCommand(ctx, launch, p.created, p.workspace, "", command, shells...)
}

func (p codexResumePane) SettleStartup(ctx context.Context) {
	p.host.node.settleCodexStartup(ctx, p.ID())
}

func (p codexResumePane) RecentOutput(ctx context.Context) string {
	screen, _ := p.host.node.readPane(ctx, p.ID(), "recent-unwrapped", 30)
	return screen
}

func (p codexResumePane) ReconcileStart(ctx context.Context, file string, err error) error {
	if p.host.node.codexMessageMayHaveGone(ctx, p.ID(), file) {
		return unconfirmedStart(err)
	}
	return err
}
