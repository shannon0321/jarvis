//go:build windows

package files

import "os"

// OpenNoBlock opens path for reading (Windows has no FIFOs in the file system to wait on).
func OpenNoBlock(path string) (*os.File, error) { return os.Open(path) }
