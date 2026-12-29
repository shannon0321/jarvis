//go:build !windows

package herdr

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/testhome"
)

func TestSocketPathUnix(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	t.Setenv("HERDR_SESSION", "")
	t.Setenv("PERSONA_HOME", "") // a custom data directory has a herdr session of its own (session.go)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/me")
	if got, want := SocketPath(), "/home/me/.config/herdr/herdr.sock"; got != want {
		t.Fatalf("SocketPath() = %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	if got, want := SocketPath(), "/cfg/herdr/herdr.sock"; got != want {
		t.Fatalf("with XDG_CONFIG_HOME: %q, want %q", got, want)
	}
	t.Setenv("HERDR_SOCKET_PATH", "/run/h.sock")
	if got := SocketPath(); got != "/run/h.sock" {
		t.Fatalf("with HERDR_SOCKET_PATH: %q", got)
	}
}

func TestSocketUp(t *testing.T) {
	root := filepath.Join(t.TempDir(), strings.Repeat("a", 70))
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", root)
	t.Setenv("GOTMPDIR", root)
	p := filepath.Join(testhome.ShortDir(t), "h.sock")
	if len(p) >= 104 {
		t.Fatalf("socket path needs %d bytes plus NUL", len(p))
	}
	t.Setenv("HERDR_SOCKET_PATH", p)
	if SocketUp() {
		t.Fatal("up before anything listens")
	}
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if !SocketUp() {
		t.Fatal("not up while listening")
	}
}
