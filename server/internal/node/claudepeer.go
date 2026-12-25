package node

import (
	"context"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/peer"
	"github.com/shannon0321/jarvis/server/internal/node/peerreceipt"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const (
	peerSender        = transcript.PersonaPeer
	peerModeBypass    = "bypass"
	peerModePrompting = "prompting"
	peerUnconfirmed   = "peer_unconfirmed"
	peerHeld          = "peer_held"
	peerCommand       = "peer_command"
	peerNext          = "next"
	peerNow           = "now"
)

// peerConfirmWait is how long a send waits for the session to write that it took the message.
var peerConfirmWait = 6 * time.Second

const (
	peerUnconfirmedMsg = "消息已交给这个 Claude，但它还没有收下：可能在等电脑上批准（权限模式是跳过确认的会话会先扣下其他会话发来的消息），也可能和上一条重复被丢掉了。先在电脑上看一眼再决定要不要重发。"
	peerHeldMsg        = "消息已交给这个 Claude，但它扣下了这条消息，在等电脑上批准：在电脑上允许后它才会收下。不用重发。"
	peerCommandMsg     = "会话之间的消息通道只送普通消息，不执行斜杠命令：命令请在电脑上输入。这次没有发送。"
)

// peerOf maps the discovered process to the native inbox named by its session file.
func peerOf(c claudeProc) (peer.Endpoint, bool) {
	if c.MessagingSocketPath == "" {
		return peer.Endpoint{}, false
	}
	return peer.Endpoint{PID: c.pid, Socket: c.MessagingSocketPath, Protocol: c.PeerProtocol, KeyDir: c.dir}, true
}

func peerTaken(ctx context.Context, find func() string, offset int64, text string, wait time.Duration) bool {
	return peerreceipt.LegacyTaken(ctx, find, offset, peer.ReceiptNeedle(text), wait)
}

func peerHeldSeen(path string, offset int64) bool {
	return peerreceipt.LegacyHeldSeen(path, offset, peerSender)
}

func (n *Node) peerInputReceipt(session, input string) proto.InputReceipt {
	if input == "" || n.peerReceipts == nil {
		return proto.InputReceipt{}
	}
	msg := n.peerReceipts.Lookup(session, input)
	if msg == "" {
		return proto.InputReceipt{}
	}
	r := peerreceipt.Observe(n.transcriptPath(session), msg, input, prompts.RelayMessageID)
	if r.State == "" {
		r.State = proto.InputUnconfirmed
	}
	return r
}

func (n *Node) sessionEchoStatus(ctx context.Context, session, input string) proto.SessionEchoStatus {
	r := n.peerInputReceipt(session, input)
	switch r.State {
	case proto.InputVisible:
		return proto.SessionEchoStatus{State: proto.EchoSeen, Input: r}
	case "":
		return proto.SessionEchoStatus{State: n.checkEcho(ctx, session, input).state}
	default:
		return proto.SessionEchoStatus{State: proto.EchoUnknown, Input: r}
	}
}

// claudeProcessCount counts the node user's running claude processes for the hub's admission gate. Linux reuses the
// cached /proc walk (userProcesses); other platforms cannot answer from the shared walk yet, so they report unknown
// (ok=false) rather than a guess. The count includes every claude command line (isClaudeCmd), whatever its config
// directory: unlike scanClaudeProcesses it must not drop default-config claudes, which the guard's process cap counts.
// On Linux the walk reads the node's own uid's /proc, which is readable in practice; a walk that cannot open /proc at
// all yields an empty map (count 0), the same best-effort semantics the shared snapshot already gives its other callers.
func claudeProcessCount() (n int, ok bool) {
	if runtime.GOOS != "linux" {
		return 0, false
	}
	return peer.CountProcesses(userProcesses()), true
}
