package node

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Switching the model of a running Claude Code session from the app (issue #2434): the model picker in the composer
// sends {"model": id} with session.modes, and the node types `/model <id>` into the agent's box like a person would,
// through the same guards as a message (sendsafe.go): a dialog with the keyboard or a draft in the box refuses the
// switch with nothing typed. The screen is read again afterwards, so a rejected or unknown model is reported instead
// of claimed.
//
// Side effect to know: recent Claude Code saves the model a typed `/model <id>` picks as the default for new sessions
// too ("Set model to `Opus 5.5` and saved as your default for new sessions", seen in local transcripts); there is no
// session-only form of the command, and the popover says so.
//
// Only Claude Code's TUI sessions: a Codex thread on its app-server keeps its effort-only control (codex_effort.go),
// a headless Persona conversation switches model in its own chip, and every other agent has no command to type.

var modelCommand, modelOutcome = claude.ModelCommand, claude.ModelOutcome

type modelUnconfirmed = claude.ModelUnconfirmed

// modelLook is the pause between two looks at the screen after typing (a test shortens it).
var modelLook = 200 * time.Millisecond

const modelRecordMost = claude.ModelRecordMost

var modelRecorded = claude.ModelRecorded
var modelRecordIn = claude.ModelRecordIn

// modelPicker: Claude Code's /model picker is on screen (the command was taken as a bare /model, or a pick is open).
func modelPicker(screen string) bool {
	return strings.Contains(screen, "Select model") || (strings.Contains(screen, "Enter to confirm") && strings.Contains(screen, "Esc to exit"))
}

// pendingModel is a model the app switched to and the transcript has not shown yet.
type pendingModel struct {
	Model string
	// From is the model the transcript showed when it was switched: while it still shows that one, no reply has been
	// written since, so the app's pick stands.
	From string
	At   time.Time
}

// pendingModelTTL bounds how long a pick stands in for the transcript (a switch followed by no reply at all).
const pendingModelTTL = time.Hour

// awaitedModel is a switch typed into Claude Code that the wait after typing did not confirm. Claude Code can take
// longer than that wait to run a typed command (twelve seconds were seen on a long session, #10810): the switch is
// reported as unconfirmed, as before, and when Claude Code's own record of it shows in the transcript it is noted as
// the pick it is, so the app shows the model the session really runs.
type awaitedModel struct {
	Model, From string
	Path        string // the transcript
	Offset      int64  // where it ended when the command was typed: only what follows is this command's record
	Checked     int64  // its size at the last look: looked at again only once it grew
	At          time.Time
}

// awaitedModelTTL is how long a typed switch is still looked for.
const awaitedModelTTL = 5 * time.Minute

func (n *Node) awaitModel(id string, a awaitedModel) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m := n.modes[id]
	m.Awaited = &a
	n.modes[id] = m
}

// takeAwaitedModel notes an awaited switch as made once Claude Code recorded it, and lets go of one too old.
func (n *Node) takeAwaitedModel(id string) {
	n.mu.Lock()
	a := n.modes[id].Awaited
	n.mu.Unlock()
	if a == nil {
		return
	}
	recorded, size := false, a.Checked
	expired := time.Since(a.At) > awaitedModelTTL
	if !expired {
		st, err := os.Stat(a.Path)
		if err != nil || st.Size() == a.Checked {
			return
		}
		read := false
		if recorded, read = modelRecorded(a.Path, a.Offset, a.Model); !read {
			if st.Size()-a.Offset <= modelRecordMost {
				return // not read this time: looked at again
			}
			expired = true // too much written since: its record is not looked for any more
		}
		size = st.Size()
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	m := n.modes[id]
	if m.Awaited != a { // another switch since
		return
	}
	switch {
	case recorded:
		m.Awaited, m.Model = nil, &pendingModel{Model: a.Model, From: a.From, At: time.Now()}
	case expired:
		m.Awaited = nil
	default:
		next := *a
		next.Checked = size
		m.Awaited = &next
	}
	n.modes[id] = m
}

// shownModel is the model the session list shows: the app's pick while the transcript has not moved on from the model
// it had at the switch.
func (n *Node) shownModel(id, fromTranscript string) string {
	n.takeAwaitedModel(id)
	n.mu.Lock()
	m, ok := n.modes[id]
	n.mu.Unlock()
	if !ok || m.Model == nil {
		return fromTranscript
	}
	if fromTranscript != m.Model.From || time.Since(m.Model.At) > pendingModelTTL {
		return fromTranscript
	}
	if n.metaOf(id).modelAt.After(m.Model.At) {
		return fromTranscript
	}
	return m.Model.Model
}

// transcriptModel is the model the session's transcript last shows, "" when there is none.
func (n *Node) transcriptModel(id string) string {
	p := n.transcriptPath(id)
	if p == "" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return n.meta(p, st).model
}

func (n *Node) noteModel(id, model, from string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m := n.modes[id]
	m.Model, m.Awaited = &pendingModel{Model: model, From: from, At: time.Now()}, nil
	n.modes[id] = m
}

// setModel switches a running Claude Code session to model.
func (n *Node) setModel(ctx context.Context, id, model string) error {
	if st, ok := n.state.Get(id); ok && strings.TrimSpace(model) != "" {
		// A tier alias on a gateway provider is its model for that tier (#10365); one it names none for is left out as a
		// start leaves out its --model: `/model default` puts the session back on the provider's default, and no alias
		// reaches the gateway as a model's name.
		model = cmp.Or(n.claudeModelArg(st.Launcher, strings.TrimSpace(model)), "default")
	}
	cmd, err := modelCommand(model)
	if err != nil {
		return err
	}
	model = strings.TrimSpace(model)
	if n.isAssistantSession(id) {
		return fmt.Errorf("Persona 对话的模型在对话上方的芯片里换")
	}
	if n.externalCodex(id) || n.codexPath(id) != "" {
		return fmt.Errorf("Codex 的会话不支持在手机上切换模型")
	}
	if err := n.switchingRefusal(id); err != nil { // a launcher switch, maybe on the last connection's Node
		return err
	}
	// Outside sessions without a terminal pane switch session-only model via Persona's Claude plugin.
	if handled, err := n.ccPluginSetSettings(ctx, id, model, ""); handled {
		if err != nil {
			return err
		}
		n.noteModel(id, model, n.transcriptModel(id))
		n.notifySessions()
		return nil
	}
	// One at a time with the messages: a send in flight is typing into the same box.
	defer n.typing.lock(id)()
	pane, err := n.paneFor(ctx, id)
	if err != nil {
		return n.noPaneForModes(id)
	}
	if a, ok := n.agent(id); ok {
		if a.Agent != "" && a.Agent != "claude" {
			return fmt.Errorf("这个 Agent 不支持在手机上切换模型")
		}
		if a.AgentStatus == proto.StatusWorking || a.AgentStatus == proto.StatusBlocked {
			return refusal(proto.CodeModesModelBusy, i18n.T(i18n.Default, "rpc-errors.modes_model_busy"), nil)
		}
	}
	if c, ok := n.outsideClaude(id); ok && (c.Status == "busy" || c.Status == "waiting") {
		return refusal(proto.CodeModesModelBusy, i18n.T(i18n.Default, "rpc-errors.modes_model_busy"), nil)
	}
	// The same checks as a message: a dialog with the keyboard or a draft in the box refuses, nothing typed.
	if err := n.checkPane(ctx, pane, "claude", ""); err != nil {
		return err
	}
	// The transcript as it is now: its model, and where it ends. What Claude Code writes after this is its record of
	// the command typed below.
	record, from, recordFrom := n.transcriptPath(id), "", int64(0)
	if st, err := os.Stat(record); record != "" && err == nil {
		from, recordFrom = n.meta(record, st).model, st.Size()
	} else {
		record = ""
	}
	if err := n.prompt(ctx, pane, cmd); err != nil {
		if r := deliveryRefusal(err); r != nil {
			return r
		}
		return uncertain(err)
	}
	n.typing.typed(pane, cmd)
	var last string
	recorded := false
	for range 15 {
		time.Sleep(modelLook)
		if recorded, _ = modelRecorded(record, recordFrom, model); recorded {
			break // Claude Code's own word, whatever the screen shows by now
		}
		s, err := n.readPane(ctx, pane, "visible", 60)
		if err != nil {
			continue
		}
		last = s
		if modelPicker(s) { // taken as a bare /model: leave it as we found it
			_ = n.sendKeys(ctx, pane, "esc")
			return fmt.Errorf("Claude Code 打开了模型选择器而没有直接切换，已取消")
		}
		if modelOutcome(s, model) == nil {
			break
		}
	}
	if !recorded {
		if err := modelOutcome(last, model); err != nil {
			if errors.As(err, &modelUnconfirmed{}) && record != "" {
				// Typed, and Claude Code may yet run it: its record, when it comes, is taken up (takeAwaitedModel).
				n.awaitModel(id, awaitedModel{Model: model, From: from, Path: record, Offset: recordFrom, Checked: recordFrom, At: time.Now()})
			}
			return err
		}
	}
	n.noteModel(id, model, from)
	n.notifySessions()
	return nil
}

// setModelAndModes applies a request of session.modes: the model first (the efforts a model takes depend on it),
// then the mode and effort.
func (n *Node) setModelAndModes(ctx context.Context, id, model, mode, effort string, queueEffort bool) (bool, error) {
	if !n.isAssistantSession(id) {
		if c, t, ok := n.codexEffortThread(id); ok {
			if err := n.switchingRefusal(id); err != nil {
				return false, err
			}
			if mode != "" {
				return false, fmt.Errorf("Codex 的会话在手机上只能改思考强度和模型，权限模式要在电脑上改")
			}
			return false, n.setCodexSettings(ctx, id, c, t, model, effort)
		}
		if src, found := n.codexSource(id); found && codexDesktopChat(src) {
			if err := n.switchingRefusal(id); err != nil {
				return false, err
			}
			return false, n.codexDesktopModes(ctx, id, src, model, mode, effort)
		}
		if a, live := n.agent(id); live && mode == "" && (model != "" || effort != "") && n.terminalCodexSettings(id, a) {
			return false, n.queueTerminalCodexSettings(ctx, id, model, effort)
		}
		if mode == "" && (model != "" || effort != "") {
			m := strings.TrimSpace(model)
			if m != "" {
				if st, ok := n.state.Get(id); ok {
					m = cmp.Or(n.claudeModelArg(st.Launcher, m), "default")
				}
				if _, err := modelCommand(m); err != nil {
					return false, err
				}
			}
			if err := validModes("", effort); err != nil {
				return false, err
			}
			if handled, err := n.ccPluginSetSettings(ctx, id, m, effort); handled {
				if err != nil {
					return false, err
				}
				if m != "" {
					n.noteModel(id, m, n.transcriptModel(id))
				}
				if effort != "" {
					n.noteModes(id, "", effort)
				}
				n.notifySessions()
				return false, nil
			}
		}
	}
	if model != "" {
		if err := n.setModel(ctx, id, model); err != nil {
			return false, err
		}
	}
	var pending bool
	if mode != "" || effort != "" {
		var queued *bool
		if queueEffort {
			queued = &pending
		}
		if err := n.updateModes(ctx, id, mode, effort, queued); err != nil {
			return pending, err
		}
	}
	if !n.isAssistantSession(id) && !pending && (model != "" || effort != "") {
		n.state.Update(id, func(st *sessions.Record) bool {
			native := ""
			if model != "" {
				native = cmp.Or(n.claudeModelArg(st.Launcher, model), "default")
			}
			return st.ConfirmModel("claude", native, effort, effort != "")
		})
	}
	return pending, nil
}
