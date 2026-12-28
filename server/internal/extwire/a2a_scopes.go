package extwire

import (
	"slices"
	"strings"
)

// The scopes of the routes another party calls with a scoped device credential: an external collaborating Agent's
// (assistant/peera2a) and a colleague's in a shared chat (assistant/rooms). No extension may ask for them.
//
// ScopeA2ACallback is the callback route's: the agent reports how a task Persona delegated to it under
// persona.a2a.v1 went. A credential holds it bound to one peer, A2ACallbackPrefix + the peer's id, and the manager
// accepts reports only on that peer's tasks. The bare scope, which reports on any peer's tasks, is what older
// credentials hold: it still works, and the web app marks it broad.
//
// ScopeA2ALease is the reverse pull-lease routes': a private agent pulls its tasks, renews their leases and reports
// on them. A credential never holds it bare: it holds A2ALeasePrefix + one peer's id and reaches that peer's tasks
// only. Before the owner registers that peer, the same credential may only ask to be registered (a pairing request
// that waits for the owner's approval and grants nothing by itself).
//
// ScopeA2ARoom is a shared chat's route: the colleague's hub exchanges the chat's messages on it. A credential never
// holds it bare: it holds A2ARoomPrefix + one room's id and reaches that room only.
const (
	ScopeA2ACallback  = "a2a.callback"
	A2ACallbackPrefix = ScopeA2ACallback + ":"
	ScopeA2ALease     = "a2a.lease"
	A2ALeasePrefix    = ScopeA2ALease + ":"
	ScopeA2ARoom      = "a2a.room"
	A2ARoomPrefix     = ScopeA2ARoom + ":"
)

// A2ACredentialScope reports whether a route scope is one only an external Agent's or a colleague's device
// credential opens.
func A2ACredentialScope(scope string) bool {
	return scope == ScopeA2ACallback || scope == ScopeA2ALease || scope == ScopeA2ARoom
}

// A2APeerScope is the id a bound scope (base:<id>: a peer's, or a room's) names, "" when scope is not one.
func A2APeerScope(scope, base string) string {
	id, ok := strings.CutPrefix(scope, base+":")
	if ok && ValidAdapterID(id) {
		return id
	}
	return ""
}

// a2aDeviceScope reports whether a device credential may hold scope among the A2A ones: a bound callback, lease or
// room scope (the bare callback scope is in DeviceScopes).
func a2aDeviceScope(scope string) bool {
	return A2APeerScope(scope, ScopeA2ACallback) != "" || A2APeerScope(scope, ScopeA2ALease) != "" ||
		A2APeerScope(scope, ScopeA2ARoom) != ""
}

// A2APeers reads what scopes grant on a peer-bound route scope: the peers they name, and whether they reach every
// peer (the legacy bare callback scope; never the lease scope).
func A2APeers(scopes []string, base string) (peers []string, every bool) {
	for _, s := range scopes {
		if s == base && base == ScopeA2ACallback {
			every = true
		} else if id := A2APeerScope(s, base); id != "" && !slices.Contains(peers, id) {
			peers = append(peers, id)
		}
	}
	return peers, every
}

// DeviceRouteAllowed reports whether a scoped device credential holding scopes opens a route of the given scope:
// it holds the scope, or the scope bound to a peer (the manager then keeps it to that peer).
func DeviceRouteAllowed(scope string, scopes []string) bool {
	if DeviceScope(scope) && slices.Contains(scopes, scope) {
		return true
	}
	if !A2ACredentialScope(scope) {
		return false
	}
	peers, _ := A2APeers(scopes, scope)
	return len(peers) > 0
}

func init() {
	addRouteScopes(map[string]string{
		"POST /api/v1/a2a/callbacks/{task_id}":          ScopeA2ACallback,
		"POST /api/v1/a2a/lease/{peer_id}/pull":         ScopeA2ALease,
		"POST /api/v1/a2a/lease/{peer_id}/pairing":      ScopeA2ALease,
		"POST /api/v1/a2a/lease/tasks/{task_id}/renew":  ScopeA2ALease,
		"POST /api/v1/a2a/lease/tasks/{task_id}/report": ScopeA2ALease,
		"POST /api/v1/a2a/rooms/{room_id}/sync":         ScopeA2ARoom,
	})
	DeviceScopes = append(DeviceScopes, ScopeA2ACallback)
}

// DiscoverableDeviceScope limits manager lookup to a single resource in an authorized scope family.
func DiscoverableDeviceScope(scope string) bool { return A2APeerScope(scope, ScopeA2ALease) != "" }
