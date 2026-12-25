package node

import (
	"cmp"
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// App-server threads apply settings through thread/settings/update or the next turn/start.
// Embedded Codex terminals take the choice with the next message and resume the same thread.

// codexEffortLevels are Codex's reasoning efforts, weakest first: the Codex settings page's choices (codexconfig.go)
// and what a thread offers when its app-server's model/list does not name its model.
var codexEffortLevels = proto.CodexEffortLevels

// codexEffortThread is the app-server thread of a Codex session the phone drives through the protocol (sendCodex): a
// session an app-server lists (joined when the phone first writes to it) or a herdr pane already joined. Not a pane on
// the terminal route (its messages are typed), not a subagent (its parent drives it).
func (n *Node) codexEffortThread(id string) (*codexRemote, remoteThread, bool) {
	c, t, err := n.codexOwner(id)
	if err != nil || t.parent != "" {
		return nil, remoteThread{}, false
	}
	if a, live := n.agent(id); live && a.Agent == "codex" && !t.joined {
		return nil, remoteThread{}, false
	}
	return c, t, true
}

// efforts are the levels a thread on this app-server may be set to: its model's, from model/list; Codex's whole list
// when the model is unknown or not listed (or the list could not be read). Empty: the model takes no effort.
func (c *codexRemote) efforts(model string) []string {
	c.mu.Lock()
	e, ok := c.models[model]
	c.mu.Unlock()
	if model != "" && ok {
		return e.Levels
	}
	return codexEffortLevels
}

// defaultEffort is what a model runs with when its thread sets no effort; "" unknown.
func (c *codexRemote) defaultEffort(model string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.models[model].Default
}

// loadModels reads model/list once per connection (hidden models too: a thread may run one) for the efforts each model
// takes. Best effort: without it every thread offers codexEffortLevels.
func (c *codexRemote) loadModels() {
	ctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
	defer cancel()
	models, err := codex.ReadModels(ctx, c.wire.Call)
	if err != nil {
		c.n.logf("codex %s: model/list: %v; threads offer every effort level", c.spec.ID, err)
		return
	}
	c.mu.Lock()
	c.models = models
	c.mu.Unlock()
	c.n.notifyCodex()
}

// codexModelNow is the model a thread is shown with: the phone's choice still waiting for a turn/start (-32601), else
// what the app-server says the thread is configured with, else what its rollout last ran with.
func (n *Node) codexModelNow(id string, c *codexRemote, t remoteThread, rollout string) string {
	model, _ := n.codexPendingTurn(id, c, t)
	return cmp.Or(model, t.model, rollout)
}

// codexEffortNow displays the pending, native, or most recently observed effort.
func (n *Node) codexEffortNow(id string, c *codexRemote, t remoteThread, rollout string) string {
	model, effort := n.codexPendingTurn(id, c, t)
	return external.DisplayEffort(effort, t.effort, rollout, cmp.Or(model, t.model), c.defaultEffort)
}

// codexPending is the phone's choice of model and/or effort for a thread whose app-server answered
// thread/settings/update with -32601: the phone's next turn/start on it carries the choice. It holds only for the
// connection (conn: its generation) and thread it was made on.
type codexPending struct {
	external.PendingSettings
}

func (n *Node) codexPendingTurn(id string, c *codexRemote, t remoteThread) (model, effort string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m, ok := n.modes[id]
	if !ok || m.Codex == nil {
		return "", ""
	}
	if p := m.Codex; p.Matches(c.generation, t.id) {
		return p.Model, p.Effort
	}
	m.Codex = nil
	n.modes[id] = m
	return "", ""
}

// setCodexPending keeps (p) or drops (nil) the phone's choice waiting for a turn/start.
func (n *Node) setCodexPending(id string, p *codexPending) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.modes == nil && p != nil {
		n.modes = map[string]sessionModes{}
	}
	m, ok := n.modes[id]
	if !ok && p == nil {
		return
	}
	m.Codex = p
	n.modes[id] = m
}

func (n *Node) mergeCodexPending(id, conn, thread, model, effort string, clearEffort bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.modes == nil {
		n.modes = map[string]sessionModes{}
	}
	m := n.modes[id]
	var pending external.PendingSettings
	if m.Codex != nil {
		pending = m.Codex.PendingSettings
	}
	pending = pending.Merge(conn, thread, external.Settings{Model: model, Effort: effort, ClearEffort: clearEffort})
	if pending.Empty() {
		m.Codex = nil
	} else {
		m.Codex = &codexPending{PendingSettings: pending}
	}

	n.modes[id] = m
}

// dropCodexPending drops a choice waiting on thread of connection conn (its app-server no longer has the thread
// loaded: the session ended there).
func (n *Node) dropCodexPending(id, conn, thread string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if m, ok := n.modes[id]; ok && m.Codex != nil && m.Codex.Matches(conn, thread) {
		m.Codex = nil
		n.modes[id] = m
	}
}

// codexEffortRow fills in a Codex session's effort and the levels the phone may pick, when the phone drives it through
// its app-server; m is its rollout's meta (zero without one).
func (n *Node) codexEffortRow(id string, efforts *[]string, effort *string, m quickMeta) {
	// Readback is independent of control support: a terminal-only session still records its actual effort.
	*effort = m.effort
	c, t, ok := n.codexEffortThread(id)
	if !ok {
		return
	}
	model := n.codexModelNow(id, c, t, m.model)
	*efforts = c.efforts(model)
	if len(*efforts) > 0 {
		*effort = n.codexEffortNow(id, c, t, m.effort)
	} else {
		*effort = ""
	}
}

// setCodexEffort sets a thread's effort from the phone (no permission mode: modes.go refuses one first).
func (n *Node) setCodexEffort(ctx context.Context, id string, c *codexRemote, t remoteThread, effort string) error {
	return n.setCodexSettings(ctx, id, c, t, "", effort)
}

type agentSendModelPick struct {
	agent, model, effort string
	pending              *proto.PendingSwitch
}
type agentSendModelPickKey struct{}

func (n *Node) terminalCodexSettings(id string, a host.Agent) bool {
	st, ok := n.state.Get(id)
	return ok && st.Launcher != "" && st.Cwd != "" && a.Agent == "codex" &&
		host.ParsePane(a.PaneID).Kind == host.Herdr && n.codexPath(id) != ""
}

func (n *Node) queueTerminalCodexSettings(ctx context.Context, id, model, effort string) error {
	unlock := n.typing.lock(id)
	defer unlock()
	if err := n.switchingRefusal(id); err != nil {
		return err
	}
	a, live := n.agent(id)
	if !live || !n.terminalCodexSettings(id, a) {
		return n.stoppedRefusal(id)
	}
	if model != "" && !proto.ValidModelID(model) || effort != "" && !proto.ValidModelID(effort) {
		return refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.modes_unsupported"), nil)
	}
	st, _ := n.state.Get(id)
	if model == "" {
		model = cmp.Or(n.metaOf(id).model, st.Model)
		if ps := n.pendingSwitch(id); ps != nil && ps.Launcher == st.Launcher {
			model = cmp.Or(ps.Model, model)
		}
	}
	n.putPendingSwitch(id, &proto.PendingSwitch{Launcher: st.Launcher, Model: model, Effort: effort, At: time.Now().UTC()})
	return nil
}

func (n *Node) terminalCodexPick(ctx context.Context, id, text string, images []proto.Image) *agentSendModelPick {
	if n.liveEngine(id) != "codex" || codexCompactCommand(text, images) || codexTerminalCommand(text, len(images)) || exitCommand(text) {
		return nil
	}
	_ = n.state.Loaded(ctx)
	own, known := n.ownLauncher(id)
	if ps := n.pendingSwitch(id); known && ps != nil && ps.Agent == "" && ps.Launcher == own {
		return &agentSendModelPick{agent: "codex", model: ps.Model, effort: ps.Effort, pending: ps}
	}
	return nil
}

func (opts sendOpts) codexModelSend() bool {
	return opts.modelPick != nil && opts.modelPick.agent == "codex"
}

func (n *Node) sendCodexModelPickLocked(ctx context.Context, id, text string, images []proto.Image, opts sendOpts) error {
	pick := opts.modelPick
	if pick.effort != "" && !proto.ValidModelID(pick.effort) {
		return refusal("codex_refused", i18n.T(i18n.From(ctx), "rpc-errors.codex_send_effort"), nil)
	}
	if codexCompactCommand(text, images) || codexTerminalCommand(text, len(images)) || exitCommand(text) {
		return refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.modes_unsupported"), nil)
	}
	if pick.pending != nil {
		err := n.applyCodexModelPick(ctx, id, text, images, opts)
		if !errors.Is(err, external.ErrSettingsBusy) {
			return err
		}
		opts.modelPick = nil
		opts.ApplySwitch = false
		return n.sendLocked(ctx, id, text, images, opts)
	}
	if !n.cx.modelSends.waiting(id) {
		tokens, window := n.contextUse(id)
		if !opts.ReceiptOnly || !opts.CompactIfFull || !proto.ContextNearlyFull(tokens, window) {
			if err := n.applyCodexModelPick(ctx, id, text, images, opts); !errors.Is(err, external.ErrSettingsBusy) {
				return err
			}
		}
	}
	ahead, leave := n.cx.modelSends.reserve(id)
	markSendQueued(ctx)
	n.deferredInputs.Schedule(ctx, id, func(ctx context.Context) { n.deliverCodexModelPick(ctx, id, text, images, opts, ahead, leave) })
	return nil
}

// deliverCodexModelPick reserves each pick's place before its receipt. The
// current turn is never steered and each queued pick starts a separate turn.
func (n *Node) deliverCodexModelPick(ctx context.Context, id, text string, images []proto.Image, opts sendOpts, ahead <-chan struct{}, leave func()) {
	defer leave()
	if ahead != nil {
		<-ahead
	}
	ctx, cancel := context.WithTimeout(ctx, compactTurnWait)
	defer cancel()
	ctx, _ = withCompactNote(ctx)
	defer n.notifySessionsSoon()
	ticker := time.NewTicker(compactPoll)
	defer ticker.Stop()
	for {
		err := func() error {
			defer n.recovery.lock(id)()
			unlock, err := n.inputTurn(ctx, id)
			if err != nil {
				return err
			}
			defer unlock()
			return n.applyCodexModelPick(ctx, id, text, images, opts)
		}()
		if errors.Is(err, external.ErrSettingsBusy) {
			select {
			case <-ticker.C:
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		if err != nil && ctx.Err() != context.Canceled {
			n.logf("codex %s: queued model send: %v", id, err)
			n.sessionDomain().RecordLostInput(id, i18n.T(i18n.From(ctx), "rpc-errors.codex_send_queued_failed"), time.Now())
		}
		return
	}
}

// applyCodexModelPick is called with the input and recovery locks. An
// app-server must prove it already owns the thread before it is joined.
func (n *Node) applyCodexModelPick(ctx context.Context, id, text string, images []proto.Image, opts sendOpts) (result error) {
	if picked := opts.modelPick.pending; picked != nil {
		defer func() {
			if current := n.pendingSwitch(id); result == nil && current != nil && *current == *picked {
				n.putPendingSwitch(id, nil)
			}
		}()
	}
	a, live := n.agent(id)
	if cause := n.stopCause(id); cause == proto.StopUser || !live && cause != proto.StopUnknown {
		return n.stoppedRefusal(id)
	}
	if live && (a.AgentStatus == proto.StatusWorking || a.AgentStatus == proto.StatusBlocked) {
		return external.ErrSettingsBusy
	}
	c, t, err := n.codexOwner(id)
	switch {
	case err == nil:
		if t.status == proto.StatusWorking || t.status == proto.StatusBlocked {
			return external.ErrSettingsBusy
		}
		if err := c.join(ctx, id, true); err != nil {
			return refusal("codex_read_only", err.Error(), nil)
		}
		if err := n.compactForCodexModelPick(ctx, id, opts); err != nil {
			return err
		}
		return n.sendCodex(context.WithValue(ctx, agentSendModelPickKey{}, opts.modelPick), id, text, images)
	case !errors.Is(err, errCodexNoOwner):
		return refusal("codex_read_only", err.Error(), nil)
	case !live:
		return n.stoppedRefusal(id)
	default:
		return n.resumeTerminalCodexForPick(ctx, id, a, text, images, opts)
	}
}

func (n *Node) compactForCodexModelPick(ctx context.Context, id string, opts sendOpts) error {
	if !harness.ClaimDeferred(ctx) {
		return context.Canceled
	}
	if opts.CompactIfFull {
		tokens, window := n.contextUse(id)
		if proto.ContextNearlyFull(tokens, window) {
			if err := n.compactLocked(ctx, id); err != nil {
				return refusal(proto.CodeCompactFailed, err.Error(), nil)
			}
			noteCompact(ctx, false, true)
		}
	}
	return nil
}

// An embedded TUI app-server cannot be joined. Resume the same conversation
// in its original shell after the sole writer has exited.
func (n *Node) resumeTerminalCodexForPick(ctx context.Context, id string, a host.Agent, text string, images []proto.Image, opts sendOpts) error {
	st, known := n.state.Get(id)
	path := n.codexPath(id)
	h, ref, err := n.paneHost(a.PaneID)
	if err != nil || h.Kind() != host.Herdr || a.Agent != "codex" || !known || path == "" || st.Launcher == "" || st.Cwd == "" {
		return refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.modes_unsupported"), nil)
	}
	if err := n.refreshHosts(ctx, h); err != nil {
		return rpc.NotSent(err)
	}
	if cur, live := n.agent(id); !live || cur.PaneID != a.PaneID {
		return n.stoppedRefusal(id)
	} else if cur.AgentStatus != proto.StatusIdle && cur.AgentStatus != proto.StatusDone {
		return external.ErrSettingsBusy
	}
	if err := n.compactForCodexModelPick(ctx, id, opts); err != nil {
		return err
	}
	pick, meta := opts.modelPick, n.metaOf(id)
	st.Model = cmp.Or(meta.model, st.Model)
	st.ModelEffort = cmp.Or(pick.effort, meta.effort, st.ModelEffort)
	if pick.model != "" && st.Model != pick.model {
		st.Model, st.ModelEffort = pick.model, pick.effort
	}
	st.AppMode = codex.ResumePermission(st.AppMode, meta.sandbox, meta.mode)
	start, cancel := switchStartCtx(context.WithoutCancel(ctx), a, h, ref, nil, a.Cwd, st.Cwd)
	defer cancel()
	launch, argv, err := n.codexResumeArgv(start, st.Launcher, st.AppMode, st.Cwd, modelExecution{Model: st.Model, Effort: st.ModelEffort})
	if err != nil {
		return rpc.NotSent(err)
	}
	paths, err := n.saveImages(images)
	if err != nil {
		return rpc.NotSent(err)
	}
	selected, err := n.sessionSelectedSkills(ctx, id, text)
	if err != nil {
		return err
	}
	if len(selected) > 0 {
		text = selectedSkillInstructions(selected) + "\n\n" + text
	}
	box, err := n.codexScreen(ctx, a.PaneID)
	if err != nil {
		return rpc.NotSent(err)
	}
	if len(box.Queued) != 0 {
		return external.ErrSettingsBusy
	}
	if err := n.codexReady(ctx, a.PaneID, true); err != nil {
		return err
	}
	if err := n.refreshHosts(ctx, h); err != nil {
		return rpc.NotSent(err)
	}
	if cur, live := n.agent(id); !live || cur.PaneID != a.PaneID {
		return n.stoppedRefusal(id)
	} else if cur.AgentStatus != proto.StatusIdle && cur.AgentStatus != proto.StatusDone {
		return external.ErrSettingsBusy
	}
	if _, _, err := n.codexOwner(id); !errors.Is(err, errCodexNoOwner) {
		return refusal("codex_writer_busy", i18n.T(i18n.From(ctx), "rpc-errors.codex_send_writer_busy"), nil)
	}
	stopped, err := n.quitAgentRound(start, id, a.PaneID, h, true)
	if err != nil {
		return rpc.NotSent(err)
	}
	if !stopped || n.codexHeldNow(path) {
		return refusal(notStopped, i18n.T(i18n.From(ctx), "rpc-errors.codex_send_writer_busy"), nil)
	}
	if len(paths) > 0 {
		text = withAttachedImages(text, paths)
	}
	err = n.resumeCodex(start, launch, id, st, argv, text, a.WorkspaceID, "")
	if err != nil {
		return err
	}
	n.state.Update(id, func(v *sessions.Record) bool {
		changed := v.ConfirmModel("codex", st.Model, st.ModelEffort, true)
		changed = changed || v.AppMode != st.AppMode
		v.AppMode = st.AppMode
		return changed
	})
	n.notifySessionsSoon()
	return nil
}

func (n *Node) codexSettingValues(id string, c *codexRemote, t remoteThread, model, effort string) (sendEffort string, clearEffort bool, err error) {
	c.mu.Lock()
	models := c.models
	c.mu.Unlock()
	choice, err := external.SelectSettings(models, model, effort, func() (string, func() string) {
		rollout := n.metaOf(id)
		return n.codexModelNow(id, c, t, rollout.model), func() string { return n.codexEffortNow(id, c, t, rollout.effort) }
	})
	return choice.Effort, choice.ClearEffort, err
}

// setCodexSettings sets a thread's model and/or effort on its app-server (with -32601 turn/start fallback).
func (n *Node) setCodexSettings(ctx context.Context, id string, c *codexRemote, t remoteThread, model, effort string) error {
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	if model == "" && effort == "" {
		return nil
	}
	sendEffort, clearEffort, err := n.codexSettingValues(id, c, t, model, effort)
	if err != nil {
		return err
	}
	call, cancel := context.WithTimeout(ctx, codexEffortTimeout)
	update, err := c.turns().UpdateSettings(call, t.id, external.Settings{Model: model, Effort: sendEffort})
	cancel()
	switch {
	case update.Deferred:
		n.logf("codex %s: thread/settings/update: %v; settings go with the next message from the phone", id, update.Cause)
		n.mergeCodexPending(id, c.generation, t.id, model, sendEffort, clearEffort)
	case err == nil:
		n.setCodexPending(id, nil)
		n.confirmCodexModel(id, c, t.id, model, sendEffort, sendEffort != "" || clearEffort)
	default:
		// A rejected choice clears the previous pending selection as well.
		n.logf("codex %s: thread/settings/update: %v", id, update.Cause)
		n.setCodexPending(id, nil)
	}

	n.notifyCodex()
	return err
}

// codexEffortTimeout bounds thread/settings/update: a settings change answers at once, and the phone waits for it.
const codexEffortTimeout = 15 * time.Second

// metaOf is a session's transcript (rollout) meta, zero without one.
func (n *Node) metaOf(id string) quickMeta {
	if p := n.transcriptPath(id); p != "" {
		if st, err := os.Stat(p); err == nil {
			return n.meta(p, st)
		}
	}
	return quickMeta{}
}

// codexTurnSettingsTaken: a turn/start carried the pending model and/or effort; the thread runs with them from now on.
func (n *Node) codexTurnSettingsTaken(id string, c *codexRemote, thread, model, effort string) {
	n.mu.Lock()
	if m, ok := n.modes[id]; ok && m.Codex != nil {
		m.Codex.Taken(model, effort)
		if m.Codex.Empty() {
			m.Codex = nil
		}

		n.modes[id] = m
	}
	n.mu.Unlock()
	n.confirmCodexModel(id, c, thread, model, effort, effort != "")
}

func (n *Node) confirmCodexModel(id string, c *codexRemote, thread, model, effort string, setEffort bool) {
	c.noteThreadSettings(thread, model, effort, setEffort)
	if model == "" && !setEffort {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexEffortTimeout)
	defer cancel()
	actual, matched := external.ReadBackSettings(ctx, c.wire, thread, model, effort, setEffort)
	if matched {
		n.state.Update(id, func(st *sessions.Record) bool {
			return st.ConfirmModel("codex", actual.Model, actual.Effort, setEffort)
		})
	}
}

// noteThreadSettings records a thread's configured model and/or effort as this connection last learned them.
func (c *codexRemote) noteThreadSettings(thread, model, effort string, setEffort bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.threads[thread]
	if !ok {
		return
	}
	changed := false
	if model != "" && t.model != model {
		t.model = model
		changed = true
	}
	if setEffort && t.effort != effort {
		t.effort = effort
		changed = true
	}
	if changed {
		t.revision++
		c.threads[thread] = t
	}
}
