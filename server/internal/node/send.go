package node

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// paneFor returns the pane hosting a live session, refreshing herdr state once if needed.
func (n *Node) paneFor(ctx context.Context, id string) (string, error) {
	if a, ok := n.agent(id); ok {
		return a.PaneID, nil
	}
	if err := n.refreshHosts(ctx); err == nil { // the whole snapshot: agents the host does not detect (a compatible CLI) too
		if a, ok := n.agent(id); ok {
			return a.PaneID, nil
		}
	}
	// A botmux session parked for too long to be listed is still botmux's: a reply goes to botmux, which resumes it,
	// not to a claude --resume of ours.
	if h, ok := n.hosts.Get(host.Botmux).(*botmuxHost); ok {
		if _, a, err := h.row(ctx, id); err == nil {
			return a.PaneID, nil
		}
	}
	// A claude the user started in tmux has no host agent: its own record names the pane (#2562).
	if pane := n.outsidePaneOf(id); pane != "" {
		return pane, nil
	}
	return "", fmt.Errorf("session %s is not running", id)
}

func (n *Node) send(ctx context.Context, id, text string, images []proto.Image, opts sendOpts) error {
	if exitCommand(text) || opts.codexModelSend() {
		release := n.recovery.lock(id)
		defer release()
	}
	// Two sends at once (quick taps, two phones) would both find the box empty and type into each other, or the second
	// would see the first still in the box and be refused as a draft: one at a time, in the order they came.
	unlock, err := n.inputTurn(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	return n.sendLocked(ctx, id, text, images, opts)
}

// sendLocked sends to the agent with its input lock held.
func (n *Node) sendLocked(ctx context.Context, id, text string, images []proto.Image, opts sendOpts) error {
	if !exitCommand(text) {
		var err error
		text, err = n.hookInput(ctx, id, "", "", text)
		if err != nil {
			return err
		}
	}
	if opts.modelPick != nil {
		return n.sendCodexModelPickLocked(ctx, id, text, images, opts)
	}
	selectionText := text
	if handled, err := n.sendCreatedCodexApp(ctx, id, text, images); handled {
		return err
	}
	if n.externalCodex(id) {
		if n.codexResumable(ctx, id) {
			st, release := n.claimTerminalExitSend(ctx, id)
			if release != nil {
				defer release()
				if home, _, ok := n.codexThread(id); ok && !codexArchived(home, n.codexPath(id)) && n.codexResumable(ctx, id) {
					return n.resumeCodexThread(ctx, id, st.Launcher, text, images, "")
				}
			}
			return n.stoppedRefusal(id)
		}
		return n.sendCodex(ctx, id, text, images)
	}
	selected, err := n.sessionSelectedSkills(ctx, id, text)
	if err != nil {
		return err
	}
	if r := n.agentsListRefusal(id); r != nil { // claudebg.go
		return r
	}
	if _, live := n.agent(id); !live {
		// A claude outside Persona's panes has it open (another terminal, a background run): its peer inbox, or a
		// refusal saying why not; never a second claude on the same transcript (claudebg.go).
		if handled, err := n.sendOutside(ctx, id, text, images); handled {
			return err
		}
	}
	n.dropSuggestion(id)
	if exitCommand(text) && len(images) == 0 && !n.isAssistantSession(id) && !n.runtimeAssistant(id) {
		return n.exitAgent(ctx, id)
	}
	pane, err := n.paneFor(ctx, id)
	var stoppedLaunch sessions.Record
	var resumeClaim func()
	if err != nil {
		stoppedLaunch, resumeClaim = n.claimTerminalExitSend(ctx, id)
		if resumeClaim != nil {
			defer resumeClaim()
		}
		if n.codexPath(id) != "" {
			return n.stoppedRefusal(id)
		}
	}
	kind := "claude"
	if err == nil {
		if a, ok := n.agent(id); ok && a.Agent != "" {
			kind = a.Agent
		}
		// The switch the user picked, which their own message carries out (launcher_switch.go, engine_switch.go), read
		// once for the turn. One kept with the record waits for the hub's copy of it after a node restart.
		var ps *proto.PendingSwitch
		if opts.ApplySwitch && (kind == "claude" || kind == "codex") {
			_ = n.state.Loaded(ctx)
			ps = n.pendingSwitch(id)
		}
		if ps != nil && ps.Agent != "" {
			// The user's own message carries out the switch to the other engine they picked (engine_switch.go): the
			// agent is quit and the other engine started in the same terminal with the message behind a handoff, before
			// a Codex's app-server would take the message. While the agent is busy the message goes to it as always and
			// the switch waits; a failed switch is dropped with nothing typed.
			if handled, err := n.applyEngineSwitch(ctx, id, pane, kind, *ps, text, images, opts); handled {
				return err
			}
		}
		if kind == "codex" && host.ParsePane(pane).Kind == host.Herdr && codexTerminalCommand(text, len(images)) {
			// These commands belong to the TUI even when Persona has joined its thread over app-server.
			// A native panel may replace the input after Enter, so the normal prompt echo check does not apply.
			if err := n.codexReady(ctx, pane, false); err != nil {
				return err
			}
			err := n.hostPrompt(ctx, pane, strings.TrimSpace(text))
			if r := deliveryRefusal(err); r != nil {
				return r
			}
			return uncertain(err)
		}
		if kind == "codex" && n.codexJoined(id) {
			// On its app-server (codex_daemon.go): a turn or a steer, nothing typed — a draft in its box stays as it is.
			return n.sendCodex(ctx, id, text, images)
		}
		if kind == "claude" && ps != nil && ps.Agent == "" {
			n.leaveLimitQuestion(ctx, id, pane) // the switch moves it off its usage limit: Claude Code's question about it goes
		}
		if kind == "claude" && host.ParsePane(pane).Kind == host.Tmux && ownerDeliveryOf(ctx) != nil {
			// An outside Claude's unseen dialog must never take the owner's go-ahead: unlike an ordinary pane's legacy
			// best-effort read, this route may type only after a successful screen read (#5965).
			opts.readBox = true
		}
		if err := n.checkPaneFor(ctx, pane, kind, opts); err != nil { // sendsafe.go
			return err
		}
		if kind == "claude" && ps != nil && ps.Agent == "" { // one to the other engine waits, above
			// The user's own message carries out the switch to another launcher they picked (launcher_switch.go): the
			// agent is quit and resumed there, in the same terminal, and the message goes to it. While the agent is busy
			// the message goes on the launcher it runs on and the switch waits; a failed switch is dropped with nothing
			// typed.
			switched := false
			if pane, switched, err = n.applySwitch(ctx, id, pane, *ps); err != nil {
				return err
			}
			// The new claude came up behind a dialog of its own (start returns early then): the text would answer it.
			if switched {
				if err := n.checkPane(ctx, pane, "claude", ""); err != nil {
					return err
				}
			}
		}
	} else {
		if r := n.notRunningRefusal(ctx, id); r != nil {
			return r
		}
		// A claude outside Persona's panes that has it open (Claude's desktop app, another terminal, a background run)
		// is no stopped agent: refused as open elsewhere (openelsewhere.go).
		if r := n.openElsewhereRefusal(id); r != nil {
			return r
		}
		// An owner's message may bring back a recorded Claude terminal. Other stopped chats keep explicit Resume.
		resumesClaude := resumeClaim != nil && n.claudeTranscript(id, true) != ""
		if !resumesClaude && !n.freshFork(id) {
			return n.stoppedRefusal(id)
		}
		if resumesClaude {
			ctx = n.inKeptTerminal(ctx, id, stoppedLaunch.Cwd)
		}
		r := n.resumeWith(id, opts)
		if resumesClaude {
			if _, err, handled := n.runtimeResume(ctx, runtimeStartParams{Resume: id, Cwd: r.cwd, Launcher: r.launcher,
				PermissionMode: r.mode, Effort: r.effort, Model: r.execution.Model, Prompt: text,
				ClientMsgID: opts.ClientMsgID, Images: images}); handled {
				return err
			}
		}
		s, err := n.start(ctx, r.cwd, r.launcher, "", id, r.workspaceID, r.mode, r.effort, r.tab, "", "", r.execution)
		if err != nil {
			return err
		}
		n.forkStarted(id)
		pane = s.PaneID
		// start returns early when Claude comes up blocked (a dialog of its own): the text would answer it.
		if err := n.checkPane(ctx, pane, "claude", ""); err != nil {
			return err
		}
	}
	if kind == "claude" {
		// A queued ultracode switch goes in before this message while Claude rests; at work, the message joins Claude's
		// own queue and the switch waits for the turn to end (ultracode.go). Whatever becomes of the switch (its
		// ultracode_note says), the message is sent: only a command that may still sit in the input box is not typed
		// over.
		if typed, err := n.applyUltracode(ctx, id, pane); typed && err != nil {
			if err := n.ultracodeBoxClear(ctx, pane); err != nil {
				return err
			}
		}
	}
	// A switch to Claude Code whose first message a dialog held back (engine_switch.go): its handoff goes in front of
	// this message, whoever sends it, and is cleared once the message is in. One the session got a message since (typed
	// at the computer, or one sent with it whose arrival was not confirmed) or that it works without is dropped instead:
	// put in front again, it would come twice or after the conversation went on.
	var handoff *sessions.PendingHandoff
	if kind == "claude" {
		if st, ok := n.state.Get(id); ok && st.PendingHandoff != nil {
			handoff = st.PendingHandoff
			if a, _ := n.agent(id); a.AgentStatus == proto.StatusWorking || n.promptedSince(id, handoff.At) {
				n.logf("session %s: its pending handoff is dropped: the session got a message since", id)
				n.dropHandoff(id, handoff)
				handoff = nil
			} else {
				text = handoffMessage(handoff, text)
			}
		}
	}
	if len(selected) > 0 {
		// Recheck after pane readiness work; do not carry a selection across a changed environment.
		if _, err := n.sessionSelectedSkills(ctx, id, selectionText); err != nil {
			return err
		}
		text = selectedSkillInstructions(selected) + "\n\n" + text
	}
	paths, err := n.saveImages(images)
	if err != nil {
		return err
	}
	if len(paths) > 0 {
		// In a tag so it never mixes with what the user typed; the phone shows these as thumbnails.
		text = withAttachedImages(text, paths)
	}
	text = inertControls(text) // as the host pastes it (hostPrompt): the box and the transcript are matched against it
	var watch *promptWatch
	if kind == "claude" {
		text = keepImagePaths(text)
		if n.lifecycleHooks != nil {
			n.lifecycleHooks.MarkOutbound(id, text, time.Now())
		}
		watch = n.watchPrompt(id, text) // where the transcript ends before the typing: what comes after may be this (sendsafe_submit.go)
	}
	typedAt := time.Now()
	if err := n.nativeHarness(kind).SubmitTerminal(host.ParsePane(pane).Kind, harness.TerminalSubmission{
		Prompt: func() error { return n.prompt(ctx, pane, text) },
		TypeIntoBox: func() error {
			return n.codexType(ctx, pane, text, func(draft string) bool { return stillPrompted(draft, text) || codexPasted(draft) })
		},
		Verify: func() error { return n.codexSubmitted(ctx, pane) },
		Delivery: func(err error) error {
			if r := deliveryRefusal(err); r != nil {
				log.Printf("send %s: the host refused it, nothing typed: %v", id, err)
				return r
			}
			return uncertain(err)
		},
	}); err != nil {
		return err
	}
	n.typing.typed(pane, text)
	n.sessionDomain().ClearLostInput(id) // the message the start could not deliver went in now, or another one
	if kind == "claude" {
		confirmed, err := n.afterPrompt(ctx, id, pane, text, typedAt, watch) // sendsafe_submit.go
		if owner := ownerDeliveryOf(ctx); owner != nil && host.ParsePane(pane).Kind == host.Tmux {
			if err == nil && !confirmed {
				err = uncertain(errors.New("消息已经打进电脑上的 tmux，但会话记录里没有看到它：先在电脑上看一眼再决定要不要重发。"))
			}
			if err == nil {
				owner.as, owner.reason = deliveredUserInput, "" // typed and confirmed in the outside Claude's tmux pane (#5965)
			}
		}
		if handoff != nil && err == nil {
			n.dropHandoff(id, handoff) // in with this message (not when that is not known: promptedSince tells then)
		}
		return err
	}
	return nil
}

// Compact keeps its existing app-server implementation.
func codexTerminalCommand(text string, images int) bool {
	text = strings.TrimSpace(text)
	if text == "" || images != 0 || strings.ContainsAny(text, "\r\n") {
		return false
	}
	return slashcommands.CodexTerminalCommand(strings.Fields(text)[0])
}

// prompt submits text to the agent in a pane. A host only prompts agents it detects (herdr); for the others (a compatible CLI)
// the text is pasted into the pane and enter pressed, only while a program other than a shell runs in front of it
// (typeable).
func (n *Node) prompt(ctx context.Context, pane, text string) error {
	return n.promptWithGuard(ctx, pane, text, func() error { return n.typeable(ctx, pane) }, nil)
}

func (n *Node) promptWithGuard(ctx context.Context, pane, text string, beforePaste, beforeEnter func() error) error {
	err := n.hostPrompt(ctx, pane, text)
	if err == nil || !errors.Is(err, host.ErrNoAgent) {
		return err
	}
	return n.pasteWithGuard(ctx, pane, text, beforePaste, beforeEnter)
}

func (n *Node) pasteWithGuard(ctx context.Context, pane, text string, beforePaste, beforeEnter func() error) error {
	if err := beforePaste(); err != nil {
		return err
	}
	paste := pasteStart + inertControls(text) + pasteEnd
	if err := n.sendText(ctx, pane, paste); err != nil {
		return err
	}
	time.Sleep(150 * time.Millisecond) // the TUI takes the pasted text before the enter that submits it
	if beforeEnter != nil {
		if err := beforeEnter(); err != nil {
			return fmt.Errorf("terminal changed before submission: %s", err)
		}
	}
	return n.sendKeys(ctx, pane, "enter")
}

// errShellOnly: the pane runs nothing but a shell in front (its agent exited), which would run typed text as a
// command; nothing was typed (#1185).
var errShellOnly = errors.New("only a shell in the pane")

// typeable: a pane whose agent the host does not know takes typed text only while a program other than a shell runs
// in front of it. The shell itself is in front once the agent exits, so "any process" is not enough, and pasting does
// not help: the enter after it runs the whole paste. A host that cannot say, or a failed check, types nothing.
func (n *Node) typeable(ctx context.Context, pane string) error {
	h, ref, err := n.paneHost(pane)
	if err != nil {
		return err
	}
	f, ok := h.(host.ForegroundNamer)
	if !ok {
		return host.Mark(fmt.Errorf("%s cannot say what runs in %s", h.Kind(), pane), host.ErrNotDelivered)
	}
	names, err := f.PaneForeground(ctx, ref)
	if err != nil {
		return host.Mark(fmt.Errorf("cannot check what runs in %s: %w", pane, err), host.ErrNotDelivered)
	}
	for _, name := range names {
		if !shellProgram(name) {
			return nil
		}
	}
	return host.Mark(host.Mark(fmt.Errorf("no agent runs in %s, only %q", pane, names), host.ErrNotDelivered), errShellOnly)
}

const imagePathLine = harness.ImagePathLine

var withAttachedImages, keepImagePaths = harness.WithAttachedImages, harness.KeepImagePaths

func (n *Node) saveImages(images []proto.Image) ([]string, error) {
	return harness.SaveImages(n.dir, time.Now(), identity.NewUUID, images)
}

func (n *Node) keys(ctx context.Context, id string, keys []string, text string) error {
	if err := n.switchingRefusal(id); err != nil { // a launcher switch, maybe on the last connection's Node
		return err
	}
	n.dropSuggestion(id) // whatever goes in replaces or sends it
	pane, err := n.paneFor(ctx, id)
	if err != nil {
		return err
	}
	if text != "" && !n.canTypeText(pane) {
		// A host that cannot type without submitting: text and then enter is a prompt; anything else was refused
		// before any key was pressed (typingRefusal).
		if len(keys) != 1 || keys[0] != "enter" {
			return refusal(cannotType, cannotTypeMessage, nil)
		}
		err := n.hostPrompt(ctx, pane, text)
		if r := deliveryRefusal(err); r != nil {
			return r
		}
		return err
	}
	if text != "" {
		if err := n.sendText(ctx, pane, text); err != nil {
			return err
		}
	}
	if len(keys) > 0 {
		return n.sendKeys(ctx, pane, keys...)
	}
	return nil
}

const (
	pasteStart  = screen.PasteStart
	inertEscape = screen.InertEscape
	pasteEnd    = screen.PasteEnd
)
