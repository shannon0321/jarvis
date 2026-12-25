package assistantwire

import "strings"

// External A2A (assistant/peera2a): the owner's registry of external collaborating Agents and the tasks Persona
// delegates to them under persona.a2a.v1. Persona posts a task to the peer's endpoint; the peer answers at once or
// later at A2ACallbackRoute with a scoped credential holding extwire.ScopeA2ACallback. The A2A tools address a peer as
// PeerAddressPrefix + its id and read a delegated task by its id (PeerTaskPrefix…).
const (
	A2APeersRoute      = "GET /api/v1/a2a/peers"
	A2APeerCreateRoute = "POST /api/v1/a2a/peers"
	A2APeerUpdateRoute = "PUT /api/v1/a2a/peers/{id}"
	A2APeerDeleteRoute = "DELETE /api/v1/a2a/peers/{id}"
	A2APeerProbeRoute  = "POST /api/v1/a2a/peers/{id}/probe"
	A2ATasksRoute      = "GET /api/v1/a2a/tasks"
	A2ATaskRoute       = "GET /api/v1/a2a/tasks/{id}"
	A2ATaskCancelRoute = "POST /api/v1/a2a/tasks/{id}/cancel"
	A2ACallbackPath    = "/api/v1/a2a/callbacks/"
	A2ACallbackRoute   = "POST " + A2ACallbackPath + "{task_id}"
)

// PeerA2AProtocol names the delegation protocol on every request, answer and callback.
const PeerA2AProtocol = "persona.a2a.v1"

// PeerAddressPrefix starts an external peer's address in the A2A tools (peer:<id>); PeerTaskPrefix starts the id of a
// task delegated to one.
const (
	PeerAddressPrefix = "peer:"
	PeerTaskPrefix    = "xa2a_"
)

// IsPeerAddress reports whether an A2A tool's session_id names an external peer or a task delegated to one.
func IsPeerAddress(id string) bool {
	return strings.HasPrefix(id, PeerAddressPrefix) || strings.HasPrefix(id, PeerTaskPrefix)
}

// InboxTools are the main conversation's tools for the owner's Inbox: list, open and mark items (assistant/inboxview).
var InboxTools = []string{"inbox_list", "inbox_get", "inbox_mark"}

func init() {
	Routes = append(Routes, A2APeersRoute, A2APeerCreateRoute, A2APeerUpdateRoute, A2APeerDeleteRoute, A2APeerProbeRoute,
		A2ATasksRoute, A2ATaskRoute, A2ATaskCancelRoute, A2ACallbackRoute)
}
