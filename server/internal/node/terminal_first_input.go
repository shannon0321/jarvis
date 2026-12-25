package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// sendTerminalFirst submits initial input once in an explicitly opened terminal.
// A managed session sends its first input through RuntimeHost.
func (n *Node) sendTerminalFirst(ctx context.Context, pane, id, prompt string, a *host.Agent, goal string) error {
	prompt = inertControls(keepImagePaths(prompt))
	since := time.Now()
	if a != nil && a.AgentStatus == proto.StatusBlocked {
		n.sessionDomain().RecordLostInput(id, lostDialog, since)
		return host.ErrAgentBlocked
	}
	err := n.hostPrompt(ctx, pane, prompt)
	if errors.Is(err, host.ErrAgentBlocked) {
		n.sessionDomain().RecordLostInput(id, lostDialog, since)
	}
	if err != nil {
		return fmt.Errorf("send first message: %w", err)
	}
	n.typing.typed(pane, prompt)
	if goal == "" {
		return nil
	}
	unlock := n.typing.lock(id)
	parent := context.WithoutCancel(ctx)
	n.firstWait.Add(1)
	go func() {
		defer n.firstWait.Done()
		confirm, cancel := context.WithTimeout(parent, firstPromptWait)
		defer cancel()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for !n.promptedSince(id, since) {
			select {
			case <-confirm.Done():
				unlock()
				return
			case <-tick.C:
			}
		}
		n.goalAfterFirst(parent, id, pane, goal, unlock)
	}()
	return nil
}

var firstPromptWait, firstPromptRecover = 15 * time.Second, 30 * time.Second

const (
	lostDialog = "终端上开着一个对话框，首条消息没有送进去，Agent 还没开始：先在终端里处理它，再在这里把任务重发一遍。"
	// lostDialogHeld: a dialog kept the first message out and the node types it once the dialog is answered
	// (firstAfterDialog).
	lostDialogHeld = "终端上开着一个对话框，首条消息还没有送进去，Agent 还没开始：在这里或终端上回答它，回答后首条消息会自动送进去。"
	// lostUltracode: the start's ultracode command may still sit in the input box (ultracode.go), or the box could
	// not be read after it.
	lostUltracode = "ultracode 的开关命令可能还停在电脑上的输入框里，首条消息没有送进去，Agent 还没开始：看看电脑上的终端，再在这里把任务重发一遍。"
)

// promptedSince: the session's transcript has a message to the agent from since on (a second earlier, for the
// transcript's own clock rounding), as written now: a held first message that just went in counts (metaNow).
func (n *Node) promptedSince(id string, since time.Time) bool {
	p := n.transcriptPath(id)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	if err != nil {
		return false
	}
	at := n.metaNow(p, st).lastPromptAt
	return !at.IsZero() && !at.Before(since.Add(-time.Second))
}

// lostFirstPrompt is why the session waits for the user because its first message did not go in, "" when it does not
// (any more: it works, or its transcript got a message since).
func (n *Node) lostFirstPrompt(id, status string) string {
	p, ok := n.sessionDomain().LostInput(id)
	if !ok {
		return ""
	}
	if status == proto.StatusWorking || n.promptedSince(id, p.At) {
		n.sessionDomain().ClearLostInput(id)
		n.dropHandoff(id, nil) // a switch's handoff waiting for this message (engine_switch.go) missed it
		return ""
	}
	return p.Reason
}
