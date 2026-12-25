//go:build darwin || linux

package agy

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// PresenceHeld reports whether the agy TUI holds the conversation lock, even while
// idle. A file left by a closed TUI has no lock and accepts managed turns.
func PresenceHeld(data, id string) bool {
	if !conversationID.MatchString(id) {
		return false
	}
	root, err := os.OpenRoot(data)
	if err != nil {
		return false
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Join("presence", id+".lock"), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	return err == nil && info.Mode().IsRegular() &&
		errors.Is(unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB), unix.EWOULDBLOCK)
}
