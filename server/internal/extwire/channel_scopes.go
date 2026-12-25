package extwire

import "strings"

// ScopeChannelAdapter names a channel adapter's credential: it holds ChannelAdapterPrefix and one adapter id, never the
// bare scope, and the inbox lets that credential name only its own adapter (adapter_id of POST /api/v1/inbox/messages).
// It keeps the spelling the credentials issued for the removed channel outbox carry. No extension may ask for it.
const (
	ScopeChannelAdapter  = "outbox.dispatch"
	ChannelAdapterPrefix = ScopeChannelAdapter + ":"
)

// ValidAdapterID reports whether id is a channel adapter id: 1 to 64 lower-case ASCII letters, digits, dots,
// underscores or hyphens, starting with a letter or a digit.
func ValidAdapterID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case i > 0 && (r == '.' || r == '_' || r == '-'):
		default:
			return false
		}
	}
	return true
}

// ChannelAdapterScope reports whether scope names one channel adapter with a valid id.
func ChannelAdapterScope(scope string) bool {
	id, ok := strings.CutPrefix(scope, ChannelAdapterPrefix)
	return ok && ValidAdapterID(id)
}

// ChannelCredentialScope reports whether a scope grants inbox ingest, a channel adapter's identity or an external
// collaborating Agent's callbacks or leases.
func ChannelCredentialScope(scope string) bool {
	return scope == ScopeInboxIngest || scope == ScopeA2ACallback || a2aDeviceScope(scope) || ChannelAdapterScope(scope)
}

// ChannelAdapters are the adapter ids scopes name.
func ChannelAdapters(scopes []string) []string {
	var out []string
	for _, s := range scopes {
		if ChannelAdapterScope(s) {
			out = append(out, strings.TrimPrefix(s, ChannelAdapterPrefix))
		}
	}
	return out
}
