package assistant

import (
	"context"
	"fmt"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Idle checks for a safe reload. Only the watcher can commit a fresh result.
// A request admitted during the check invalidates it, even if its reply already went out.
type Idle func(ctx context.Context) (commit func() bool, why string)

func (b *BusHub) answered() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answering--
	if b.answering == 0 && b.drained != nil {
		close(b.drained)
		b.drained = nil
	}
}

// drainReplies waits for the quiet interval between reconnects. Polling can miss every
// such interval if the peer reconnects at the same cadence as the watcher.
func (b *BusHub) drainReplies(ctx context.Context) (uint64, string) {
	b.mu.Lock()
	for b.answering != 0 {
		if b.drained == nil {
			b.drained = make(chan struct{})
		}
		drained, n := b.drained, b.answering
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, fmt.Sprintf("answering %d request(s) of the hub's (an app's call, an extension's)", n)
		case <-drained:
		}
		b.mu.Lock()
	}
	admitted := b.admitted
	b.mu.Unlock()
	return admitted, ""
}

// ResumeAdmission releases a handover reservation when its owner disconnects.
func (b *BusHub) ResumeAdmission(s *Service) {
	b.mu.Lock()
	b.reloading = false
	s.taskStarting.Reopen()
	b.resumeWork(s)
	b.mu.Unlock()
}

// resumeWork is called under b.mu. The watcher and a committed handover
// can overlap, and neither can reopen the other's reservation.
func (b *BusHub) resumeWork(s *Service) {
	if s.taskStarting.Paused() {
		return
	}
	s.kickAdmissionQueue()
	s.rooms.ResumeSync()
}

// PauseTools fences new tool calls while the service watcher drains a verified
// replacement. Interaction answers and requests needed by admitted calls continue.
func (b *BusHub) PauseTools(s *Service) func() {
	b.mu.Lock()
	s.taskStarting.Prepare()
	s.rooms.DrainSync()
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		s.taskStarting.Release()
		b.resumeWork(s)
		b.mu.Unlock()
	}
}

// extServing is what idle needs of the extensions (extmgr.Manager): the requests relayed to them being served.
type extServing interface{ Serving() int64 }

// Idle observes outstanding replies, events, extension streams and manager-owned work.
// Only the preparation owner changes passive waits, so a late probe cannot rearm a drain.
// A computer's pending card or question is taken up again after restart.
func (b *BusHub) Idle(ctx context.Context, s *Service, ext extServing, resident func(string) bool) (func() bool, string) {
	// Wait before taking the admission snapshot. A reconnect may itself
	// deliver requests while the node supplies its first real list.
	if fleet, ok := b.opts.Devices.(interface{ AwaitTemporaryInventory(context.Context) error }); ok {
		if err := fleet.AwaitTemporaryInventory(ctx); err != nil {
			return nil, "waiting for temporary node inventory"
		}
	}
	admitted, why := b.drainReplies(ctx)
	if why != "" {
		return nil, why
	}
	b.mu.Lock()
	n := b.nodeAnswering
	b.mu.Unlock()
	if n > 0 {
		return nil, fmt.Sprintf("answering %d request(s) of the computers' (an agent's tool call)", n)
	}
	if n := b.pending.Load(); n > 0 {
		return nil, fmt.Sprintf("%d event(s) of the hub's not handled yet", n)
	}
	if ext != nil {
		if n := ext.Serving(); n > 0 {
			return nil, fmt.Sprintf("%d request(s) or stream(s) of the extensions' open (a voice call, a live view)", n)
		}
	}
	if ok, why := s.idle(ctx, resident); !ok {
		return nil, why
	}
	return func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.reloading || b.nodeAnswering != 0 || b.admitted != admitted || !s.taskStarting.Seal() {
			return false
		}
		b.reloading = true
		return true
	}, ""
}

// waitsOnPerson: a computer's request that waits on a person (a hook's card, an elicitation), however long: it is
// taken up again after a restart, so idle does not wait for it.
func waitsOnPerson(method string) bool {
	return method == "interaction.create" || method == "computer.elicit"
}

// idle guards manager-owned work and turns that a temporary stdio node would lose at disconnect.
func (s *Service) idle(ctx context.Context, resident func(string) bool) (bool, string) {
	if s.taskStarting.Load() > 0 {
		return false, "a task's agent is starting"
	}
	if s.sched.Sending() {
		return false, "a scheduled task's message is going out"
	}
	if s.consumers.Delivering() {
		return false, "an inbox message is going to the main conversation"
	}
	s.chans.mu.Lock()
	answering := len(s.chans.answering)
	s.chans.mu.Unlock()
	if answering > 0 {
		return false, "a channel's answer is going out"
	}
	s.work.mu.Lock()
	triaging := len(s.work.triaging)
	s.work.mu.Unlock()
	if triaging > 0 {
		return false, "an agent's finished turn is being looked at"
	}
	machine := s.settings(ctx).MachineID
	if machine == "" || resident(machine) {
		return true, "" // a resident node owns its conversations across Manager restarts
	}
	all, err := s.sessions(ctx, machine)
	if err != nil {
		return false, "its conversations' machine does not answer: " + err.Error()
	}
	for _, c := range all {
		compacting := c.Compaction != nil && c.Compaction.State == proto.CompactionRunning
		if c.Assistant && (working(c) || compacting) {
			return false, "its conversation " + c.SessionID + " is on a turn"
		}
		if c.SourceKind == proto.SourceRuntime && c.StartedByPersona &&
			(working(c) || compacting || c.Status == proto.StatusBlocked || len(c.Background) != 0 ||
				slices.ContainsFunc(c.Subagents, func(child proto.Subagent) bool { return child.Running })) {
			return false, "its managed Agent " + c.SessionID + " is still active"
		}
	}
	return true, ""
}
