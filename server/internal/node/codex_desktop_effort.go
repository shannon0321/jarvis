package node

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The model and effort a chat of the Codex App runs its next turn with, changed from the phone (#5575) as with the
// App's own picker: the window that owns the chat is asked over the App's bus (codex_desktop.go) to update the thread's
// settings for its next turn (thread-follower-update-thread-settings), so a running turn goes on as it was, and the
// App's picker shows the new model and effort too. The change counts once the window's read-model-settings shows it.
//
// The levels offered are what the chat's model takes on the App's own codex (model/list), as for a thread on an
// app-server (codex_effort.go); the phone's choice is shown until a turn starts after it, whose record then tells.

func (n *Node) codexDesktopEffortRow(s *proto.Session, src codexSource, m quickMeta) {
	observed := desktop.ObservedSettings{Model: m.model, Effort: m.effort, ModelAt: m.modelAt, EffortAt: m.effortAt}
	desktopCatalog.ProjectSettings(s, src.home, src.thread, observed, n.codexAppPickOf(s.SessionID))
}

func (n *Node) codexAppPickOf(id string) *desktop.Pick {
	n.mu.Lock()
	defer n.mu.Unlock()
	if p := n.modes[id].App; p != nil {
		cp := *p
		return &cp
	}
	return nil
}

func (n *Node) setCodexAppPick(id, model string, setModel bool, effort string, setEffort bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.modes == nil {
		n.modes = map[string]sessionModes{}
	}
	now := time.Now()
	m := n.modes[id]
	var next desktop.Pick
	if m.App != nil {
		next = *m.App
	}
	next = next.With(model, setModel, effort, setEffort, now)
	m.App = &next
	n.modes[id] = m
}

// codexDesktopModes is session.modes for a chat of the Codex App: its model and effort. Permission modes remain the
// App's to change.
func (n *Node) codexDesktopModes(ctx context.Context, id string, src codexSource, model, mode, effort string) error {
	if mode != "" {
		return fmt.Errorf("Codex 的会话在手机上只能改思考强度和模型，权限模式要在电脑上改")
	}
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	if model == "" && effort == "" {
		return nil
	}
	var pending sessions.Record
	if n.state != nil {
		if err := n.state.Loaded(ctx); err != nil {
			return err
		}
		pending, _ = n.state.Get(id)
	}
	wantedEffort := desktopCatalog.PendingEffort(src.home, model, effort, pending.DesktopPendingEffort)
	// A partial change also resolves the rest of the original setup before acknowledging it. Otherwise the first
	// message could replay older settings or reconcile its effort against a model the change never read back.
	if err := n.setCodexDesktopSettings(ctx, id, src,
		cmp.Or(model, pending.DesktopPendingModel), wantedEffort); err != nil {
		return err
	}
	if n.state != nil && (pending.DesktopPendingModel != "" || pending.DesktopPendingEffort != "") {
		n.state.Update(id, func(cur *sessions.Record) bool {
			if cur.DesktopPendingModel != pending.DesktopPendingModel || cur.DesktopPendingEffort != pending.DesktopPendingEffort {
				return false
			}
			cur.DesktopPendingModel, cur.DesktopPendingEffort = "", ""
			return true
		})
	}
	return nil
}

// setCodexDesktopSettings sets the model and/or effort of the next turn of a chat of the Codex App, in the App window
// that owns it (the App is asked to open it first, as for a message). It is set once the window reads it back; the
// running turn, if any, goes on with its own.
func (n *Node) setCodexDesktopSettings(ctx context.Context, id string, src codexSource, model, effort string) error {
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	if model == "" && effort == "" {
		return nil
	}
	if !codexDesktopAvailable(src.home) {
		return codexDesktopUnavailable(ctx)
	}
	if model != "" && !proto.ValidModelID(model) {
		return fmt.Errorf("invalid model %q", model)
	}
	m := n.metaOf(id)
	observed := desktop.ObservedSettings{Model: m.model, Effort: m.effort, ModelAt: m.modelAt, EffortAt: m.effortAt}
	change, err := desktopCatalog.PlanSettings(ctx, src.home, src.thread, model, effort, observed, n.codexAppPickOf(id))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, codexDesktopTimeout)
	defer cancel()
	c, err := dialCodexDesktop(ctx, src.home)
	if err != nil {
		return codexDesktopUnavailable(ctx)
	}
	defer c.Close()
	owner, err := loadedCodexDesktopOwner(ctx, c, src.thread)
	if err != nil {
		return err
	}
	if err := external.UpdateDesktopSettings(c, src.thread, owner.HandledByClient, model, change.Effort, codexDeliveryErrors()); err != nil {
		return err
	}
	n.setCodexAppPick(id, model, model != "", change.Effort, change.SetEffort)
	n.notifyCodex()
	return nil
}
