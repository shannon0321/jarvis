//go:build !windows

package node

import (
	"os"

	"github.com/shannon0321/jarvis/server/internal/node/files"
)

func openNoBlock(path string) (*os.File, error) { return files.OpenNoBlock(path) }
