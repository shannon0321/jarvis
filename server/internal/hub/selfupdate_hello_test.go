package hub

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// The hello hands a manager the update setting once the updater has read it: an unset one is on only for a manager
// that updates computers by its cautious rollout, an older one (which would update every computer at once) is told "on"
// only where somebody chose it.
func TestNodePolicyManagerHelloWithoutUpdater(t *testing.T) {
	for name, c := range map[string]struct {
		chosen         *bool
		cautious, want bool
	}{
		"unset":                  {nil, true, true},
		"unset, older manager":   {nil, false, false},
		"disabled":               {new(false), true, false},
		"enabled":                {new(true), true, true},
		"enabled, older manager": {new(true), false, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			h.cfg.AutoUpdateNodes = c.chosen
			h.upd = nil
			h.bus.idents = &memIdents{}
			mux := http.NewServeMux()
			h.busRoutes(mux)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			const id = "m-test"
			remote := dialRawBus(t, srv, busToken(t, h, id, "Test manager"))
			params := busManagerHello{ID: id, Capabilities: []string{assistantwire.CapabilityConfigOwn}}
			if c.cautious {
				params.Capabilities = append(params.Capabilities, assistantwire.CapabilityNodeRollout)
			}
			var reply busHelloReply
			if err := remote.call("manager.hello", params, &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Devices == nil || reply.Devices.AutoUpdateNodes {
				t.Fatalf("uninitialized policy must withhold node updates: %+v", reply.Devices)
			}
			if h.upd != nil {
				t.Fatal("manager hello initialized an updater as a side effect")
			}
			// Once initialized, the normal policy reader retains startup fallback.
			h.upd = newUpdater(h)
			if err := remote.call("manager.hello", params, &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Devices == nil || reply.Devices.AutoUpdateNodes != c.want {
				t.Fatalf("initialized policy differs from the choice: %+v", reply.Devices)
			}
		})
	}
}
