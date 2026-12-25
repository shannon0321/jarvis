package assistantwire

import "time"

// ReadToolWaits are the Agents' own tools that only read, each with the longest it waits by design before it answers:
// every one answers at once. A read changes nothing, so a call that got no answer can simply be made again:
// `personad tool` gives these a short deadline, and every other tool the long one a write waiting for the owner's
// answer needs (internal/toolcli, #14400). a2a_read reads another session's conversation (#13831).
var ReadToolWaits = map[string]time.Duration{
	"a2a_sessions": 0, "a2a_read": 0,
}
