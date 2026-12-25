// Package reload coordinates RPC admission during a resident executable handoff.
package reload

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const DrainLimit = 120 * time.Second

var ErrDeferred = errors.New("resident reload deferred")

type Admission struct {
	mu             sync.Mutex
	active         int
	serial         uint64
	paused         bool
	headlessPaused bool
	grace          time.Duration
	graceSet       bool
	idle           chan struct{}
}

func (r *Admission) Enter() (func(), error) {
	if r == nil {
		return func() {}, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paused {
		return nil, &rpc.Error{Code: nodeproto.CodeRestarting, Message: nodeproto.CodeRestarting}
	}
	if r.active == 0 {
		r.idle = make(chan struct{})
	}
	r.active++
	r.serial++
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.active--
		if r.active == 0 {
			close(r.idle)
		}
	}, nil
}

func (r *Admission) EnterHeadless() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paused || r.headlessPaused {
		return &rpc.Error{Code: nodeproto.CodeRestarting, Message: nodeproto.CodeRestarting}
	}
	return nil
}

// SetHeadlessPaused controls only new external assistant turns. Other RPCs and recovery of an admitted turn continue.
func (r *Admission) SetHeadlessPaused(paused bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.headlessPaused = paused
	r.mu.Unlock()
}

// SetGrace sets the next Prepare's admission grace. Zero keeps admission open for the whole drain.
func (r *Admission) SetGrace(grace time.Duration) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.grace, r.graceSet = grace, true
	r.mu.Unlock()
}

func (r *Admission) Resume() {
	r.mu.Lock()
	r.paused = false
	r.headlessPaused = false
	r.mu.Unlock()
}

// Prepare waits for natural idle before pausing RPC admission. An RPC update can drain new external assistant
// turns after its grace, while current turns can still use other RPCs, including interaction answers.
func (r *Admission) Prepare(ctx context.Context, useHandoffGrace bool, busy func() bool, blocker func() string) error {
	r.mu.Lock()
	grace, graceSet := r.grace, r.graceSet
	r.mu.Unlock()
	if !graceSet {
		grace = time.Duration(proto.DefaultNodeUpdateHandoffGraceSeconds) * time.Second
	}
	var handoffDeadline time.Time
	if useHandoffGrace && grace > 0 {
		handoffDeadline = time.Now().Add(grace)
	}
	deadline := time.Now().Add(DrainLimit)
	for {
		if err := ctx.Err(); err != nil {
			r.Resume()
			return err
		}
		expired := !handoffDeadline.IsZero() && !time.Now().Before(handoffDeadline)
		r.mu.Lock()
		var idle <-chan struct{}
		if r.active > 0 {
			idle = r.idle
		}
		if expired {
			r.headlessPaused = true
		}
		limitReached := !time.Now().Before(deadline)
		r.mu.Unlock()
		ready, assistantBusy, blocking := r.tryPause(busy, blocker)
		if ready {
			break
		}
		if limitReached {
			r.Resume()
			return fmt.Errorf("%w: rpc_active=%t assistant_active=%t companion_session=%s", ErrDeferred, idle != nil, assistantBusy, blocking)
		}
		delay := min(200*time.Millisecond, time.Until(deadline))
		if !expired && !handoffDeadline.IsZero() {
			delay = min(delay, time.Until(handoffDeadline))
		}
		timer := time.NewTimer(delay)
		select {
		case <-idle:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			r.Resume()
			return ctx.Err()
		}
		timer.Stop()
	}
	return nil
}

// TryPause samples runtime activity without the admission lock. The serial
// fences RPCs that entered and finished while the runtime was sampled.
func (r *Admission) TryPause(busy func() bool, blocker func() string) bool {
	ready, _, _ := r.tryPause(busy, blocker)
	return ready
}

func (r *Admission) tryPause(busy func() bool, blocker func() string) (bool, bool, string) {
	r.mu.Lock()
	serial := r.serial
	r.mu.Unlock()
	assistantBusy, blocking := busy(), blocker()
	return r.commitPause(serial, !assistantBusy && blocking == ""), assistantBusy, blocking
}

func (r *Admission) commitPause(serial uint64, idle bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != 0 || r.serial != serial || !idle {
		return false
	}
	r.paused = true
	return true
}

// HostWork: the resident's exec would cut work the host process itself owns (nodeproto.NodeUpdateIdle): a busy
// headless conversation or built-in companion (hostBusy), a launch still starting, or a launcher switch under way
// (its rows are listed as Starting). Work the host does not own is left out: a terminal Agent runs under its
// terminal engine, its hooks resume on the next host (nodeclient.DialResumable), its MCP calls are re-asked by call
// id (mcpserver), and the manager keeps its sessions listed while an announced reload reconnects (devices reloadUntil).
func HostWork(hostBusy bool, starting ...[]proto.Session) bool {
	if hostBusy {
		return true
	}
	// A host-visible agent is filtered out of startLog.listed's rows, but its start is still active until readiness
	// and the first prompt finish. Check those records separately so an update cannot cut that launch off (#7362).
	for _, list := range starting {
		if slices.ContainsFunc(list, func(s proto.Session) bool { return s.Starting }) {
			return true
		}
	}
	return false
}
