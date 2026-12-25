package node

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// ResidentReload drains work while Attach is still serving. Only the final exec closes existing connections;
// idle conversations that need the SIGKILL fallback are reaped before that transport gap begins.
type ResidentReload struct {
	reload.Connections
	admission reload.Admission
	runtime   *RuntimeHost
}

func NewResidentReload(runtime *RuntimeHost) *ResidentReload {
	return &ResidentReload{runtime: runtime}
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

func (r *ResidentReload) peer(p *rpc.Peer, disconnect func()) {
	if r != nil {
		r.SetPeer(p, disconnect)
	}
}

func (n *Node) SetResidentReload(r *ResidentReload) { n.reload = r }

func (r *ResidentReload) Resume() { r.admission.Resume() }

func (r *ResidentReload) Prepare(ctx context.Context, useHandoffGrace, deferred bool) error {
	if deferred {
		if !r.admission.TryPause(r.liveWork, r.runtime.companionBlocker) {
			return reload.ErrDeferred
		}
	} else if err := r.admission.Prepare(ctx, useHandoffGrace, r.liveWork, r.runtime.companionBlocker); err != nil {
		return err
	}
	if stopAndWait(liveAssistants.Snapshot()) != 0 {
		r.Resume()
		return reload.ErrDeferred
	}
	return ctx.Err()
}

// liveWork is the host's own work a reload waits for; built-in companions are Prepare's blocker. A session moving
// between runner generations is too: the move is a pair of calls the host makes (runnergen), over in milliseconds.
func (r *ResidentReload) liveWork() bool {
	if r.runtime == nil {
		return AssistantsBusy()
	}
	n := r.runtime.current()
	return AssistantsBusy() || r.runtime.coordinator().Moves.Busy() ||
		n != nil && reload.HostWork(n.switches().underway(), n.starts.listed(nil))
}
