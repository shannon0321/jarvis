package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// writeInput registers the write before the subprocess can report its lifecycle.
func (p *assistantProc) writeInput(input assistantrt.Input) error {
	return p.queue.Write(input, identity.NewUUID(), time.Now(), p.write)
}

func (p *assistantProc) commandLifecycle(id, state string) bool {
	if id == "" {
		return false
	}
	p.mu.Lock()
	changed, applied := p.queue.Observe(id, state)
	if state == "started" && !p.busy {
		p.busy, p.lastActive, changed = true, time.Now(), true
	}
	p.mu.Unlock()
	if applied != nil {
		applied(false)
	}
	return changed
}

type assistantQueueTransport struct {
	node    *Node
	process *assistantProc
}

func (t assistantQueueTransport) ControlAnswer(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	return t.process.controlAnswer(ctx, request)
}

func (t assistantQueueTransport) ReplayInput(input assistantrt.Input) error {
	p := t.process
	p.mu.Lock()
	p.busy, p.lastActive = true, time.Now()
	p.mu.Unlock()
	return p.writeInput(input)
}

func (t assistantQueueTransport) QueueChanged() { t.node.notifySessions() }

// assistantQueueProc is the claude running conversation id, or a refusal saying why its queue can't be changed.
func (n *Node) assistantQueueProc(id string) (*assistantProc, error) {
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	if p == nil || !p.alive() {
		return nil, refusal("nothing_queued", "nothing is queued for the conversation any more", nil)
	}
	if p.agent != "claude" {
		return nil, refusal("queue_unsupported", "this conversation's agent takes messages as they come: nothing waits", nil)
	}
	return p, nil
}

func (n *Node) assistantEditQueue(ctx context.Context, id string, keep []int) (proto.QueueEdit, error) {
	defer n.typing.lock(id)()
	// Cancel and replay own the process even in the gap between the last cancel and first replay.
	defer n.assistantLife.lock(id)()
	p, err := n.assistantQueueProc(id)
	if err != nil {
		return proto.QueueEdit{}, err
	}
	return p.queue.Edit(ctx, keep, assistantQueueTransport{node: n, process: p})
}

func (n *Node) assistantSendNow(ctx context.Context, id string) error {
	defer n.typing.lock(id)()
	p, err := n.assistantQueueProc(id)
	if err != nil {
		return err
	}
	return p.queue.SendNow(ctx, assistantQueueTransport{node: n, process: p})
}

// workingLocked: stopping the process now would lose something it runs or holds (p.mu held): a turn, a background
// task, a compaction (an idle one, or the user's, which sets no busy flag, assistant_compact.go), or a message Claude
// Code queued and has not started, or was written and Claude Code has said nothing of yet (its lifecycle lines may
// still wait in the pipe behind a turn's result, or Claude Code may not have read it). A turn's result clears busy
// before the queued message's turn starts (assistant_queue.go), and a new process would never get that message; once
// Claude Code says it started, the turn is busy (commandLifecycle), as is a turn Claude Code starts on its own from its
// init (readAssistant).
func (p *assistantProc) workingLocked() bool {
	return p.busy || p.inventory.HasTasks() || p.compacting || p.manual || p.queue.HoldsInput(time.Now())
}
