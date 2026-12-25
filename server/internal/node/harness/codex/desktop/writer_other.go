//go:build !darwin && !linux

package desktop

// We cannot prove a native Desktop writer is released on this platform.
func WriterReleased(string, string) bool { return false }
