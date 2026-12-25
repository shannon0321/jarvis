package appserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// ApprovalID identifies a request on an assistant-owned server.
func ApprovalID(session, method, item, approval, server string) string {
	return "ix_" + interactionHash(session, method, item, approval, server)[:16]
}

// ObservedRequestID identifies a request on a shared server and its connection generation.
func ObservedRequestID(machine, instance, generation, thread string, id json.RawMessage) string {
	return "codex-" + interactionHash(machine, instance, generation, thread, RequestKey(id))
}

func interactionHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
