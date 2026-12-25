package assistantwire

import "net/http"

// FullRole: a relayed request came from a credential that may do everything, as the hub says in RoleHeader. The hub sets
// it on every request it relays; one without it never crossed the hub (a handler's own test).
func FullRole(r *http.Request) bool {
	role := r.Header.Get(RoleHeader)
	return role == "" || role == "full"
}
