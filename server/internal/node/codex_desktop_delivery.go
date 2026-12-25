package node

import (
	"context"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type sendQueuedKey struct{}

// withSendQueued lets a send say the message only waits behind the running turn (the session.send answer's `queued`).
func withSendQueued(ctx context.Context) (context.Context, *bool) {
	q := new(bool)
	return context.WithValue(ctx, sendQueuedKey{}, q), q
}

func markSendQueued(ctx context.Context) {
	if q, ok := ctx.Value(sendQueuedKey{}).(*bool); ok {
		*q = true
	}
}

// The desktop follower bus exposes turn/start only. Starting while a turn
// is active can deliver twice, so the owner can type directly in its window.
func (n *Node) sendIdleCodexDesktop(ctx context.Context, src codexSource, text string, paths []string) error {
	working, mark := n.codexDesktopTurnState(src)
	if working || desktopCatalog.StartPending(src.home, src.thread, mark) {
		return refusal("codex_busy", i18n.T(i18n.From(ctx), "codex-desktop.turn_busy"), nil)
	}
	input := desktop.TurnInput(text, paths)
	err := n.startCodexDesktopTurn(ctx, src, input)
	var re *rpc.Error
	if err == nil || !errors.As(err, &re) || deliveredOf(re) != deliveredNone {
		desktopCatalog.RecordStart(src.home, src.thread, mark)
	}
	return err
}

// codexDesktopTurnState: whether the App runs a turn in src's thread now, and a mark that changes whenever the App
// writes to its turns (the rollout's size, or the history database's last turn). Not working when neither can be read.
func (n *Node) codexDesktopTurnState(src codexSource) (bool, string) {
	if s := withoutGoneRollout(src, nil); s.path != "" {
		status, size := desktopCatalog.RolloutTurn(s.path)
		return status == proto.StatusWorking, fmt.Sprintf("rollout:%d", size)
	}
	id, status, ok := codexHistoryLastTurn(src)
	if !ok {
		return false, ""
	}
	return status == "inProgress", "history:" + id + ":" + status
}

// Keep the history lookup injectable for tests of the send and busy response.
var codexHistoryLastTurn = func(src codexSource) (string, string, bool) {
	return desktop.HistoryLastTurn(codexHistoryDBPath(src.home), src.thread)
}
