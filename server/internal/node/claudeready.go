package node

import (
	"context"
	"log"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// claudeStartWait is how long a new tab's shell may take to run claude: on a machine busy with a dozen agents,
// loading ~/.zshrc took most of a minute (#1396). claudeReadyWait is how long claude then has to show its input box.
// A node's claudeStart and claudeReady replace them when set (tests shorten both): fields, not package variables a
// test reassigns, since a start's goroutine reads them after the request that began it has returned (#4800).
const claudeStartWait, claudeReadyWait = 3 * time.Minute, time.Minute

// claudeWaits is how long this node's starts wait for the shell to run claude, then for claude's input box.
func (n *Node) claudeWaits() (start, ready time.Duration) {
	start, ready = claudeStartWait, claudeReadyWait
	if n.claudeStart > 0 {
		start = n.claudeStart
	}
	if n.claudeReady > 0 {
		ready = n.claudeReady
	}
	return start, ready
}

// readinessPoll keeps normal terminal starts at their existing cadence. Scripted
// hosts produce their frames and rollouts synchronously and can be observed sooner.
func (n *Node) readinessPoll() time.Duration {
	if n.readyPoll > 0 {
		return n.readyPoll
	}
	return 500 * time.Millisecond
}

// startWait bounds a whole start: the shell, claude, and the first message after.
func (n *Node) startWait() time.Duration {
	start, ready := n.claudeWaits()
	return start + ready + 30*time.Second
}

// waitReady connects Claude's startup protocol to the host selected for this pane.
func (n *Node) waitReady(ctx context.Context, pane string, probe *startProbe) (*host.Agent, error) {
	start, ready := n.claudeWaits()
	h, _, _ := n.paneHost(pane)
	_, onHerdr := h.(*herdrHost)
	var shell terminal.LaunchProbe
	if probe != nil {
		shell = claudeLaunchProbe{node: n, pane: pane, probe: probe}
	}
	return n.claudeTerminal().WaitReady(ctx, pane, onHerdr, shell, start, ready, n.readinessPoll())
}

func (n *Node) claudeTerminal() *terminal.Terminal {
	return terminal.New(claudeTerminalPanes{n}, terminalClock{}, log.Printf)
}

type terminalClock struct{}

func (terminalClock) Now() time.Time                         { return time.Now() }
func (terminalClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (terminalClock) Sleep(d time.Duration)                  { time.Sleep(d) }

type claudeTerminalPanes struct{ node *Node }

func (p claudeTerminalPanes) Read(ctx context.Context, pane, scope string, lines int) (string, error) {
	return p.node.readPane(ctx, pane, scope, lines)
}

func (p claudeTerminalPanes) Keys(ctx context.Context, pane string, keys ...string) error {
	return p.node.sendKeys(ctx, pane, keys...)
}

func (p claudeTerminalPanes) Agent(ctx context.Context, pane string) (*host.Agent, error) {
	return p.node.paneAgent(ctx, pane)
}

func (p claudeTerminalPanes) Foreground(ctx context.Context, pane string) []string {
	h, ref, err := p.node.paneHost(pane)
	if err != nil {
		return nil
	}
	f, ok := h.(host.ForegroundNamer)
	if !ok {
		return nil
	}
	names, err := f.PaneForeground(ctx, ref)
	if err != nil {
		return nil
	}
	return names
}

func (p claudeTerminalPanes) ShellInFront(ctx context.Context, pane string) bool {
	names := p.Foreground(ctx, pane)
	for _, name := range names {
		if !shellProgram(name) {
			return false
		}
	}
	return len(names) > 0
}

type claudeLaunchProbe struct {
	node  *Node
	pane  string
	probe *startProbe
}

func (p claudeLaunchProbe) AcceptsBypass() bool { return p.probe.acceptBypass }

func (p claudeLaunchProbe) NeedsRecent(screen string) bool {
	return mayHaveShellMiss(screen) || p.probe.mayBeRejected(screen)
}

func (p claudeLaunchProbe) CheckRecent(ctx context.Context, screen string) (string, error) {
	refused, other := p.probe.verdict(screen, func() bool { return p.node.shellBackOrUnknown(ctx, p.pane) })
	if refused != nil {
		return "", refused
	}
	if line := p.probe.rejectedLine(screen); line != "" {
		return "", &startLineRejected{line: line}
	}
	return other, nil
}

func lastLines(s string, n int) string { return textfmt.LastLines(s, n) }
