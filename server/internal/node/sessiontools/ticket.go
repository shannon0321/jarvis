// Package sessiontools binds a native MCP connection to the runtime session that owns it.
package sessiontools

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Sign binds a ticket to a protocol, runtime and session. The Node verifies the
// runtime still owns the session at each call and the Manager applies its current role.
func Sign(key, runtime, session, connection string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("persona-runtime-session-tools-v1\x00" + runtime + "\x00" + session + "\x00" + connection))
	return runtime + ":" + hex.EncodeToString(mac.Sum(nil))
}

func Match(expected, ticket string) bool {
	return hmac.Equal([]byte(expected), []byte(ticket))
}

// NotTheOwner refuses a ticket that does not fit the runtime the host takes for the session's owner. That can be so for a
// moment, while a session changes over to another runner: a list is an error then, which its client asks for again
// (mcpserver listTools), never an empty catalog, which a client keeps for as long as its server runs.
func NotTheOwner(list bool) any {
	if list {
		return proto.MCPToolsSnapshot{Error: "Session tools are temporarily unavailable"}
	}
	return OwnerUnavailable(list)
}

func OwnerUnavailable(list bool) any {
	if list {
		return proto.MCPToolsSnapshot{Tools: []proto.Tool{}, Assistant: new(false)}
	}
	return proto.TextResult("MCP requires the runtime to own this session", true)
}
