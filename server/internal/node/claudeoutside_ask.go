package node

import (
	"context"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/peer"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// Question cards for a Claude session outside Persona's terminals (docs/integrations/claude-integration.md "Question
// cards outside Persona's terminals"). Such a claude runs no hook of Persona's, so its AskUserQuestion made no card: the
// apps only showed the row's line "it is asking you a question: reply to answer", and the questions and their options
// were nowhere to be seen. While one waits on a question it asked (its status file says waiting and its transcript's
// latest call is an AskUserQuestion nothing answered yet) and its peer inbox is one the node can use, the node reads
// the call's questions out of the transcript and lists them as a card along with the Codex cards
// (codex.interactions), so the hub keeps it as it keeps those. The phone's answer comes back as codex.answer and goes
// to the session through its inbox as the user's answers (prompts agents/answer), at priority now: that ends the
// question on the computer and the model takes the message as its answer (sendOutside, #5961). A claude in a tmux
// pane is left out: its dialog is read off its screen.

// outsideAskPrefix starts the id of such a card; codex.answer tells it from a Codex card by it.
const outsideAskPrefix = peer.QuestionPrefix

// outsideAskCards are the question cards of the claudes outside Persona's panes that wait on a question they asked.
func (n *Node) outsideAskCards() []proto.Interaction {
	var out []proto.Interaction
	seen := map[string]bool{}
	for _, c := range n.liveClaudes() {
		// The status file first: every other check reads a file or the process, and almost no claude is waiting.
		if c.Status != "waiting" || seen[c.SessionID] || n.outsideSource(c) == "" || n.outsidePane(c) != "" {
			continue
		}
		if p, has := peerOf(c); !has || !p.Reachable() {
			continue // nothing could answer it from the phone: the row says to answer on the computer
		}
		seen[c.SessionID] = true
		if ix, ok := n.outsideAskCard(c); ok {
			out = append(out, ix)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// outsideAskCard is the card of the question claude c waits on, ok false when its transcript's latest call is not an
// AskUserQuestion still open (a permission prompt, a plan, a dialog of its own) or the call cannot be one card.
func (n *Node) outsideAskCard(c claudeProc) (proto.Interaction, bool) {
	id := c.SessionID
	f, err := n.file(id)
	if err != nil || n.refresh(id, f) != nil {
		return proto.Interaction{}, false
	}
	items, _, _ := f.PageTurns(0, 2, 2000)
	return peer.Question(id, c.Cwd, c.Name, c.NameSource, items, time.Now(), func() (title, cwd string) {
		if path := n.transcriptPath(id); path != "" {
			if st, err := os.Stat(path); err == nil {
				m := n.meta(path, st)
				return m.title, m.cwd
			}
		}
		return "", ""
	})
}

// outsideAnswer sends the phone's answer to a card of outsideAskCards through the session's inbox. A card handed back
// to the computer is not listed again while the claude asks it.
func (n *Node) outsideAnswer(ctx context.Context, session, id string, r proto.Resolution) error {
	if r.Cancel {
		return fmt.Errorf("question cancellation is unavailable for a Claude session outside Persona's terminals")
	}
	if r.Dismiss {
		n.cx.dismiss(session, id)
		return nil
	}
	var card *proto.Interaction
	if c, ok := n.outsideClaude(session); ok && c.Status == "waiting" {
		if ix, ok := n.outsideAskCard(c); ok && ix.ID == id {
			card = &ix
		}
	}
	if card == nil {
		return refusal(screen.PromptChanged, outsideAskGone, nil)
	}
	text := claude.FormatOutsideAnswer(*card, r, agentPromptLanguage(ctx))
	if text == "" {
		return fmt.Errorf("没有回答任何一道题")
	}
	handled, err := n.sendOutsidePriority(ctx, session, text, nil, peerNow)
	if !handled {
		return refusal(screen.PromptChanged, outsideAskGone, nil)
	}
	if err == nil {
		n.cx.hold(session, id) // its transcript may show the question closed a moment after the inbox took the answer
	}
	return err
}

// outsideAskGone refuses an answer to a question the session no longer waits on.
const outsideAskGone = "Claude 已经不在等这个回答了（可能在电脑上答过了，或者这一轮被中断了），这次什么都没发。"
