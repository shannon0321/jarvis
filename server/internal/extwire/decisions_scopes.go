package extwire

import "slices"

// ScopeDecisionsWrite is the scope of a decision source's routes: raise, refresh and withdraw its decisions
// (assistant/decisions). A scoped device credential may hold it; no extension may ask for it.
const ScopeDecisionsWrite = "decisions.write"

// DeviceScopes are the scopes a scoped device credential may hold besides a channel adapter's identity and an external
// Agent's peer-bound scopes; a domain's scopes file appends its own.
var DeviceScopes = []string{ScopeAgentsRead, ScopeAgentsControl, ScopeAgentsPermissionMode, ScopeInboxIngest}

// DeviceScope reports whether a scoped device credential may hold scope.
func DeviceScope(scope string) bool {
	return slices.Contains(DeviceScopes, scope) || ChannelAdapterScope(scope) || a2aDeviceScope(scope)
}

// ValidDeviceScopes reports whether scopes is a nonempty set of device grants.
func ValidDeviceScopes(scopes []string) bool {
	for i, scope := range scopes {
		if !DeviceScope(scope) || slices.Contains(scopes[:i], scope) {
			return false
		}
	}
	return len(scopes) > 0
}

func init() {
	addRouteScopes(map[string]string{
		"PUT /api/v1/decisions/{source}/{dedupe_key}":           ScopeDecisionsWrite,
		"POST /api/v1/decisions/{source}/{dedupe_key}/withdraw": ScopeDecisionsWrite,
	})
	DeviceScopes = append(DeviceScopes, ScopeDecisionsWrite)
}
