package extmgr

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/extension/host"
)

// notesProgram is a generic extension running on its own on a unix socket, as the id and version it is started with.
type notesProgram struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (n *notesProgram) stop() {
	n.ln.Close()
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.conns {
		c.Close()
	}
	n.conns = nil
}

func shortHostTimings(t *testing.T) {
	first, retry, grace := host.RestartFirst, host.RemoteRetry, host.OfflineGrace
	host.RestartFirst, host.RemoteRetry, host.OfflineGrace = 50*time.Millisecond, 50*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { host.RestartFirst, host.RemoteRetry, host.OfflineGrace = first, retry, grace })
}

// An attached extension never upgrades itself from a market, even with a market origin: the manager has no program of
// it to replace.
func TestAttachedNeverUpgradesItself(t *testing.T) {
	p := &extension.Extension{Record: extension.Record{ID: "example-notes", Source: extension.SourceInstalled, Origin: "market:example/example-notes", Version: "1.0.0"}}
	if got := upgradesFrom(p); got != "example" {
		t.Fatalf("from its market: %q", got)
	}
	p.Record.Remote = &extension.Remote{RPCSocket: "/tmp/notes.sock"}
	if got := upgradesFrom(p); got != "" {
		t.Fatalf("attached: %q", got)
	}
	if _, _, _, ok := (&extensionUpgrades{}).candidateIn(p, "en"); ok {
		t.Fatal("an attached extension has an upgrade")
	}
	var v ExtensionView
	(&extensionUpgrades{}).decorate(t.Context(), &v, p)
	if v.AutoUpgrade != nil || v.Upgrade != nil {
		t.Fatalf("decorated: %+v", v)
	}
}
