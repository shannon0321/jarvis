package hub

import (
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// The inbox routes are the manager's (internal/assistant); the hub relays requests to it.

// inboxRoutesRelayed relays the inbox's routes to the manager (http.request); while it is not
// connected they are answered 503 assistant_offline.
func (h *Hub) inboxRoutesRelayed(api *http.ServeMux) {
	relay := func(w http.ResponseWriter, r *http.Request) { h.forwardOwned(w, r, h.byRequest) }
	for _, pattern := range assistantwire.InboxRoutes {
		api.HandleFunc(pattern, relay)
	}
}
