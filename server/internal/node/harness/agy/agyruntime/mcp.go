package agyruntime

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
)

// prepareSupervisorTools makes a managed session's tools current before its
// first input. The CLI lists a server's tools when it starts, so an idle
// session whose binding now grants another catalog gets a new server.
func (r *Runtime) prepareSupervisorTools(ctx context.Context, req assistantwire.PrepareToolsRequest) (assistantwire.PrepareToolsResult, error) {
	var out assistantwire.PrepareToolsResult
	s, err := r.lookup(ctx, req.SessionID)
	if err != nil {
		return out, err
	}
	done, err := r.Admit(s.SessionID, harness.ToolOwnershipEpoch(ctx))
	if err != nil {
		return out, err
	}
	defer done()
	release, err := r.reserveSetup(ctx, s.SessionID, nil)
	if err != nil {
		return out, err
	}
	defer release()
	r.mu.Lock()
	busy := running(s) || r.pending[s.SessionID] != nil || hasRuntimeWork(s)
	n := r.natives[s.SessionID]
	r.mu.Unlock()
	policy := freshServer
	switch {
	case busy:
		policy = anyServer
	case n != nil && n.alive():
		// A restart costs the conversation agy's restart notice.
		if tools, ok := r.personaTools(ctx, s); ok && toolsKey(tools) == n.tools {
			policy = anyServer
		}
	}
	n, err = r.attachReserved(ctx, s, r.profileFor(s), policy)
	if err != nil {
		return out, err
	}
	// The catalog can be unchanged even though the Node rotated its ticket.
	// Rebind the gateway before acknowledging either a warm or a new server.
	if err := r.bindReserved(ctx, n.id); err != nil {
		return out, err
	}
	if n.conversation != "" {
		r.mu.Lock()
		changed := false
		if cur, ok := r.sessions[s.SessionID]; ok && cur.setConversation(n.conversation) {
			if err := r.persistLocked(cur); err != nil {
				r.cfg.Logf("agy: save prepared conversation: %v", err)
				r.sessions[cur.SessionID] = cur
			}
			changed = true
		}
		r.mu.Unlock()
		if changed {
			r.publish()
		}
	}
	return assistantwire.PrepareToolsResult{Reachable: "mcp", Model: s.Model, Effort: s.Effort}, nil
}

func (r *Runtime) refreshBinding(ctx context.Context, n *native) error {
	release, err := r.reserveSetup(ctx, n.id, n)
	if err != nil {
		return err
	}
	defer release()
	return r.bindReserved(ctx, n.id)
}

func (r *Runtime) bindReserved(ctx context.Context, id string) error {
	if r.cfg.RefreshBinding == nil {
		return nil
	}
	ticket, err := r.sessionTicket(ctx, id)
	if err != nil {
		return err
	}
	return r.cfg.RefreshBinding(ctx, id, ticket)
}
