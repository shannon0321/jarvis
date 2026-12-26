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

func (r *ResidentReload) peer(p *rpc.Peer, disconnect, drain func()) {
	if r != nil {
		r.SetPeer(p, disconnect, drain)
	}
}

func (n *Node) SetResidentReload(r *ResidentReload) { n.reload = r }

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
