package node

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) cancelAssistantInput(id string) {
	n.cancelExternalStartups(id)
	n.cancelAssistantRecovery(id)
	n.state.Stopped(id, proto.StopUser)
}

// Legacy headless assistants may need to be restarted from their transcript.
func (n *Node) assistantInterrupt(id string) error {
	n.cancelAssistantInput(id)
	defer n.typing.lock(id)()
	n.cancelAssistantRecovery(id)
	if n.runtimeAssistant(id) {
		return n.assistantInterruptRuntime(context.Background(), id)
	}
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	if p != nil && p.agent == "codex" && p.alive() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := p.cx.interrupt(ctx); err == nil {
			return nil
		}
	}
	n.stopAssistantProcess(id)
	n.rememberTasks(id, nil) // stopped on purpose, background tasks included
	return nil
}

// stopAssistant cancels recovery before replacing a process. Explicit user stops additionally hold the session send
// lock (assistantInterrupt and session.close); internal callers may already hold settings locks and must not take it.
func (n *Node) stopAssistant(id string) {
	n.cancelAssistantRecovery(id)
	n.stopAssistantProcess(id)
}

func (n *Node) stopAssistantProcess(id string) {
	if p := n.takeAssistant(id); p != nil {
		p.stop()
	}
}

// takeAssistant removes id's process from this Node's and returns it (nil for none).
func (n *Node) takeAssistant(id string) *assistantProc {
	n.mu.Lock()
	defer n.mu.Unlock()
	p := n.procs[id]
	delete(n.procs, id)
	return p
}

// stopAtConnectionEnd ends the conversations of a node without a resident keeper, whose
// process exits once its connection has (`node --stdio`), and returns when they have exited (stopAndWait). Each
// process leads its own group, so nothing else takes them down with the node: a node the manager killed left them
// running beside the processes the next node started for the same conversations, the old ones refused the
// assistant's tools by that node (mcpSession) and their background tasks reported lost while still running (#4259).
// What they were running is still remembered (rememberTasks), so the next node tells each conversation.
func (n *Node) stopAtConnectionEnd(ids []string) {
	var procs []*assistantProc
	for _, id := range ids {
		n.cancelAssistantRecovery(id)
		if p := n.takeAssistant(id); p != nil {
			procs = append(procs, p)
		}
	}
	if left := stopAndWait(procs); left > 0 {
		n.logger.Printf("assistant: %d conversations still running after SIGKILL as the connection ended", left)
	}
}

// reaperStopWait bounds how long Serve waits for reapAssistants to stop the conversations as the connection ends:
// stopAndWait's own bounds, and a margin.
func reaperStopWait() time.Duration { return keeperStopGrace + keeperKillWait + time.Second }

func (p *assistantProc) child() assistantrt.Child {
	child := assistantrt.Child{Input: p.stdin, Exited: p.exited}
	if p.cmd != nil && p.cmd.Process != nil {
		child.PID = p.cmd.Process.Pid
	}
	return child
}

func (p *assistantProc) stop() {
	assistantrt.NewShutdown(osproc.StopGroup).Request(p.child())
}

// releaseDue checks the foreground under p.mu. Codex background terminals
// can finish between turns, so the sweep refreshes them separately.
func (p *assistantProc) releaseDue(now time.Time) bool {
	return !p.busy && !p.compacting && !p.manual && assistantrt.ReleaseDue(now.Sub(p.lastActive), p.idleReleaseMinutes) && !p.queue.HoldsInput(now)
}

func (p *assistantProc) reapable(now time.Time) bool {
	return p.releaseDue(now) && p.inventory.ConfirmedEmpty()
}

// reapAssistants ends processes idle for a while; their conversations resume on the next message. When ctx ends (the
// connection did) a resident node hands its conversations over; any other node stops them and returns once they have
// exited (stopAtConnectionEnd).
func (n *Node) reapAssistants(ctx context.Context) {
	assistantrt.ReapWhileConnected(ctx, func() { n.sweepAssistants(ctx) })
	if n.keeper != nil {
		n.handOverAssistants()
		return
	}
	n.mu.Lock()
	n.ended = true
	ids := make([]string, 0, len(n.procs))
	for id := range n.procs {
		ids = append(ids, id)
	}
	n.mu.Unlock()
	n.stopAtConnectionEnd(ids)
}

// errConnectionEnded answers a start that outlived its connection: the next one starts the conversation itself.
var errConnectionEnded = errors.New("the connection ended while the conversation was starting")

// keepAssistant makes p its conversation's process, unless the connection ended while p was starting. The Node that
// serves the next one has taken the others over by then and would never hear of p: it would start a second process on
// the same conversation. The caller stops p then.
func (n *Node) keepAssistant(p *assistantProc) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ended {
		return false
	}
	n.procs[p.id] = p
	return true
}

// sweepAssistants releases idle processes and expires unfinished explicit compactions.
func (n *Node) sweepAssistants(ctx context.Context) {
	n.mu.Lock()
	var idle []*assistantProc
	var timedOut []string
	for id, p := range n.procs {
		p.mu.Lock()
		if p.manual && time.Since(p.lastActive) > assistantCompactTimeout {
			p.manual, p.compacting = false, false
			timedOut = append(timedOut, id)
		}
		if n.recoveries[id] == nil && p.releaseDue(time.Now()) {
			idle = append(idle, p)
		}
		p.mu.Unlock()
	}
	n.mu.Unlock()
	for _, id := range timedOut {
		n.compactionEnded(id, "压缩超过 10 分钟没有结果")
	}
	n.sweepCompactions()
	for _, p := range idle {
		if ctx.Err() != nil {
			return
		}
		if p.cx != nil {
			p.cx.syncTasks(ctx)
		} else {
			p.syncClaudeTasks(ctx)
		}
		if ctx.Err() == nil {
			n.releaseIdleAssistant(p)
		}
	}
}

// A send, restart or recovery can have taken ownership during the inventory read.
func (n *Node) releaseIdleAssistant(p *assistantProc) {
	unlock, ok := n.typing.tryLock(p.id)
	if !ok {
		return
	}
	defer unlock()
	n.mu.Lock()
	p.mu.Lock()
	release := n.procs[p.id] == p && n.recoveries[p.id] == nil && p.reapable(time.Now())
	if release {
		delete(n.procs, p.id)
	}
	p.mu.Unlock()
	n.mu.Unlock()
	if release {
		p.stop()
	}
}
