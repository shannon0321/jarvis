//go:build !linux && !darwin

package mcpscript

import (
	"context"
	"errors"
	"os"
)

var errPlatform = errors.New("MCP scripts require Linux or macOS")

func openScript(string) (*os.File, error) { return nil, errPlatform }

func (script) run(context.Context, []string, []byte, int) ([]byte, []byte, error) {
	return nil, nil, errPlatform
}
