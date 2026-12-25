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

	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A terminal stop quits the agent and keeps its shell. A native Antigravity
// stop targets its cascade without closing a terminal.

const (
	notRetirable = "not_retirable"
	noTerminal   = "no_terminal"
	notStopped   = "not_stopped"
)

// stopRounds and stopWait bound session.stop: each round presses Ctrl+C twice and waits up to stopWait for the agent
// to leave its pane. A working Claude takes a round to interrupt its turn and another to quit (tests shorten them).
var (
	stopRounds = 3
	stopWait   = 2 * time.Second
)

// retire stops session id's agent when it is still and keeps its pane, or closes the pane when closeTerminal (the
// user's "Archive and close", or the owner's setting to close an Agent's terminal when its session ends, #10355);
// done false (and no error) when it was not running. With afterExit, an Agent that already quit has the marked, idle
// shell it left closed too (closeAfterExit: Herdr only, refused when anything else is in it). cause is what the
// close records: an automatic one (idle, task_completed) keeps the supervisor's resume, anything else is the user's;
// an after-exit close keeps the cause the Agent stopped with.
func (n *Node) retire(ctx context.Context, id string, closeTerminal, afterExit bool, cause proto.StopCause) (done bool, err error) {
	if !closeTerminal {
		return n.stopWithCause(ctx, id, true, proto.StopUnknown)
	}
	release := n.recovery.lock(id)
	defer release()
	unlock, _, ok, err := n.stoppable(id, true)
	if err != nil {
		return false, err
	}
	if !ok {
		if !afterExit {
			return false, nil
		}
		return n.closeExited(ctx, id)
	}
	defer unlock()
	if !cause.AllowsSupervisorResume() || cause == proto.StopRestart {
		cause = proto.StopUser
	}
	if err := n.closeWithCause(ctx, id, cause); err != nil {
		return false, err
	}
	return true, nil
}

// closeExited closes the shell session id's agent left when it quit (closeAfterExit), under the recovery lock its
// caller holds; done false when there is no such shell. Its stop cause stays as it was.
func (n *Node) closeExited(ctx context.Context, id string) (bool, error) {
	if !validID(id) {
		return false, fmt.Errorf("invalid session id %q", id)
	}
	if err := n.switchingRefusal(id); err != nil {
		return false, err
	}
	unlock := n.typing.lock(id)
	defer unlock()
	if _, running := n.agent(id); running {
		return false, refusal(notRetirable, "the agent is running again", nil)
	}
	st, mine := n.state.Get(id)
	if !mine {
		return false, nil // not Persona's: never closed
	}
	pane := st.Pane
	if pane == "" {
		p, _ := n.keptPane(id)
		pane = p.PaneID
	}
	if pane == "" || host.ParsePane(pane).Kind != host.Herdr {
		return false, nil // no shell it left that Persona can tell apart safely: kept, as before
	}
	_, kept := n.keptPane(id) // in the hosts' last snapshots; closeAfterExit reads the engine again before closing
	if err := n.closeAfterExit(ctx, id, st); err != nil {
		return false, err
	}
	return kept, nil
}

func (n *Node) stopWithCause(ctx context.Context, id string, retire bool, cause proto.StopCause) (stopped bool, err error) {
	release := n.recovery.lock(id)
	defer release()
	if cause == proto.StopUser {
		if err := n.saveStopCause(ctx, id, proto.StopUser); err != nil {
			return false, err
		}
		defer n.state.Stopped(id, cause)
	}
	h, _, _ := n.runtimes.belongs(id)
	if retire && cause.AllowsSupervisorResume() && h != nil && h.builtin != "" && !h.builtinAgy && h.toolPreparation().ResumeExisting {
		if err := n.switchingRefusal(id); err != nil {
			return false, err
		}
		unlock := n.typing.lock(id)
		defer unlock()
		row, owner, ok := n.runtimes.rowOf(id)
		if !ok || owner != h || n.isAssistantSession(id) || !row.StartedByPersona || row.Assistant || row.IsSubagent ||
			row.Archived || row.Status != proto.StatusIdle || row.AtWork() || row.BackgroundWorking || len(row.Queued) > 0 ||
			n.restarting(id) || n.stopCause(id) == proto.StopUser {
			return false, nil
		}
		if err := h.peer.Call(ctx, "session.close", map[string]any{"session_id": id, "only_idle": true}, nil); err != nil {
			return false, err
		}
		if _, known := n.state.Get(id); !known {
			n.state.Put(id, runtimeSwitchState(row))
		}
		n.state.Stopped(id, cause)
		return true, nil
	}
	if companion := codexCompanionOf(id, h); companion != "" && !retire {
		// The companion interrupts the turn and drops the input on its way in; its thread stays to be resumed.
		if n.runtimeAssistant(id) {
			return false, refusal(notRetirable, "assistant conversations are not stopped", nil)
		}
		if h == nil {
			h = n.runtimes.launcherRuntime(companion)
		}
		if h == nil || h.builtin != companion {
			return false, errRuntimeAway("Codex")
		}
		err := h.peer.Call(ctx, "session.stop", map[string]any{"session_id": id}, nil)
		return err == nil, err
	}
	if h != nil && h.builtinAgy || strings.HasPrefix(id, "agy-") && uuidRe.MatchString(strings.TrimPrefix(id, "agy-")) {
		if n.runtimeAssistant(id) {
			return false, refusal(notRetirable, "assistant conversations are not stopped", nil)
		}
		if h == nil {
			h = n.runtimes.launcherRuntime(agyAgent)
		}
		if h == nil || !h.builtinAgy {
			return false, errRuntimeAway("Antigravity")
		}
		err := h.peer.Call(ctx, "session.stop", map[string]any{"session_id": id, "retire": retire}, nil)
		return err == nil, err
	}
	unlock, a, ok, err := n.stoppable(id, retire)
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	if cause != proto.StopUser {
		n.state.Stopped(id, proto.StopUnknown) // An unconfirmed/failed automatic stop never grants recovery.
	}
	stopped, err = n.quitAgent(ctx, id, a.PaneID)
	if stopped && err == nil {
		n.state.Stopped(id, cause, retire && cause == proto.StopUnknown)
		n.notifySessionsSoon()
	}
	return stopped, err
}

// codexCompanionRe is the session id a Codex companion gives a thread it starts (harness/codex newSession).
var codexCompanionRe = lazyre.New(`^codex-[0-9a-f]{32}$`)

// codexCompanionOf is the built-in runtime of Codex's kind whose session id is, by its owner h or, while nothing lists
// it, by the shape of its id; "" for any other session.
func codexCompanionOf(id string, h *runtimeConn) string {
	switch {
	case h != nil && h.builtin == "codex":
		return h.builtin
	case h == nil && codexCompanionRe.MatchString(id):
		return "codex"
	}
	return ""
}

// stoppable checks that session id's agent may be stopped now (retire: only a still one) and holds its typing lock
// (unlock releases it) when ok; ok false with no error when it is not running.
func (n *Node) stoppable(id string, retire bool) (unlock func(), a host.Agent, ok bool, err error) {
	owner, _, known := n.runtimes.belongs(id) // a runtime's session ids have forms of their own
	if !validID(id) && owner == nil && !known {
		return nil, a, false, fmt.Errorf("invalid session id %q", id)
	}
	no := func(code, why string) (func(), host.Agent, bool, error) {
		if retire {
			code = notRetirable // what hubs before #4754 know
		}
		return nil, a, false, refusal(code, why, nil)
	}
	_, terminalOnly := n.terminalOnly(id)
	switch {
	case n.isAssistantSession(id) || n.runtimeAssistant(id):
		return no(notRetirable, "assistant conversations are not stopped")
	case n.externalCodex(id) || owner != nil || known || terminalOnly:
		return no(noTerminal, "this session belongs to another tool")
	case n.restarting(id):
		// Refused at once rather than after the lock below, which a message carrying out a launcher switch holds for
		// minutes: stopping the agent it starts then would leave the switch for nothing (launcher_switch.go).
		return no(notRetirable, "still starting")
	}
	unlock = n.typing.lock(id) // not while a message is on its way in (a send may be resuming it right now)
	fail := func(code, why string) (func(), host.Agent, bool, error) {
		unlock()
		return no(code, why)
	}
	if r := n.starts.get(id); r != nil && r.ended.IsZero() {
		return fail(notRetirable, "still starting")
	}
	if a, ok = n.agent(id); !ok {
		unlock()
		return nil, a, false, nil
	}
	kind := host.ParsePane(a.PaneID).Kind
	if n.hosts.Get(kind) == nil {
		return fail(noTerminal, "this session host is not available")
	}
	if retire {
		if a.AgentStatus == proto.StatusWorking || a.AgentStatus == proto.StatusBlocked {
			return fail(notRetirable, "the agent is "+a.AgentStatus)
		}
		switch a.Agent {
		case "", "claude", "codex":
		default:
			return fail(notRetirable, "cannot stop a "+a.Agent)
		}
	}
	return unlock, a, true, nil
}

// quitAgent presses Ctrl+C twice in pane until session id's agent is no longer in it (or in any pane), and never
// closes the pane: the shell the agent ran in stays. An agent that does not quit is refused as not_stopped.
func (n *Node) quitAgent(ctx context.Context, id, pane string) (bool, error) {
	for range stopRounds {
		stopped, err := n.quitAgentRound(ctx, id, pane, nil, false)
		if err != nil {
			return false, err
		}
		if stopped {
			return true, nil
		}
	}
	return false, refusal(notStopped, "the agent did not quit", nil)
}

// quitAgentRound is one quitAgent attempt: two Ctrl+C presses, then a bounded wait for the session to leave pane.
// With only and requireFresh, an abandoned start uses the same primitive but every verification refresh must succeed
// for that pane's host; the ordinary quitAgent keeps its tolerant multi-round refresh behavior.
func (n *Node) quitAgentRound(ctx context.Context, id, pane string, only host.Host, requireFresh bool) (bool, error) {
	if requireFresh {
		// Do not let a successful discovery followed by an outage turn the first Ctrl+C pair into an unverified interrupt,
		// and do not send it to a shell after the agent has already left.
		if err := n.refreshHosts(ctx, only); err != nil {
			return false, err
		}
		if a, ok := n.agent(id); !ok || a.PaneID != pane {
			return true, nil
		}
	}
	if !requireFresh {
		if a, ok := n.agent(id); ok && a.PaneID == pane && n.nativeHarness(a.Agent).ConfirmsTerminalExit() {
			return n.quitCodexRound(ctx, id, a, only, stopWait)
		}
	}
	_ = n.sendKeys(ctx, pane, "ctrl+c")
	time.Sleep(200 * time.Millisecond)
	if err := n.sendKeys(ctx, pane, "ctrl+c"); err != nil {
		return false, err
	}
	for deadline := time.Now().Add(stopWait); ; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var err error
		if only != nil {
			err = n.refreshHosts(ctx, only)
		} else {
			err = n.refreshHosts(ctx)
		}
		if err == nil {
			a, ok := n.agent(id)
			if !ok || a.PaneID != pane {
				return true, nil
			}
		} else if requireFresh {
			return false, err
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false, nil
}

// resumed is what a Claude session that is not running is resumed with: the directory, launcher and model it was
// started with, the modes it ran in and its title as the tab's name.
type resumed struct {
	cwd, launcher, mode, effort, tab    string
	taskID, workspaceID, workspaceLabel string
	execution                           modelExecution
}

// resumeWith is how a Claude session that is not running comes back, by a message (send) or by a start that resumes
// it and leaves these out (session.start, fillResume).
func (n *Node) resumeWith(id string, opts sendOpts) resumed {
	st, _ := n.state.Get(id)
	r := resumed{cwd: st.Cwd, tab: n.resumeTabName(id), taskID: st.TaskID, workspaceID: st.WorkspaceID, workspaceLabel: st.WorkspaceLabel}
	if r.taskID == "" {
		r.taskID, r.workspaceID, r.workspaceLabel = opts.TaskID, opts.WorkspaceID, opts.WorkspaceLabel
	}
	r.launcher, r.execution = n.resumeLauncher(st, id, opts)
	r.execution.Source = st.ModelSource
	if r.cwd == "" {
		if p := n.transcriptPath(id); p != "" {
			if fi, err := os.Stat(p); err == nil {
				r.cwd = n.meta(p, fi).cwd
			}
		}
	}
	r.mode, r.effort = n.modesOf(id)
	if r.execution.UseEffort {
		r.effort = cmp.Or(r.execution.Effort, r.effort)
	}
	return r
}

// fillResume: a start that resumes a Claude session that is not running (the app's Resume Session, #4328) keeps what
// the session ran with for whatever the start leaves out (asked), as a message that resumes it does; before, it ran
// on the launcher's default model and wrote that over the one the session remembered. The model comes along only
// with the launcher it was picked for. A Codex or compatible thread resumes its own way (codex_resume.go), and a
// running session is not started again: both keep what was asked.
func (n *Node) fillResume(id string, asked resumed) resumed {
	if !validID(id) && n.agyResumeIdentity(id) == "" {
		return asked
	}
	if _, live := n.agent(id); live || n.codexPath(id) != "" {
		return asked
	}
	r := n.resumeWith(id, sendOpts{})
	out := asked
	if out.execution.Source.Role == "" {
		out.execution.Source = r.execution.Source
	}
	out.launcher = cmp.Or(asked.launcher, r.launcher)
	if out.launcher == r.launcher && asked.execution.Model == "" && asked.execution.Fingerprint == "" {
		out.execution.Model, out.execution.Fingerprint = r.execution.Model, r.execution.Fingerprint
	}
	out.cwd = cmp.Or(asked.cwd, r.cwd)
	out.mode = cmp.Or(asked.mode, r.mode)
	out.effort = cmp.Or(asked.effort, r.effort)
	out.tab = cmp.Or(asked.tab, r.tab)
	out.taskID = cmp.Or(asked.taskID, r.taskID)
	if r.taskID != "" && out.taskID == r.taskID {
		// The node's own task record is authoritative; a conflicting user workspace is never adopted.
		out.workspaceID = cmp.Or(r.workspaceID, asked.workspaceID)
		out.workspaceLabel = cmp.Or(r.workspaceLabel, asked.workspaceLabel)
	} else {
		out.workspaceID = cmp.Or(asked.workspaceID, r.workspaceID)
		out.workspaceLabel = cmp.Or(asked.workspaceLabel, r.workspaceLabel)
	}
	return out
}

// resumeTabName names the tab a session is resumed in: its title (Claude's AI title, or the one it was given), so
// the tab reads as it did before it was closed rather than agent-<n>.
func (n *Node) resumeTabName(id string) string {
	p := n.transcriptPath(id)
	if p == "" {
		return ""
	}
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return n.meta(p, fi).title
}

// newTab opens a tab in workspace ws for cwd, named tabName (or agent-<n>); with no workspace, a new one named after
// the directory, whose first tab it is. Its shell starts with startShellEnv where the engine takes one (startenv.go).
// The pane is marked as Persona's (personaTabToken, the session id when it is already known): once its agent exits,
// the tab stays with the shell, linked to the session (personatab.go).
func (n *Node) newTab(ctx context.Context, launch host.Launcher, cwd, ws, tabName, id string) (*host.Created, error) {
	ts := taskSpaceIn(ctx, launch)
	if c := adoptedPane(ctx); c != nil { // "Run Agent Here": the pane the user picked, not a new tab (panes_actions.go)
		if ts != nil {
			ts.adopted = true
		}
		return c, nil
	}
	if c, err := keptClaimOf(ctx).tab(ctx); err != nil || c != nil { // a failed start's kept tab (startremedy.go)
		if ts != nil {
			ts.adopted = true
		}
		return c, err
	}
	var created *host.Created
	var err error
	if ws == "" {
		label := filepath.Base(cwd)
		if ts != nil {
			label = ts.label
		}
		if created, err = createStartSpace(ctx, launch, cwd, label); err == nil && created.SlotID != "" {
			_ = renameSlot(ctx, launch, created.SlotID, tabLabel(tabName, nil))
		}
	} else {
		created, err = createStartSlot(ctx, launch, ws, cwd, tabLabel(tabName, n.tabLabels(ctx, launch, ws)))
		var missing *herdr.Error
		if h, ok := launch.(*herdrHost); ok && ctx.Value(reopenWorktreeWorkspaceKey{}) == true &&
			errors.As(err, &missing) && missing.Code == "workspace_not_found" {
			created, err = n.reopenWorktreeTab(ctx, h, ws, cwd, tabName)
		}
		if err == nil {
			if ts != nil && created != nil && created.SpaceID == "" {
				created.SpaceID = ws
			}
			n.closeWorktreeShells(ctx, launch, cmp.Or(created.SpaceID, ws), created.Pane.String()) // the Agent's tab is the worktree's tab now
		}
	}
	if err != nil {
		return nil, fmt.Errorf("创建终端标签页失败：%w", err)
	}
	n.forgetPane(created.Pane.String()) // a new tab: whatever ran in a pane of its id before, nothing runs in it yet
	ts.opened(created.SpaceID)
	markPersonaTab(ctx, launch, created.Pane, id)
	markTaskTerminal(ctx, launch, created.Pane)
	return created, nil
}
