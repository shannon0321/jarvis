package node

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/mcpledger"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// ResidentReload drains work while Attach is still serving. Only the final exec closes existing connections;
// idle conversations that need the SIGKILL fallback are reaped before that transport gap begins.
type ResidentReload struct {
	reload.Connections
	admission reload.Admission
	tools     mcpledger.Drain
	runtime   *RuntimeHost
}

func NewResidentReload(runtime *RuntimeHost) *ResidentReload {
	return &ResidentReload{runtime: runtime, tools: mcpledger.NewDrain()}
}

func (n *Node) managerHost() mcpledger.Host {
	n.mu.Lock()
	defer n.mu.Unlock()
	return mcpledger.Host{Root: n.dir, Machine: n.machineID, UID: n.uid, Version: n.Version, Connection: n.managerConnection}
}

func (n *Node) managerConfigured() bool {
	return n.resumeWindow == 0 || n.managerHost().Machine != ""
}

// An unexpected peer cannot receive a grant. Check the authenticated Hub on
// demand until its exclusion ends. No background polling or retained intent.
func (n *Node) excludedFromCut(ctx context.Context) bool {
	if !n.managerExcluded.Load() {
		return false
	}
	var answer struct {
		Admitted bool `json:"admitted"`
	}
	if n.peer.Call(ctx, nodeproto.MethodManagerAdmission, nil, &answer) != nil || !answer.Admitted {
		return true
	}
	n.managerExcluded.Store(false)
	return false
}

func (n *Node) residentProbe(window *update.ManagerWindow) map[string]any {
	h := n.managerHost()
	pong := map[string]any{"ok": true, "program": n.Program, "version": n.Version}
	if h.Machine != "" {
		pong["machine_id"] = h.Machine
	}
	if n.reload == nil || h.Connection == "" || h.UID == "" || h.Machine == "" {
		return pong
	}
	pong["machine_uid"], pong["resident_generation"], pong["manager_connection"] = h.UID, n.reload.tools.Generation, h.Connection
	var proof *mcpledger.Proof
	if window != nil {
		proof = n.reload.tools.Relay(h, *window)
	} else {
		proof = n.reload.tools.Observe(h)
	}
	if proof != nil {
		pong["manager_drain"], pong["settled"] = proof, proof.Settled
		if proof.Complete {
			pong["manager_drain_epoch"] = proof.Epoch
		}
	}
	return pong
}

// enterManagerTool holds host admission through the final reply. A deferred
// call is authenticated again on the original caller's same-attempt resume.
func (n *Node) enterManagerTool(ctx context.Context, in mcpledger.Intent) (*mcpledger.Call, func(), error) {
	if n.reload == nil {
		return nil, func() {}, nil
	}
	if !n.managerConfigured() {
		return nil, nil, &rpc.Error{Code: nodeproto.CodeRestarting, Message: i18n.T(i18n.Default, "rpc-errors.tool_not_started")}
	}
	if n.excludedFromCut(ctx) {
		return nil, nil, i18n.Err("rpc-errors.tool_not_started")
	}
	if n.reload.tools.Armed() {
		n.reload.tools.Observe(n.managerHost())
	}
	call, err := n.reload.tools.Enter(n.managerConnection, in, assistantwire.CompletesWork(compat.MCPCallToolName(in.Name)))
	if err != nil {
		if err == mcpledger.ErrHeld {
			return nil, nil, err
		}
		return nil, nil, i18n.Err("rpc-errors.tool_not_started")
	}
	release, err := n.reload.enter()
	if err != nil {
		call.State = mcpledger.Held
		call.Finish()
		return nil, nil, err
	}
	return call, func() { call.Finish(); release() }, nil
}

func (r *ResidentReload) enter() (func(), error) {
	if r == nil {
		return func() {}, nil
	}
	return r.admission.Enter()
}

func (r *ResidentReload) enterHeadless() error {
	if r == nil {
		return nil
	}
	return r.admission.EnterHeadless()
}

func (r *ResidentReload) SetHeadlessPaused(paused bool) {
	if r != nil {
		r.admission.SetHeadlessPaused(paused)
	}
}

func (r *ResidentReload) SetGrace(grace time.Duration) {
	if r != nil {
		r.admission.SetGrace(grace)
	}
}

func (r *ResidentReload) peer(p *rpc.Peer, disconnect, drain func()) {
	if r != nil {
		r.SetPeer(p, disconnect, drain)
	}
}

func (n *Node) SetResidentReload(r *ResidentReload) {
	n.reload = r
	n.managerConnection = r.tools.Attach()
}

func (r *ResidentReload) Resume() { r.admission.Resume() }

// Leaving says whether this host is about to be replaced, by a build found fit to run or for a change of its service: it
// then starts no session's move between runners any more, for Prepare would wait for them all.
func (r *ResidentReload) Leaving(on bool) { r.runtime.leaving.Store(on) }

func (r *ResidentReload) Prepare(ctx context.Context, useHandoffGrace, deferred bool) error {
	if deferred {
		if !r.admission.TryPause(r.holder) {
			return reload.ErrDeferred
		}
	} else if err := r.admission.Prepare(ctx, useHandoffGrace, r.holder); err != nil {
		return err
	}
	if stopAndWait(liveAssistants.Snapshot()) != 0 {
		r.Resume()
		return reload.ErrDeferred
	}
	r.DrainPeers()
	return ctx.Err()
}

// holder names the host's own work that its exec would cut, the only thing a reload waits for; "" when there is none. An
// Agent at work in a runner or a terminal is none of it. A session on its way between two runners is, for the host makes
// that move; it starts no other once it is Leaving.
func (r *ResidentReload) holder() string {
	if r.tools.ActiveHandover() {
		if r.runtime != nil {
			if n := r.runtime.current(); n != nil {
				r.tools.Observe(n.managerHost())
			}
		}
		if r.tools.ActiveHandover() {
			return "a Manager handover drain"
		}
	}
	if AssistantsBusy() {
		return "a headless conversation"
	}
	if r.runtime == nil {
		return ""
	}
	if r.runtime.coordinator().Moves.Busy() {
		return "a session on its way to another runner"
	}
	if n := r.runtime.current(); n != nil && reload.HostWork(n.switches().underway(), n.starts.listed(nil)) {
		return "a start or a launcher switch"
	}
	if id := r.runtime.companionBlocker(); id != "" {
		return "session " + id + ", which runs in the host"
	}
	return ""
}
