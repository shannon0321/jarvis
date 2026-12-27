package node

import (
	"context"
	"os/exec"

	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Every node drives herdr, the built-in terminal engine. See AGENTS/protocol/protocol.md "Engine".
// tmux provides access to panes where a user started Claude Code. Each host keeps its own change stream.

// startPolling starts polling the hosts and watching their changes, for as long as ctx lasts (Serve).
func (n *Node) startPolling(ctx context.Context) {
	go n.herdrAtStart(ctx)
	go n.pollAgents(ctx)
	go n.watchCodexCards(ctx)
	n.watchHosts(ctx)
}

// newHerdr is the herdr host at its default socket, or at the one the node's environment names.
func newHerdr(logf func(format string, args ...any)) host.Host {
	hc := herdr.New()
	hc.Log = logf
	if own := herdr.OwnSession(); logf != nil && own != "" {
		if hc.Session == own {
			logf("herdr: session %s (%s): this node's data directory has a herdr server of its own", own, hc.Socket)
		} else { // HERDR_SESSION / HERDR_SOCKET_PATH in the node's environment (a node started in a herdr pane has them)
			logf("herdr: this node's data directory has its own herdr session (%s), but its environment points at %s: using that, so its Agents belong to whichever node started that server", own, hc.Socket)
		}
	}
	return newHerdrHost(hc, logf)
}

// watchHosts starts watching every registered host that pushes changes, for as long as ctx lasts: herdr's pane-aware
// subscription, every other host's whole-host stream (watchHost). One host's events never refresh another host.
func (n *Node) watchHosts(ctx context.Context) {
	for _, h := range n.hosts.All() {
		w, ok := h.(host.Watcher)
		if !ok {
			continue
		}
		if h.Kind() == host.Herdr {
			go n.watchHerdr(ctx)
			go n.watchFocus(ctx)
		} else {
			go n.watchHost(ctx, w, n.hostSig[h.Kind()]) // resetSignals built one for every Watcher host
		}
	}
}

func (n *Node) logf(format string, args ...any) {
	if n.logger != nil {
		n.logger.Printf(format, args...)
	}
}

// engines is what node.info reports of herdr on this machine: available when it answers (herdrVersion, what the herdr
// host said), its socket file is there or its binary is on PATH.
func engines(herdrVersion string) []proto.Engine {
	_, pathErr := exec.LookPath("herdr")
	available := herdrVersion != "" || herdr.SocketUp() || pathErr == nil
	return []proto.Engine{{ID: proto.EngineHerdr, Name: proto.EngineHerdr, Available: available, Version: herdrVersion}}
}
