package node

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
)

// codexAppCall performs one metadata request on an isolated app-server. Callers never resume or run a turn in a
// desktop-owned thread: its live owner handles that through the desktop bus.
type codexAppCall func(method string, params any, result any) error

// withCodexAppServer starts a short-lived metadata client in the desktop's Codex home. Calls are sequential, bounded
// by the context, and use JSON on standard input rather than a shell command line.
func (n *Node) withCodexAppServer(ctx context.Context, cli, home, cwd string, use func(codexAppCall) error) error {
	s, err := n.startCodexStdio(ctx, cli, home, cwd)
	if err != nil {
		return err
	}
	defer s.Close()
	return use(func(method string, params, result any) error {
		return s.Call(ctx, method, params, result)
	})
}

func (n *Node) codexClient() *appserver.Client {
	n.codexClientOnce.Do(func() { n.codexAppServer = appserver.New(appserver.Config{}) })
	return n.codexAppServer
}
