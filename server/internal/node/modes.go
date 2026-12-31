package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// Permission mode and effort level of a Claude session, chosen from the app.
//
// Shown: the transcript records the mode on every prompt and the effort on every reply; a value set from the app
// wins until the transcript shows a newer one (a TUI only writes the mode down with the next prompt). An assistant
// conversation's are persisted with its session state and always win (persistModes, #2416).
// Set: at start as --permission-mode / --effort; later, headless conversations take control requests on stdin and
// TUI sessions are driven like a person would: shift+tab cycles the mode, and the /effort picker's "s" sets the
// level for this session only (`/effort <level>` would also save it as the default for new sessions).

// "auto" is the model's own default level (Claude Code 2.1.316). It is not a level Claude Code takes everywhere:
// --effort rejects it (with a warning, falling back to the default), settings.json ignores it, and the /effort
// picker has no slot for it; only `/effort auto` knows it, and that also clears the model's saved default. So
// auto starts a session without --effort, is `effortLevel: null` for a headless one, and in a TUI is the picker's
// slot marked as the model's default. Transcripts record the level replies actually ran at, never "auto".

const effortAuto = "auto"

var effortLevels = append([]string{effortAuto}, proto.EffortLevels...)

var permissionModes = proto.PermissionModes

// processArgv reads a process' arguments without running anything (kern.procargs2, /proc/<pid>/cmdline); tests stub it.
var processArgv = readProcessArgv

// claudeCanBypass: the claude process pid was started with a flag that puts bypassPermissions in its shift+tab cycle,
// so tuiSetMode can reach Allow All while it runs (#1379). False when its arguments cannot be read.
func claudeCanBypass(pid int) bool {
	if pid <= 0 {
		return false
	}
	args, err := processArgv(pid)
	return err == nil && argsCanBypass(args)
}

// argsCanBypass: --dangerously-skip-permissions, --allow-dangerously-skip-permissions or --permission-mode
// bypassPermissions among a claude's arguments, before a "--" (what follows it is the prompt).
func argsCanBypass(args []string) bool {
	for i, a := range args {
		switch {
		case a == "--":
			return false
		case a == "--dangerously-skip-permissions", a == "--allow-dangerously-skip-permissions", a == "--permission-mode="+proto.ModeBypass:
			return true
		case a == "--permission-mode" && i+1 < len(args) && args[i+1] == proto.ModeBypass:
			return true
		}
	}
	return false
}

// argsPermissionMode returns the explicit --permission-mode passed before "--" in a claude process's arguments, or "".
func argsPermissionMode(args []string) string {
	mode := ""
	for i, a := range args {
		switch {
		case a == "--":
			return mode
		case strings.HasPrefix(a, "--permission-mode="):
			mode = strings.TrimPrefix(a, "--permission-mode=")
		case a == "--permission-mode" && i+1 < len(args):
			mode = args[i+1]
		}
	}
	return mode
}

// sessionModes is a mode / effort the app set, with when, until the transcript catches up.
type sessionModes struct {
	Mode, Effort     string
	ModeAt, EffortAt time.Time
	// Codex: an effort waiting for the phone's next turn/start on a Codex thread whose app-server has no
	// thread/settings/update (codex_effort.go); nil none. Apart from Mode / Effort, which are Claude's.
	Codex *codexPending
	// App: the effort the phone set for the next turn of a chat of the Codex App (codex_desktop_effort.go); nil none.
	App *desktop.Pick
	// Model: the model the app switched a Claude Code session to, shown until its transcript shows another (model_switch.go).
	Model *pendingModel
	// Awaited: a model switch typed into Claude Code and not confirmed in time, taken up as Model once Claude Code's
	// own record of it shows in the transcript (model_switch.go).
	Awaited   *awaitedModel
	Ultracode *ultracodeState // independent, session-only workflow switch (ultracode.go)
}

// validModes is validModesFor for Claude Code.
func validModes(mode, effort string) error { return validModesFor("claude", mode, effort) }

// validModesFor refuses a permission mode no session has, and an effort the CLI kind does not declare
// (harnesspolicy.Engine). auto, the model's own default, is none of its levels and always taken.
func validModesFor(kind, mode, effort string) error {
	if mode != "" && !slices.Contains(permissionModes, mode) {
		engine, _ := harnesspolicy.EngineOf(kind)
		if _, ok := engine.Permissions.Modes[mode]; !ok {
			return refusal("invalid_argument", fmt.Sprintf("unknown permission mode %q", mode), nil)
		}
	}
	if effort != effortAuto && !modelcatalog.Accepts(harnesspolicy.NamedCLI(kind), nil, effort) {
		return unknownEffort(effort)
	}
	return nil
}

func unknownEffort(effort string) error {
	return refusal("invalid_argument", fmt.Sprintf("unknown effort level %q", effort), nil)
}

// validLauncherModes is validModesFor for launcher, which runs kind: its catalog may name a level before the CLI's
// declaration does.
func (n *Node) validLauncherModes(ctx context.Context, launcher, kind, mode, effort string) error {
	if err := validModesFor(kind, mode, ""); err != nil || effort == "" || effort == effortAuto {
		return err
	}
	if _, known := harnesspolicy.EngineOf(kind); (known || kind == "") && validModesFor(kind, "", effort) == nil {
		return nil
	}
	if slices.Contains(n.catalogEfforts(ctx, launcher, kind), effort) {
		return nil
	}
	return unknownEffort(effort)
}

// A runtime supplies its launcher's agent and catalog. Native launchers can
// accept their common levels without probing the shell.
func (n *Node) validAssistantModes(ctx context.Context, launcher, mode, effort string) error {
	if err := validModes(mode, ""); err != nil || effort == "" || effort == effortAuto {
		return err
	}
	launcher = launcherOr(launcher, "claude")
	if runtime := n.assistantRuntime(launcher); runtime != nil {
		catalog, _ := launcherModelsOf(runtime, launcher)
		return n.validLauncherModes(ctx, launcher, catalog.Agent, "", effort)
	}
	if validModes("", effort) == nil {
		return nil
	}
	agent, err := n.assistantAgent(ctx, launcher)
	if err != nil {
		return err
	}
	return n.validLauncherModes(ctx, launcher, agent, "", effort)
}

// modeFlags are the claude flags starting a session with a mode / effort (values already validated).
func modeFlags(mode, effort string) string {
	var b strings.Builder
	if args := harnesspolicy.Claude.Args(mode); len(args) != 0 {
		b.WriteByte(' ')
		b.WriteString(strings.Join(args, " "))
	}
	if effort != "" && effort != effortAuto { // no flag is the model's default
		b.WriteString(" --effort " + shellQuote(effort)) // a word of the CLI's catalog, not of ours
	}
	return b.String()
}

func (n *Node) noteModes(id, mode, effort string) {
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	m := n.modes[id]
	if mode != "" {
		m.Mode, m.ModeAt = mode, now
	}
	if effort != "" {
		m.Effort, m.EffortAt = effort, now
	}
	n.modes[id] = m
}

// persistModes keeps an assistant conversation's mode / effort set from the app in its session state (the hub's
// Postgres), so they outlive the node and win over the transcript ("" leaves one as it is).
func (n *Node) persistModes(id, mode, effort string) {
	if n.state == nil || id == "" || (mode == "" && effort == "") {
		return
	}
	st, _ := n.state.Get(id)
	if (mode == "" || st.AppMode == mode) && (effort == "" || st.AppEffort == effort) {
		return
	}
	if mode != "" {
		st.AppMode = mode
	}
	if effort != "" {
		st.AppEffort = effort
	}
	n.state.Put(id, st)
}

// currentModes is the session's mode and effort: from its transcript, or what the app set since.
func (n *Node) currentModes(id string, m quickMeta) (mode, effort string) {
	return n.currentModesWithEffort(id, m, terminalEffort{})
}

func (n *Node) currentModesWithEffort(id string, m quickMeta, confirmed terminalEffort) (mode, effort string) {
	mode, effort = m.mode, m.effort
	if mode != "" && !slices.Contains(permissionModes, mode) && n.isAssistantSession(id) {
		mode = modeFromCodex(mode, m.sandbox) // a Codex rollout records its approval policy and sandbox
	}
	// An assistant conversation's mode and effort set from the app (persisted, persistModes) win over its transcript:
	// only the node changes them, and a transcript keeps recording the mode it was started in until the next prompt.
	if n.state != nil {
		if st, ok := n.state.Get(id); ok {
			if st.AppMode != "" {
				mode = st.AppMode
			}
			if st.AppEffort != "" {
				effort = st.AppEffort
			}
		}
	}
	n.mu.Lock()
	set, ok := n.modes[id]
	n.mu.Unlock()
	if ok {
		if set.Mode != "" && set.ModeAt.After(m.modeAt) {
			mode = set.Mode
		}
		if set.Effort != "" && set.EffortAt.After(m.effortAt) {
			effort, m.effortAt = set.Effort, set.EffortAt
		}
	}
	if confirmed.at.After(m.effortAt) {
		effort = confirmed.value
	}
	return mode, effort
}

// modeFromCodex reads the app's mode back from what an assistant's Codex turn ran with (codexPolicy in reverse), so
// it survives a node restart. acceptEdits runs like default and reads back as default.
func modeFromCodex(approval, sandbox string) string {
	// Older assistant turns used node-approved untrusted requests for full access.
	if approval == "untrusted" && sandbox == "danger-full-access" {
		return proto.ModeBypass
	}
	for _, mode := range []string{"default", "auto", "plan", proto.ModeBypass} {
		if a, s := codexPolicy(mode); a == approval && s == sandbox {
			return mode
		}
	}
	return ""
}

// modesOf is currentModes for a session id, reading its transcript meta when there is one.
func (n *Node) modesOf(id string) (mode, effort string) {
	var m quickMeta
	if p := n.transcriptPath(id); p != "" {
		if st, err := os.Stat(p); err == nil {
			m = n.meta(p, st)
		}
	}
	n.mu.Lock()
	a := n.agents[id]
	n.mu.Unlock()
	if a.Agent == "claude" && a.PaneID != "" {
		_, confirmed := n.switches().terminalEfforts(id)
		if confirmed.pane == a.PaneID {
			return n.currentModesWithEffort(id, m, confirmed)
		}
	}
	return n.currentModes(id, m)
}

// setModes changes a running session's permission mode and / or effort level ("" leaves one as it is).
func (n *Node) setModes(ctx context.Context, id, mode, effort string) error {
	return n.updateModes(ctx, id, mode, effort, nil)
}

func (n *Node) updateModes(ctx context.Context, id, mode, effort string, pending *bool) error {
	if !n.isAssistantSession(id) {
		if err := n.switchingRefusal(id); err != nil { // a launcher switch, maybe on the last connection's Node
			return err
		}
		// A Codex thread on its app-server takes Codex's efforts, checked against its model (codex_effort.go).
		if c, t, ok := n.codexEffortThread(id); ok {
			if mode != "" {
				return fmt.Errorf("Codex 的会话在手机上只能改思考强度和模型，权限模式要在电脑上改")
			}
			if effort == "" {
				return nil
			}
			return n.setCodexEffort(ctx, id, c, t, effort)
		}
	}
	if err := validModes(mode, effort); err != nil {
		return err
	}
	if n.isAssistantSession(id) {
		n.mu.Lock()
		p := n.procs[id]
		n.mu.Unlock()
		if p != nil && p.alive() && p.agent == "claude" {
			p.settingsMu.Lock()
			defer p.settingsMu.Unlock()
			if p.needsRestartFor(mode) {
				// bypassPermissions requires a new process. Record the
				// choice while holding the same lock as ordinary changes, so an older ACK cannot overwrite it.
				n.noteModes(id, mode, "")
				n.persistModes(id, mode, "")
				p.mu.Lock()
				active := p.busy || p.inventory.HasTasks()
				p.mu.Unlock()
				if !active {
					n.stopAssistant(id)
					n.noteModes(id, "", effort)
					n.persistModes(id, "", effort)
					n.notifySessions()
					return nil
				}
				mode = "" // Keep the active turn; the next idle message restarts it in bypass mode.
				p.mu.Lock()
				p.pendingRestart = true
				p.mu.Unlock()
			}
			return n.applyAssistantModes(ctx, p, mode, effort)
		}
		if n.runtimeAssistant(id) {
			if h, _, _ := n.runtimes.belongs(id); h != nil {
				_, err := runtimePeerCall(ctx, h, "session.modes", map[string]any{"session_id": id, "permission_mode": mode, "effort": effort, "assistant": true})
				if err != nil {
					return err
				}
			}
		}
		n.noteModes(id, mode, effort)
		n.persistModes(id, mode, effort)
		if p != nil && p.alive() {
			if effort != "" {
				p.mu.Lock()
				p.model.Effort = effort
				p.mu.Unlock()
				if st, ok := n.state.Get(id); ok {
					st.ModelEffort = effort
					n.state.Put(id, st)
				}
			}
		} // else: applied when the next message starts the process
		n.notifySessions()
		return nil
	}
	if n.codexPath(id) != "" { // not driven through an app-server: no way to set either
		return fmt.Errorf("Codex 的会话不支持在手机上改权限模式和思考强度")
	}
	if mode == "" && effort != "" {
		if handled, err := n.ccPluginSetSettings(ctx, id, "", effort); handled {
			if err != nil {
				return err
			}
			n.noteModes(id, "", effort)
			n.notifySessions()
			return nil
		}
	}
	if mode != "" {
		// Allow All for a claude that has no bypass flag: no key reaches it, so it is restarted in it once its turn is
		// over (mode_restart.go, #6476). Any other pick drops such a restart that waits.
		if n.needsModeRestart(id, mode) {
			if err := n.restartable(ctx, id); err == nil {
				if err := n.queueModeRestart(id, mode); err != nil {
					return err
				}
				mode = ""
				if effort == "" {
					return nil
				}
			}
		} else {
			n.dropModeRestart(id, mode)
		}
	}
	if effort != "" {
		unlock, err := n.inputTurn(ctx, id)
		if err != nil {
			return err
		}
		defer unlock()
	}
	unlockModes := n.switches().modesInput.lock(id)
	defer unlockModes()
	pane, err := n.paneFor(ctx, id)
	if err != nil {
		return n.noPaneForModes(id)
	}
	if mode != "" {
		stopDriving := n.driveModes(id)
		err := n.tuiSetMode(ctx, pane, mode)
		stopDriving()
		if err != nil {
			return err
		}
		n.noteModes(id, mode, "")
	}
	if effort != "" {
		if c, ok := n.outsideClaude(id); ok && (c.Status == "busy" || c.Status == "waiting") {
			return refusal(proto.CodeModesEffortBusy, i18n.T(i18n.Default, "rpc-errors.modes_effort_busy"), nil)
		}
		if err := n.setTerminalEffort(ctx, id, pane, effort, pending); err != nil {
			return err
		}
	}
	n.notifySessions()
	return nil
}

// noPaneForModes is the refusal of a mode, effort, model or ultracode change for a session with no pane to drive. A
// Claude running in Claude's desktop app or a terminal Persona does not drive is told to change it there: its peer
// inbox carries messages only and a message never gives it a pane, so "send a message first" would not help (#1843).
func (n *Node) noPaneForModes(id string) error {
	if _, outside := n.outsideClaude(id); outside {
		return refusal(proto.CodeModesOnComputer, i18n.T(i18n.Default, "rpc-errors.modes_on_computer"), nil)
	}
	return refusal(proto.CodeModesNotRunning, i18n.T(i18n.Default, "rpc-errors.modes_not_running"), nil)
}

// tuiPromptingScreen reports a visible composer even when the mode hint is absent.
func tuiPromptingScreen(text string) bool { return terminal.ComposerVisible(text) }

func (n *Node) tuiSetMode(ctx context.Context, pane, mode string) error {
	return n.claudeTerminal().SetMode(ctx, pane, mode)
}

// promptHasDraft: something the user typed sits in Claude's input box. Read with colors where the host can, so the
// grey next-message suggestion Claude Code shows after a turn (and its new-session tip) count as empty; a plain read
// can only tell the tip apart (terminal.PromptEmpty).
func (n *Node) promptHasDraft(ctx context.Context, pane string) (bool, error) {
	if !n.plainScreen(pane) {
		if s, err := n.readPaneANSI(ctx, pane, "visible", 60); err == nil {
			if in := screen.ClaudeInput(s); in.Box {
				return in.Draft, nil
			}
		}
	}
	plain, err := n.readPane(ctx, pane, "visible", 60)
	if err != nil {
		return false, err
	}
	return !terminal.PromptEmpty(plain), nil
}

func (n *Node) tuiSetEffort(ctx context.Context, pane, effort string) error {
	return n.claudeTerminal().SetEffort(ctx, pane, effort, claudeTerminalPanes{n})
}

func (p claudeTerminalPanes) HasDraft(ctx context.Context, pane string) (bool, error) {
	return p.node.promptHasDraft(ctx, pane)
}

func (p claudeTerminalPanes) CanTypeText(pane string) bool {
	return p.node.canTypeText(pane)
}

func (p claudeTerminalPanes) Prompt(ctx context.Context, pane, text string) error {
	return p.node.hostPrompt(ctx, pane, text)
}

func (p claudeTerminalPanes) Text(ctx context.Context, pane, text string) error {
	return p.node.sendText(ctx, pane, text)
}

// syncAssistantModes applies the settings for a new or resumed process before its next message.
func (n *Node) syncAssistantModes(ctx context.Context, p *assistantProc) error {
	if p.agent == "codex" {
		return nil // Codex gets them with each turn (codexPolicy).
	}
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	n = p.ownerOr(n)
	mode, effort := n.modesOf(p.id)
	n.mu.Lock()
	if n.modes[p.id].Effort == effortAuto {
		// The concrete level in the transcript is what auto resolved to, not a new choice.
		effort = effortAuto
	}
	n.mu.Unlock()
	p.mu.Lock()
	if p.model.UseEffort {
		effort = p.model.Effort
	}
	p.mu.Unlock()
	return n.setAssistantModes(ctx, p, mode, effort)
}

// applyAssistantModes is setAssistantModes for a change made in the app: the list goes out with it at once.
func (n *Node) applyAssistantModes(ctx context.Context, p *assistantProc, mode, effort string) error {
	defer func() { p.ownerOr(n).notifySessions() }()
	return n.setAssistantModes(ctx, p, mode, effort)
}

// setAssistantModes commits each field only after Claude acknowledges it. A refused startup setting also
// restores the previously recorded choice, so the next message does not silently retry it. settingsMu is held.
// It pushes no list: the message it runs for (syncAssistantModes) has one pushed once its line is written, and
// building one here held every send up for as long as a list takes on a busy computer.
func (n *Node) setAssistantModes(ctx context.Context, p *assistantProc, mode, effort string) error {
	for _, field := range []string{"mode", "effort"} {
		p.mu.Lock()
		want, previous := mode, p.mode
		if field == "effort" {
			want, previous = effort, p.effort
		}
		restart := field == "mode" && p.needsRestartForLocked(want)
		p.mu.Unlock()
		if want == "" || restart {
			continue
		}
		var err error
		if want != previous {
			req := map[string]any{"subtype": "set_permission_mode", "mode": want}
			if field == "effort" {
				var level any = want
				if want == effortAuto {
					level = nil
				}
				req = map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": level}}
			}
			err = p.control(ctx, req)
		}
		if err != nil {
			// Startup may already have recorded both requested values. Restore every field that was not
			// accepted, including an effort request we never reached after a refused mode.
			n.recordAssistantMode(p, field, previous)
			if field == "mode" && effort != "" {
				p.mu.Lock()
				previousEffort := p.effort
				p.mu.Unlock()
				n.recordAssistantMode(p, "effort", previousEffort)
			}
			var refused *rpc.Error
			if !errors.As(err, &refused) {
				// An unconfirmed request might still apply later. Retire this process so a late response
				// cannot leave the conversation running with a setting the client was told had failed.
				var timeout *assistantrt.ControlTimeoutError
				if errors.As(err, &timeout) {
					n.logf("assistant %s: control_timeout stage=%s wait_ms=%d", short(p.id), timeout.Stage, timeout.Wait.Milliseconds())
				}
				p.startupLog.StopReason(err.Error())
				n.logf("assistant %s: control request %s failed after startup elapsed_ms=%d: %v; stopping process from node", short(p.id), field, time.Since(p.born).Milliseconds(), err)
				p.stop()
				return assistantrt.UnconfirmedControl(err)
			}
			return err
		}
		n.recordAssistantMode(p, field, want)
	}
	return nil
}

func (n *Node) recordAssistantMode(p *assistantProc, field, value string) {
	if value == "" {
		value = "default"
		if field == "effort" {
			value = effortAuto
		}
	}
	n = p.ownerOr(n)
	p.mu.Lock()
	if field == "mode" {
		p.mode = value
	} else {
		p.effort, p.model.Effort = value, value
	}
	p.mu.Unlock()
	if field == "mode" {
		n.noteModes(p.id, value, "")
		n.persistModes(p.id, value, "")
	} else {
		n.noteModes(p.id, "", value)
		n.persistModes(p.id, "", value)
		if n.state != nil {
			if st, ok := n.state.Get(p.id); ok && st.ModelEffort != value {
				st.ModelEffort = value
				n.state.Put(p.id, st)
			}
		}
	}
}
