package node

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const carbonModel = "gemini-4-carbon"

// normNode is a node with no shell list to wait for and an empty modes map; launcherCache is pinned for the test.
func normNode(t *testing.T) *Node {
	t.Helper()
	n, _ := testNode(t)
	n.modes = map[string]sessionModes{}
	launcherCache.Lock()
	launcherCache.list, launcherCache.at, launcherCache.fetching = []proto.Launcher{}, time.Now(), false
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.list, launcherCache.at, launcherCache.fetching = nil, time.Time{}, false
		launcherCache.Unlock()
	})
	return n
}

func TestDecorateKeepsModelRouteAndRequestedModel(t *testing.T) {
	n := normNode(t)
	n.managed.byID = map[string]proto.ManagedLauncher{"gw": {Name: "gw", Model: carbonModel}}
	n.state.Put("s-routed", sessions.Record{Launcher: "gw", Cwd: "/code", Model: carbonModel})
	echoed := "route-a/" + carbonModel
	s := &proto.Session{SessionID: "s-routed", Cwd: "/code", Model: echoed}
	n.decorateIn(s, nil)
	if s.Model != echoed {
		t.Fatalf("Model = %q, want %q", s.Model, echoed)
	}
	if s.RequestedModel == nil || *s.RequestedModel != carbonModel {
		t.Fatalf("RequestedModel = %v, want %q", s.RequestedModel, carbonModel)
	}
}
