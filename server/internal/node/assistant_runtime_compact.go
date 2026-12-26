package node

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type runtimeCompaction struct {
	*assistantrt.CompanionCompaction
	runtime *runtimeConn
}

func (n *Node) assistantCompactRuntime(ctx context.Context, id string, onlyRunning bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer n.typing.lock(id)()
	if err := ctx.Err(); err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, runtimeCallTimeout)
	defer cancel()
	host, label, _ := n.runtimes.belongs(id)
	if host == nil && !onlyRunning {
		var err error
		host, err = n.runtimeFor(callCtx, "session.send", id)
		if err != nil {
			return err
		}
		if err := callCtx.Err(); err != nil {
			return err
		}
		if host == nil {
			if label == "" {
				label, _, _ = strings.Cut(id, "-")
			}
			return errRuntimeAway(label)
		}
	}
	compaction, err := n.runtimes.beginCompaction(ctx, host, id, onlyRunning)
	if err != nil {
		return err
	}
	n.publishSessionsSoon()
	row, _ := host.row(id) // a runtime loads none of Claude Code's hooks: its compaction is said here
	n.observeCompaction(id, row.Agent, row.Cwd, "manual")
	params := map[string]any{"session_id": id, "text": "/compact", "assistant": true}
	var reply struct {
		Queued bool `json:"queued"`
	}
	if err := host.peer.Call(callCtx, "session.send", params, &reply); err != nil {
		n.finishRuntimeCompaction(id, compaction, err.Error())
		return err
	}
	n.contextCompacted(id)
	if reply.Queued {
		const message = "Compaction was queued, so its completion could not be tracked."
		n.finishRuntimeCompaction(id, compaction, message)
		return &rpc.Error{Code: "compaction_queued", Message: message}
	}
	go n.awaitRuntimeCompaction(id, compaction, i18n.From(ctx))
	return nil
}

func (b *runtimeRegistry) compacting(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.compactingLocked(id)
}

func (b *runtimeRegistry) compactionState(id string) *proto.Compaction {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if current := b.compactions[id]; current != nil {
		return current.State()
	}
	return nil
}

func (b *runtimeRegistry) compactingLocked(id string) bool {
	current := b.compactions[id]
	return current != nil && current.Running()
}

func runtimeCompactingRefusal(ctx context.Context) error {
	return refusal("compacting", i18n.T(i18n.From(ctx), "assistant-start.compacting"), nil)
}

func (b *runtimeRegistry) beginCompaction(ctx context.Context, host *runtimeConn, id string, onlyRunning bool) (*runtimeCompaction, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.compactingLocked(id) {
		return nil, runtimeCompactingRefusal(ctx)
	}
	var row proto.Session
	if host != nil {
		row, _ = host.row(id)
	}
	if row.Starting || row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked {
		return nil, refusal("busy", "Wait for the current turn to finish before compacting.", nil)
	}
	if onlyRunning {
		return nil, refusal("not_running", "The runtime cannot confirm this conversation is already running.", nil)
	}
	compaction := &runtimeCompaction{
		CompanionCompaction: assistantrt.NewCompanionCompaction(row, time.Now()),
		runtime:             host,
	}
	if b.compactions == nil {
		b.compactions = make(map[string]*runtimeCompaction)
	}
	b.compactions[id] = compaction
	return compaction, nil
}

func (n *Node) awaitRuntimeCompaction(id string, compaction *runtimeCompaction, lang i18n.Lang) {
	failure := compaction.Await(compaction.runtime.peer.Done(), assistantCompactTimeout, lang)
	n.finishRuntimeCompaction(id, compaction, failure)
}

func (n *Node) finishRuntimeCompaction(id string, compaction *runtimeCompaction, failure string) {
	b := n.runtimes
	b.mu.Lock()
	compaction.Finish(time.Now(), failure)
	compaction.runtime = nil
	if _, known := b.known[id]; !known {
		delete(b.compactions, id)
	}
	b.mu.Unlock()
	n.publishSessionsSoon()
}

func (n *Node) assistantHandoffRuntime(ctx context.Context, id string) (Handoff, error) {
	ctx, cancel := context.WithTimeout(ctx, runtimeCallTimeout)
	defer cancel()
	host, err := n.runtimeFor(ctx, "session.items", id)
	if err != nil {
		return Handoff{}, err
	}
	if host == nil {
		return Handoff{}, refusal("gone", "The runtime conversation history is unavailable.", nil)
	}
	if ref := host.agyOf(id); ref.Conversation != "" {
		h, err := n.agyReader().Read(ref)
		if err != nil {
			return Handoff{}, err
		}
		summary, after := h.Compaction()
		return handoffResult(assistantrt.ProjectHandoff(summary, h.Items(), after)), nil
	}
	var page struct {
		Items []proto.Item `json:"items"`
	}
	params := map[string]any{"session_id": id, "limit": assistantrt.HandoffPageLimit}
	if err := host.peer.Call(ctx, "session.items", params, &page); err != nil {
		return Handoff{}, err
	}
	return handoffResult(assistantrt.ProjectHandoff("", page.Items, 0)), nil
}

// agyCheckpointed: agy summarized conversation id's context itself (its transcript has a CHECKPOINT step this node has
// not acted on), so the blocks Persona sent are gone: the next message carries the whole snapshot and the compaction
// recovery text, as after a typed /compact. The transcript is read again and again; the checkpoint's step, kept in the
// conversation's state, makes each checkpoint count once, also across a restart.
func (n *Node) agyCheckpointed(id string, h *agy.Projection) {
	_, seq := h.Compaction()
	if seq == 0 {
		return
	}
	if st, ok := n.state.Get(id); !ok || st.AgyCheckpoint == seq || !n.runtimeAssistant(id) {
		return
	}
	// The reset first, the sequence after: a crash between the two repeats the reset on the next read, never loses it.
	n.contextCompacted(id)
	n.state.Update(id, func(v *sessions.Record) bool {
		v.AgyCheckpoint = seq
		return true
	})
}
