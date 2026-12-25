package hub

import (
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const machineNetworkTimeout = 15 * time.Second

// nodeOutdatedKey is the sentence of the 409 node_outdated the computer panels' routes answer when the node predates
// their method (nodeOutdated), so clients read the code instead of the node's "unknown method" text.
const nodeOutdatedKey = "rpc-errors.node_outdated"

// machineNetwork relays a read-only on-demand network and proxy diagnostic
// probe (machine.network) to the machine's node. Full devices only: the report
// exposes non-loopback interface IPs and sanitized proxy hostnames. Always
// sends empty params so callers cannot inject arbitrary SSRF probe targets.
func (h *Hub) machineNetwork() http.HandlerFunc {
	return h.withMachine(func(w http.ResponseWriter, r *http.Request, m *Machine) {
		out, ok := h.callNode(w, r, m, proto.MethodMachineNetwork, proto.MachineNetworkParams{}, machineNetworkTimeout, nodeOutdatedKey, nil)
		if !ok {
			return
		}
		writeRawJSON(w, out)
	})
}

// machineNetworkRoutes registers the on-demand read-only machine network diagnostics endpoint.
func (h *Hub) machineNetworkRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /api/v1/machines/{mid}/network", h.machineNetwork())
}
