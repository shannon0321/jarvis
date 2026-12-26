//go:build !linux && !darwin

package mcprun

import (
	"context"
	"errors"
	"io"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (Runner) Start(context.Context, proto.MCPSourceLaunch) (io.ReadWriteCloser, error) {
	return nil, errors.New("sandboxed MCP sources require Linux or macOS")
}
