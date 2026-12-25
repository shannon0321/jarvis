package node

import (
	"context"
	"errors"
	"strings"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/terminal"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Routes of a live Codex pane (proto.Session.CodexRoute).
const (
	codexRouteAppServer = "app_server"
	codexRouteTerminal  = "terminal"
)

// codexRoute says how Persona reaches a live Codex pane now, and why when it is the terminal.
func (n *Node) codexRoute(id string) (route, note string) {
	_, t, err := n.codexOwner(id)
	switch {
	case err == nil && t.joined:
		return codexRouteAppServer, ""
	case err == nil && t.parent != "":
		return codexRouteTerminal, "子 Agent 由父 Agent 驱动"
	case err == nil:
		return codexRouteTerminal, i18n.T(i18n.Default, "rpc-errors.codex_attach_available")
	case errors.Is(err, errCodexNoOwner):
		if st, ok := n.state.Get(id); ok && st.Launcher != "" {
			if argv, ok := n.codexArgv(st.Launcher); ok {
				if flag := codexprofile.OwnProcess(argv); flag != "" {
					return codexRouteTerminal, "用启动器「" + st.Launcher + "」起的：它带了 " + flag + "，Codex 这时在自己的进程里跑，不在共享的 app-server 上"
				}
			}
		}
		return codexRouteTerminal, "不在共享的 app-server 上（带 -c 的启动器、在自己进程里跑的会话、没有守护进程的 0.153）"
	}
	return codexRouteTerminal, err.Error()
}

// codexReplyRemote answers async questions of a joined thread: the same reply envelope as typed into its box
// (codexReply), sent as a message through the app-server — the TUI's box and anything drafted in it stay as they are.
func (n *Node) codexReplyRemote(ctx context.Context, session string, card *terminal.Card, r proto.Resolution) error {
	var replies []transcript.CodexReply
	for _, q := range card.Ask.Questions {
		if a := strings.TrimSpace(r.Answers[q.Question]); a != "" {
			replies = append(replies, transcript.CodexReply{QuestionItemID: transcript.QuestionItemID(card.Ask.CallID, q.Index), Question: q.Question, Answer: a})
		}
	}
	if len(replies) == 0 {
		return errors.New("没有回答任何一道题")
	}
	if err := n.sendCodex(ctx, session, transcript.CodexReplyMessage(replies), nil); err != nil {
		return err
	}
	return n.codexTaken(ctx, session, card, false)
}
