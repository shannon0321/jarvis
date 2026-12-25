//go:build !windows

package desktop

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// The Codex App's bus on macOS: a socket in its Codex home (codex_desktop.go).

type Bus struct{}

func SocketPath(home string) string { return filepath.Join(home, "ipc", "ipc.sock") }

// Available requires a listener, not just the socket file an App update or exit can leave behind.
// A list pass probes once per home. Connecting and closing sends no bus request and changes no conversation.
func (b *Bus) Available(home string) bool {
	if home == "" {
		return false
	}
	st, err := os.Stat(SocketPath(home))
	if err != nil || st.Mode()&os.ModeSocket == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	conn, err := b.Dial(ctx, home)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func (b *Bus) Dial(ctx context.Context, home string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", SocketPath(home))
}

// OpenThread asks the desktop app to open a thread.
func OpenThread(thread string) error {
	return exec.Command("open", "codex://threads/"+thread).Run()
}
