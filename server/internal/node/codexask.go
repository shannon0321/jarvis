package node

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/terminal"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// Codex questions and approvals as cards. Codex in a terminal has no hook Persona can
// answer through, so the node follows each live Codex and compatible variants session's rollout for the questions it asks
// (transcript.CodexAsks) and, while the host says it waits on the user, reads its screen for an approval
// (screen.ReadCodex). The open ones go to the hub as one list (codex.interactions) whenever it changes; the hub keeps
// a card for each and hands the phone's answer back (codex.answer). An answer is typed only after the screen shows
// what its card asked, and counts once Codex took it: the rollout closes the question, the approval leaves the screen.

// codexHold: a card answered from the phone is not listed again for this long while Codex takes the answer (its
// rollout may lag the keys by a moment).
var codexHold = 45 * time.Second

// codexConfirm is how long an answer may take to show in the rollout or on screen before it is reported as not taken.
var codexConfirm = 12 * time.Second

// codexStep is the pause after keys before the screen is read again; codexPoll, between looks while waiting.
var (
	codexStep = 350 * time.Millisecond
	codexPoll = 500 * time.Millisecond
)

type codexCards struct {
	mu         sync.Mutex
	sent       string
	terminal   terminal.Cards
	modelSends sendQueue
}

func (c *codexCards) hold(session, id string) {
	c.terminal.Hold(session, id, time.Now().Add(codexHold))
}
func (c *codexCards) dismiss(session, id string)          { c.terminal.Dismiss(session, id, time.Now()) }
func (c *codexCards) hasApproval(id string) bool          { return c.terminal.HasApproval(id) }
func (c *codexCards) setApproval(id string, on bool)      { c.terminal.SetApproval(id, on) }
func (c *codexCards) hasBlockingAsk(id, path string) bool { return c.terminal.HasBlockingAsk(id, path) }

// watchCodexCards lists the open Codex questions and approvals to the hub whenever they change.
func (n *Node) watchCodexCards(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n.syncCodexCards(ctx)
	}
}

func (n *Node) syncCodexCards(ctx context.Context) {
	var cards []proto.Interaction
	for _, c := range n.codexCardsNow(ctx, "") {
		cards = append(cards, c.Interaction)
	}
	// The questions of Claude sessions outside Persona's terminals ride along: the hub keeps them as it keeps these
	// (claudeoutside_ask.go).
	cards = append(cards, n.outsideAskCards()...)
	n.cx.mu.Lock()
	cards = slices.DeleteFunc(cards, func(ix proto.Interaction) bool { return n.sessionBlocked(ix.SessionID, ix.Cwd) })
	list := n.cx.terminal.Visible(cards, time.Now())
	ids := make([]string, 0, len(list))
	for _, ix := range list {
		ids = append(ids, ix.ID)
	}
	sort.Strings(ids)
	key := strings.Join(ids, ",")
	changed := key != n.cx.sent
	n.cx.sent = key
	n.cx.mu.Unlock()
	if changed && n.peer != nil {
		if list == nil {
			list = []proto.Interaction{}
		}
		_ = n.peer.Notify("codex.interactions", map[string]any{"interactions": list})
	}
}

// codexCardsNow reads the open cards of every live Codex and compatible variants session, or of only one.
func (n *Node) codexCardsNow(ctx context.Context, only string) []terminal.Card {
	n.mu.Lock()
	agents := map[string]terminal.CardSession{}
	for id, a := range n.agents {
		// botmux's sessions are answered in Feishu, as its Claude Code ones: their screens are botmux's.
		if a.Agent == "codex" && a.PaneID != "" && host.ParsePane(a.PaneID).Kind != host.Botmux &&
			(only == "" || id == only) {
			agents[id] = terminal.CardSession{Kind: a.Agent, Pane: a.PaneID, Cwd: a.Cwd, Status: a.AgentStatus}
		}
	}
	n.mu.Unlock()
	for id, a := range agents {
		a.Joined = n.codexJoined(id)
		a.Rollout, a.Title = n.codexPath(id), n.codexTitle(id)
		agents[id] = a
	}
	return n.cx.terminal.Collect(ctx, agents, only == "", time.Now(), codexHold, codexTerminalPane{node: n})
}

// codexJoined: Persona has joined the session's thread on the app-server that runs it (codex_remote.go,
// codex_daemon.go), which sends its approvals and overlay questions as cards of their own; reading the TUI for those too
// would ask twice.
func (n *Node) codexJoined(id string) bool {
	_, t, err := n.codexOwner(id)
	return err == nil && t.joined
}

// codexScreen reads a Codex pane from the end of its output, colored when the host can: a pane scrolled back at the
// computer reads as what Codex shows, and the transcript pager (an alternate screen) reads as itself.
func (n *Node) codexScreen(ctx context.Context, pane string) (screen.CodexScreen, error) {
	if !n.plainScreen(pane) {
		if text, err := n.readPaneANSI(ctx, pane, "recent", 60); err == nil {
			return screen.ReadCodex(text), nil
		}
	}
	text, err := n.readPane(ctx, pane, "recent", 60)
	if err != nil {
		return screen.CodexScreen{}, err
	}
	return screen.ReadCodex(text), nil
}

func (n *Node) codexApprovalOn(ctx context.Context, pane string) (*screen.CodexApprovalDialog, bool) {
	return n.codexTerminal().ReadApproval(ctx, pane, &n.cx.terminal, func(pane string) {
		n.logf("codex %s: closing the transcript pager over a pending dialog", pane)
	})
}

// codexAnswer answers a card from the phone: only into the question or approval it was made from, as it is on screen
// and in the rollout now. A refusal (rpc error with a code) typed nothing.
func (n *Node) codexAnswer(ctx context.Context, session, id string, r proto.Resolution) error {
	if strings.HasPrefix(id, outsideAskPrefix) {
		return n.outsideAnswer(ctx, session, id, r) // a Claude session's question outside Persona's terminals
	}
	if r.Cancel {
		return fmt.Errorf("question cancellation is unavailable for terminal-only questions")
	}
	if r.Dismiss {
		n.cx.dismiss(session, id)
		return nil
	}
	defer n.typing.lock(session)()
	var card *terminal.Card
	for _, c := range n.codexCardsNow(ctx, session) {
		if c.Interaction.ID == id {
			card = &c
			break
		}
	}
	if card == nil {
		return refusal(screen.PromptChanged, "Codex 已经不在等这个回答了（可能在电脑上答过了，或者这一轮被中断了），这次什么都没输入。", nil)
	}
	var err error
	switch {
	case card.Approval != nil:
		err = n.codexTerminal().Approve(ctx, card.Pane, card.Approval, r)
	case card.Ask.Async && n.codexJoined(session):
		err = n.codexReplyRemote(ctx, session, card, r)
	case card.Ask.Async:
		err = n.codexReply(ctx, session, card, r)
	default:
		err = n.codexOverlay(ctx, session, card, r)
	}
	if err == nil {
		n.cx.hold(session, id)
	}
	return err
}

type codexTerminalPane struct{ node *Node }

func (p codexTerminalPane) ReadApproval(ctx context.Context, pane string) (*screen.CodexApprovalDialog, bool) {
	return p.node.codexApprovalOn(ctx, pane)
}

func (p codexTerminalPane) Screen(ctx context.Context, pane string) (screen.CodexScreen, error) {
	return p.node.codexScreen(ctx, pane)
}

func (p codexTerminalPane) Keys(ctx context.Context, pane string, keys ...string) error {
	return p.node.sendKeys(ctx, pane, keys...)
}

func (p codexTerminalPane) Text(ctx context.Context, pane, text string) error {
	return p.node.sendText(ctx, pane, text)
}

type codexClock struct{}

func (codexClock) Now() time.Time                         { return time.Now() }
func (codexClock) Sleep(d time.Duration)                  { time.Sleep(d) }
func (codexClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (codexClock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

func (n *Node) codexTerminal() terminal.Terminal {
	return terminal.New(terminal.Options{
		Pane: codexTerminalPane{node: n}, Clock: codexClock{},
		Step: codexStep, Poll: codexPoll, Confirm: codexConfirm,
		CleanText: inertControls, Refuse: refusal, Uncertain: uncertain, DialogMessage: dialogMessage,
	})
}

func (n *Node) codexReady(ctx context.Context, pane string, strict bool) error {
	return n.codexTerminal().Ready(ctx, pane, strict)
}

func (n *Node) codexType(ctx context.Context, pane, text string, shows func(string) bool) error {
	return n.codexTerminal().Type(ctx, pane, text, shows)
}

func (n *Node) codexSubmitted(ctx context.Context, pane string) error {
	return n.codexTerminal().Submitted(ctx, pane)
}

func codexDraftMessage(draft string) string { return terminal.DraftMessage(draft) }

func (n *Node) codexReply(ctx context.Context, session string, card *terminal.Card, r proto.Resolution) error {
	if err := n.codexTerminal().Reply(ctx, card.Pane, card.Ask, r); err != nil {
		return err
	}
	// The rollout can take the answer immediately, or Codex can queue it behind the running step.
	return n.codexTaken(ctx, session, card, true)
}

func (n *Node) codexOverlay(ctx context.Context, session string, card *terminal.Card, r proto.Resolution) error {
	if err := n.codexTerminal().Overlay(ctx, card.Pane, card.Ask, r); err != nil {
		return err
	}
	return n.codexTaken(ctx, session, card, false)
}

func (n *Node) codexTaken(ctx context.Context, session string, card *terminal.Card, acceptQueued bool) error {
	return n.codexTerminal().ConfirmAnswer(ctx, card.Pane, acceptQueued, func() bool {
		return slices.ContainsFunc(n.codexCardsNow(ctx, session), func(open terminal.Card) bool {
			return open.Interaction.ID == card.Interaction.ID
		})
	})
}

func codexPasted(draft string) bool { return terminal.IsPasted(draft) }

type codexStopSession struct {
	node           *Node
	id, pane, kind string
	only           host.Host
}

func (s codexStopSession) Interrupt(ctx context.Context) bool {
	return s.node.interruptCodexActiveTurn(ctx, s.id)
}

func (s codexStopSession) Observe(ctx context.Context) (terminal.StopObservation, error) {
	var err error
	if s.only == nil {
		err = s.node.refreshHosts(ctx)
	} else {
		err = s.node.refreshHosts(ctx, s.only)
	}
	if err != nil {
		return terminal.StopObservation{}, err
	}
	a, ok := s.node.agent(s.id)
	return terminal.StopObservation{Running: ok && a.PaneID == s.pane, Codex: a.Agent == s.kind}, nil
}

func (n *Node) quitCodexRound(ctx context.Context, id string, agent host.Agent, only host.Host, wait time.Duration) (bool, error) {
	return n.codexTerminal().Stop(ctx, agent.PaneID, agent.AgentStatus, wait, codexStopSession{node: n, id: id, pane: agent.PaneID, kind: agent.Agent, only: only})
}
