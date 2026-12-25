//go:build !windows

package node

import (
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// listenFakeInbox listens on a unix socket shaped like Claude Code's (<dir>/cc-socks/<pid>.sock), in a short directory
// (an AF_UNIX path stays under ~104 bytes; t.TempDir can be longer on macOS).
func listenFakeInbox(t *testing.T) (net.Listener, string) {
	t.Helper()
	path := filepath.Join(testhome.ShortDir(t), fakeSocketName()+".sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	return ln, path
}

// goneInboxPath is an inbox path of the same shape where nothing listens.
func goneInboxPath(path string) string { return strings.TrimSuffix(path, ".sock") + "-gone.sock" }
