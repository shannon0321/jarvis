package assistantwire

// Pairing requests (assistant/peera2a pairing_request.go): an agent that already holds a lease credential the owner
// issued (a scoped credential whose only scope is a2a.lease:<peer_id>, extwire.A2ALeasePrefix) asks to be registered
// as that peer. A request waits for the owner and grants nothing: the owner lists the requests and approves (which
// registers the peer) or rejects each one on owner-only routes.
const (
	A2APairingRequestRoute  = "POST /api/v1/a2a/lease/{peer_id}/pairing"
	A2APairingRequestsRoute = "GET /api/v1/a2a/pairing-requests"
	A2APairingApproveRoute  = "POST /api/v1/a2a/pairing-requests/{peer_id}/approve"
	A2APairingRejectRoute   = "POST /api/v1/a2a/pairing-requests/{peer_id}/reject"
)

func init() {
	Routes = append(Routes, A2APairingRequestRoute, A2APairingRequestsRoute, A2APairingApproveRoute, A2APairingRejectRoute)
}
