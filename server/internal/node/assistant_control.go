package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var (
	assistantControlTimeout = 15 * time.Second
	// A cold shell/CLI has not begun servicing controls yet. Keep that preparation
	// bounded independently of the ordinary acknowledgment wait.
	assistantStartupTimeout = time.Minute
)

// control waits for this request's verdict, never treating a successful stdin write as acceptance.
func (p *assistantProc) control(ctx context.Context, request map[string]any) error {
	_, err := p.controlAnswer(ctx, request)
	return err
}

func (p *assistantProc) controlAnswer(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	var ready <-chan struct{}
	if !p.hasStarted() {
		ready = p.ready
	}
	return p.controlChannel.Request(ctx, assistantrt.ControlTransport{
		Write: p.write, Exited: p.exited, Ready: ready, Born: p.born,
		ShellReady: func() bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return !p.shellReadyAt.IsZero() || proto.IsExternalLauncher(p.launcher)
		},
	}, assistantrt.ControlTimeouts{Response: assistantControlTimeout, Startup: assistantStartupTimeout}, request)
}

func (p *assistantProc) controlResponse(response assistantrt.ControlResponse) {
	p.controlChannel.Receive(response)
}
