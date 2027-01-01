package devices

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/deployment"
	"github.com/shannon0321/jarvis/server/internal/devicewire"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// announcedReloadGrace bounds how long a resident that announced its exec is shown as before and waited for: its
// terminal Agents keep working through the exec (node reload.HostWork), so a slow reconnect must not show them gone.
const announcedReloadGrace = 30 * time.Second

func (m *Machine) reloadGrace() time.Duration { return max(m.reconnectGrace, announcedReloadGrace) }

func restartingError(err error) bool {
	var coded *rpc.Error
	return errors.As(err, &coded) && coded.Code == nodeproto.CodeRestarting
}

func handshakeInterrupted(err error) bool {
	return restartingError(err) || errors.Is(err, rpc.ErrClosed) || errors.Is(err, io.EOF)
}

// residentRestartBarrier is an optional state.load flag, so older managers still answer a harmless read.
// New managers stop outgoing calls and acknowledge only after all pre-suspension replies were received.
func (m *Machine) residentRestartBarrier(ctx context.Context, peer *rpc.Peer, prepare bool) (any, error) {
	m.mu.Lock()
	if m.peer != peer {
		m.mu.Unlock()
		return nil, rpc.ErrClosed
	}
	if !prepare {
		peer.ResumeCalls()
		m.reloadUntil = time.Time{}
		m.mu.Unlock()
		return map[string]bool{"restart_ready": false}, nil
	}
	m.reloadUntil = time.Now().Add(m.reloadGrace())
	peer.SuspendCalls()
	m.mu.Unlock()
	err := peer.WaitPending(ctx)
	if err == nil {
		err = m.waitNodeState(ctx, true)
	}
	if err != nil {
		m.mu.Lock()
		if m.peer == peer {
			m.reloadUntil = time.Time{}
			peer.ResumeCalls()
		}
		m.mu.Unlock()
		return nil, err
	}
	return map[string]bool{"restart_ready": true}, nil
}

func (m *Machine) expectedReload() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return time.Now().Before(m.reloadUntil) || m.warmLocked(time.Now())
}

// reloadRetryBudget bounds how long call retries not-started refusals, reloadRetryEvery how often it tries. Vars so
// tests change them.
var reloadRetryBudget, reloadRetryEvery = 20 * time.Second, 100 * time.Millisecond

func taskExecutionCall(method string, params any) bool {
	if method == "assistant.directory" {
		return true
	}
	if method != "assistant.send" {
		return false
	}
	raw, _ := json.Marshal(params)
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && string(fields["task_execution"]) == "true"
}

// call retries only an explicit not-started refusal or a close before writing. An ambiguous dropped write is never
// replayed. The retry budget bounds waiting, not the operation's original execution deadline after the node is ready.
// When the budget or the caller's wait runs out between tries, the last try had not started: that is said
// (rpc.NotSent), so a caller can tell it from a request that may have reached the node. Each call leaves a line in the
// log when it fails (calllog.go).
func (m *Machine) call(ctx context.Context, method string, params any, out any) (err error) {
	start, tries := time.Now(), 0
	defer func() { m.logCall(method, err, time.Since(start), tries) }()
	var deadline time.Time
	for {
		tries++
		err := m.callOnce(ctx, method, params, out)
		m.mu.Lock()
		updateHandoff := m.updateHandoff
		m.mu.Unlock()
		// A history read has no delivery disposition. Keep it within the
		// bounded reconnect wait even when the resident announced its exec.
		if method != "session.items" && restartingError(err) && (updateHandoff || m.expectedReload()) {
			return err // the resident explicitly fenced admission during a planned handoff
		}
		if devicewire.TaskExecutionWaitEnabled(ctx) && taskExecutionCall(method, params) && restartingError(err) {
			return err // the scheduler's longer compatibility bound owns this pre-delivery wait
		}
		notSent := errors.Is(err, errOffline) || errors.Is(err, rpc.ErrSuspended) || errors.Is(err, rpc.ErrClosed) && !errors.Is(err, rpc.ErrDropped)
		if !restartingError(err) && !(notSent && m.expectedReload()) {
			return err
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(reloadRetryBudget)
		}
		if time.Until(deadline) <= 0 {
			return rpc.NotSent(context.DeadlineExceeded)
		}
		select {
		case <-ctx.Done():
			return rpc.NotSent(ctx.Err())
		case <-time.After(min(reloadRetryEvery, time.Until(deadline))):
		}
	}
}

// beginDispatch bridges the gap between receiving a frame and handing it
// to the Manager. Passive waits and replaceable lists do not hold a reload.
func (d *Devices) beginDispatch(method, event string) func() {
	if method != "mcp.call" && event != "state.put" && event != proto.EventModeRestart && event != proto.EventModeSet {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping.Load() {
		return nil
	}
	d.dispatching++
	return d.finishDispatch
}

func (d *Devices) finishDispatch() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dispatching--
	if d.dispatching == 0 && d.dispatched != nil {
		close(d.dispatched)
		d.dispatched = nil
	}
}

// stopDispatch joins frames received even after the last idle probe. A full
// writer also needs cancellation from Run, so it shares the state drain deadline.
func (d *Devices) stopDispatch(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.dispatching != 0 && ctx.Err() == nil {
		done := make(chan struct{})
		d.dispatched = done
		d.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		d.mu.Lock()
	}
	d.stopping.Store(true)
}

// ReloadBlocker covers remote temporary nodes too. Their transport is owned
// by this Manager, so closing it can end their in-process adapters.
func (d *Devices) ReloadBlocker() string {
	d.mu.Lock()
	pending := d.dispatching
	d.mu.Unlock()
	if pending > 0 {
		return "a node request or state change is being handled"
	}
	for _, m := range d.machinesNow() {
		m.mu.Lock()
		temporary := m.online && !slices.Contains(m.info.Capabilities, nodeproto.NodeResume)
		listed := m.sessionsListed
		busy := temporary && slices.ContainsFunc(m.sessions, deployment.SessionAtWork)
		m.mu.Unlock()
		if temporary && (!listed || busy) {
			return "a temporary node has active or unobserved work: " + m.cfg.ID
		}
	}
	return ""
}
