package node

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/terminal"

	"github.com/shannon0321/jarvis/server/internal/sqlitecli"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Native revert changes the durable paginated history and starts another rollout segment. Use that history for
// both validation and rendering, including the retained prefix and an empty conversation after the first turn.
func (n *Node) canRewindCodex(id string) bool {
	if _, _, ok := n.codexEffortThread(id); !ok || n.codexAppHistoryDir() == "" {
		return false
	}
	src, ok := n.codexSource(id)
	if !ok {
		return false
	}
	_, ok = codexPaginatedThreadOf(src)
	return ok
}

func (n *Node) codexRewindRow(id string, s *proto.Session) {
	if s.Capabilities == nil {
		// Native panes previously allowed these operations through the clients' legacy capability fallback.
		s.Capabilities = &proto.SessionCapabilities{Read: true, Send: true, Interrupt: true, Approve: true, Terminal: true}
	}
	s.Capabilities.Rewind = proto.CanModes(!s.IsSubagent && n.canRewindCodex(id))
	s.Capabilities.RewindCode = proto.CanModes(false)
}

type codexRewindTurn = terminal.RewindTurn

func codexMethodMissing(err error) bool {
	var native *codexError
	return errors.As(err, &native) && native.Code == -32601
}

func readCodexRewindTurns(ctx context.Context, c *appserver.Wire, id string) ([]codexRewindTurn, error) {
	turns, err := terminal.ReadRewindTurns(ctx, c.Call, id, codexMethodMissing)
	if errors.Is(err, terminal.ErrRepeatedTurnPage) {
		return nil, rewindError(rewindFailed, "Codex repeated a history page. Reload the conversation before rewinding.")
	}
	return turns, err
}

func (n *Node) rewindCodex(ctx context.Context, id string, o rewindOpts) (map[string]any, error) {
	if o.Restore != RestoreConversation || !n.canRewindCodex(id) {
		return nil, rewindError(rewindUnsupported, "This Codex session needs a shared app-server and persistent paginated history to rewind.")
	}
	if _, err := sqlitecli.Program(); err != nil {
		return nil, rewindError(rewindUnsupported, "The node needs sqlite3 to synchronize Codex history after rewinding.")
	}
	ctx, cancel := context.WithTimeout(ctx, rewindTotalLimit)
	defer cancel()
	c, t, err := n.codexOwner(id)
	if err != nil {
		return nil, err
	}
	if t.turn != "" || t.status == proto.StatusWorking || t.status == proto.StatusBlocked {
		return nil, rewindError(rewindBusy, "Wait for Codex to finish its current turn before rewinding.")
	}
	if err := c.join(ctx, id, true); err != nil {
		return nil, err
	}
	var state struct {
		Thread remoteThreadData `json:"thread"`
	}
	if err := c.wire.Call(ctx, "thread/read", map[string]any{"threadId": t.id, "includeTurns": false}, &state); err != nil {
		return nil, err
	}
	if state.Thread.ID != t.id {
		return nil, rewindError(rewindMismatch, "The native Codex conversation changed.")
	}
	if state.Thread.Status.Type == "active" {
		return nil, rewindError(rewindBusy, "Wait for Codex to become idle before rewinding.")
	}
	turns, err := readCodexRewindTurns(ctx, c.wire, t.id)
	if err != nil {
		return nil, err
	}
	target, prompt, err := codexRewindTarget(turns, o)
	if err != nil {
		return nil, err
	}
	// Fail before the native mutation if this node cannot materialize the canonical conversation.
	if err := n.refreshCodexAppHistory(id); err != nil {
		return nil, rewindError(rewindFailed, "Could not read the current Codex history: %v", err)
	}
	f, err := n.file(id)
	if err != nil {
		return nil, rewindError(rewindFailed, "Could not read the current Codex history: %v", err)
	}
	var reverted struct {
		Thread remoteThreadData `json:"thread"`
	}
	err = c.wire.Call(ctx, "thread/revert", map[string]any{"threadId": t.id, "beforeTurnId": turns[target].ID}, &reverted)
	if codexMethodMissing(err) {
		err = c.wire.Call(ctx, "thread/rollback", map[string]any{"threadId": t.id, "numTurns": len(turns) - target}, &reverted)
	}
	if err != nil {
		return nil, err
	}
	if p := reverted.Thread.Path; p != "" {
		if reverted.Thread.ID != t.id || codex.RolloutID(p) != t.id {
			return nil, rewindError(rewindFailed, "Codex rewound the conversation and returned an unexpected history segment.")
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			if _, whole := codex.ReadRolloutMeta(p); whole {
				break
			}
			if time.Now().After(deadline) {
				return nil, rewindError(rewindFailed, "Codex rewound the conversation. Its new history segment is still synchronizing.")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		c.mu.Lock()
		current := c.threads[t.id]
		current.path = p
		current.revision++
		c.threads[t.id] = current
		c.mu.Unlock()
	}
	// Read back the native result before publishing success. A concurrent native input must never be hidden locally.
	invalidateCodexPaginated(c.spec.Home)
	remaining, err := readCodexRewindTurns(ctx, c.wire, t.id)
	if err != nil {
		return nil, rewindError(rewindFailed, "Codex rewound the conversation. Could not verify its current history: %v", err)
	}
	if len(remaining) != target {
		return nil, rewindError(rewindFailed, "Codex history changed during rewind. Reload the conversation.")
	}
	for i := range remaining {
		if remaining[i].ID != turns[i].ID {
			return nil, rewindError(rewindFailed, "Codex history changed during rewind. Reload the conversation.")
		}
	}
	if err := n.refreshCodexAppHistory(id); err != nil {
		return nil, rewindError(rewindFailed, "Codex rewound the conversation. Its display is still synchronizing: %v", err)
	}
	f, err = n.file(id)
	if err != nil {
		return nil, rewindError(rewindFailed, "Codex rewound the conversation. Its display is still synchronizing: %v", err)
	}
	if err := n.refresh(id, f); err != nil {
		return nil, rewindError(rewindFailed, "Codex rewound the conversation. Its display is still synchronizing: %v", err)
	}
	c.mu.Lock()
	current := c.threads[t.id]
	current.Observation.ClearTurnOutput()
	current.revision++
	c.threads[t.id] = current
	c.mu.Unlock()
	n.emitDelta(id, "")
	n.notifyCodex()
	return map[string]any{"prompt": prompt, "restore": RestoreConversation, "code_restored": false, "input_cleared": true}, nil
}

func codexRewindTarget(turns []codexRewindTurn, o rewindOpts) (int, string, error) {
	turn, prompt, match := terminal.RewindTarget(turns, o.Prompt, o.Occurrence, o.PromptsAfter)
	switch match {
	case terminal.RewindMatched:
		return turn, prompt, nil
	case terminal.RewindInProgress:
		return 0, "", rewindError(rewindBusy, "Codex has an unfinished turn.")
	case terminal.RewindLaterInput:
		return 0, "", rewindError(rewindUnsupported, "Codex can rewind to the first message of a turn. Select that message to rewind this turn.")
	default:
		return 0, "", rewindError(rewindMismatch, "The selected message moved. Reload the conversation before rewinding.")
	}
}
