package devicewire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MaxTerminalAgentMessageBytes caps the plain text of one terminal send.
const MaxTerminalAgentMessageBytes = 64 << 10

// ClientOpTarget is the canonical path and normalized query stored on a receipt.
func ClientOpTarget(path, query string) json.RawMessage {
	target, _ := json.Marshal(map[string]string{"path": path, "query": query})
	return target
}

// ClientOpDigestParams returns the parameters a receipt's digest covers:
//   - resolve: proto.Resolution with filled-in values replaced by their keys (a short password cannot be guessed offline).
//   - message: volatile client-side dispatch guard hints (wait_for_effort, apply_switch) omitted so a same-id retry
//     after reload or state convergence still matches the original message operation instead of returning 409 op_id_reused.
func ClientOpDigestParams(kind string, raw []byte, params any) any {
	switch kind {
	case "resolve":
		var r proto.Resolution
		if json.Unmarshal(raw, &r) != nil {
			return "not a resolution"
		}
		for k := range r.Values {
			r.Values[k] = k
		}
		return r
	case "message":
		m, ok := params.(map[string]any)
		if !ok {
			return params
		}
		_, hasWait := m["wait_for_effort"]
		_, hasSwitch := m["apply_switch"]
		if !hasWait && !hasSwitch {
			return params
		}
		clean := maps.Clone(m)
		delete(clean, "wait_for_effort")
		delete(clean, "apply_switch")
		return clean
	default:
		return params
	}
}

// MessageOpRetryable reports when a failed message response definitely typed nothing (delivered "none") because of a
// transient pre-delivery barrier, so dropping the client_ops receipt lets the caller safely retry the same op id.
func MessageOpRetryable(code, delivered string) bool {
	if delivered != "none" {
		return false
	}
	return code == proto.CodeEffortChangePending || code == "ultracode_pending"
}

// ClientOpDigest binds a receipt to the target and normalized input the hub claimed.
// The caller must normalize or scrub any fields the operation's contract requires.
func ClientOpDigest(kind string, target json.RawMessage, valid bool, params any) string {
	canonical, _ := json.Marshal([]any{kind, target, valid, params})
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}
