package node

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Shared-server observers never auto-answer, including errors, declines, timeouts and unsupported requests.
func (c *codexRemote) request(m codexMessage) {
	r, key, ok := external.DecodeObservedRequest(m.ID, m.Params)
	if !ok {
		return
	}
	c.mu.Lock()
	t, ok := c.threads[r.ThreadID]
	if !c.ready || !ok || !t.joined || c.finished[key] || c.asks[key] != nil {
		c.mu.Unlock()
		return
	}
	paths := append([]string(nil), t.Files[r.ItemID]...)
	c.mu.Unlock()
	c.n.mu.Lock()
	machineID := c.n.machineID
	c.n.mu.Unlock()
	ix := external.RequestInteraction(machineID, c.spec.ID, c.generation, m.ID, r, t.publicID, t.cwd, "", time.Now())
	if c.n.sessionBlocked(ix.SessionID, ix.Cwd) {
		return // a blocked Agent folder (agentdirs.go): no card; an observer never answers, Codex's own client decides
	}
	r.Command = unwrapShell(r.Command)
	var mode string
	if m.Method == "item/tool/requestUserInput" {
		meta := c.n.metaOf(ix.SessionID)
		mode = codex.PermissionMode(meta.mode, meta.sandbox)
	}
	response := external.ObservedCard(m.Method, r, &ix, paths, mode)
	if response == nil {
		return
	}
	ctx, cancel := context.WithCancel(c.ctx)
	ask := &remoteAsk{cancel: cancel, thread: r.ThreadID, interaction: ix.ID}
	c.mu.Lock()
	if !c.ready || c.finished[key] || c.asks[key] != nil {
		c.mu.Unlock()
		cancel()
		return
	}
	c.asks[key] = ask
	c.mu.Unlock()
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		ix.SessionTitle, _ = t.title.Resolve("")
		res, ok, err := c.n.ask(ctx, ix)
		c.mu.Lock()
		current := c.asks[key] == ask
		if current {
			delete(c.asks, key)
		}
		joined := c.threads[r.ThreadID].joined
		ready := c.ready && joined
		c.mu.Unlock()
		if !current || !ready || ctx.Err() != nil || err != nil || !ok || res.Dismiss {
			return
		}
		owner, _, err := c.n.codexOwner(t.publicID)
		if err != nil || owner != c {
			return
		}
		result, valid := response(res)
		if !valid {
			return
		}
		c.mu.Lock()
		c.finished[key] = true
		c.mu.Unlock()
		c.wire.Reply(m.ID, result)
		// A refusal with the user's words: Codex's decline carries none, so they go into the turn after it (as the
		// assistant's tellModel does).
		if ix.Kind == proto.IxPermission && res.Allow != nil && !*res.Allow && strings.TrimSpace(res.Message) != "" {
			go func() {
				sctx, scancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer scancel()
				if err := c.n.sendCodex(sctx, t.publicID, prompts.RenderRefused(strings.TrimSpace(res.Message)), nil); err != nil {
					c.n.logf("codex %s: pass the refusal on: %v", t.publicID, err)
				}
			}()
		}
	}()
}
