package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A link whose credential was revoked while it waited for its manager is closed as revoked, not kept.
func TestALinkRevokedWhileItWaitsIsClosed(t *testing.T) {
	h, srv, _ := newBusHub(t)
	h.cfg.Machines = []MachineConfig{{ID: "box", Name: "box", Kind: "link"}}
	a := connectGuardManager(t, h, srv.URL, assistantwire.AssistantID, func(string, json.RawMessage) (any, error) { return map[string]any{}, nil })
	a.report(t, devicewire.State{Machine: proto.Machine{ID: "box", Name: "box"}})
	eventually(t, 5*time.Second, "the manager's first report", func() bool { return h.localMachine("box") != nil })
	h.revoked("dev_link")
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.relayLinkConn(w, r, devicewire.Accept{Kind: devicewire.AcceptLink, MachineID: "box", TokenID: "dev_link"},
			&websocket.AcceptOptions{InsecureSkipVerify: true}, 1<<20)
	}))
	defer front.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if _, _, err = c.Read(ctx); websocket.CloseStatus(err) != link.CloseRevoked {
		t.Fatalf("the link stays: %v", err)
	}
	eventually(t, 2*time.Second, "the link forgotten", func() bool {
		h.relay.mu.Lock()
		defer h.relay.mu.Unlock()
		return len(h.relay.links) == 0
	})
}
