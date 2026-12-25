//go:build !windows

package files

import (
	"os"
	"syscall"
)

// OpenNoBlock opens path for reading without waiting on it or following a link: a FIFO, or a link put where a
// file was looked at a moment before, neither hangs nor leads elsewhere.
func OpenNoBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
