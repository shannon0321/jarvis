package sessiontools

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PermissionClass accepts only applied modes with a known delivery policy.
func PermissionClass(mode string) string {
	switch mode {
	case proto.ModeBypass:
		return "bypass"
	case proto.ModeDefault, "acceptEdits", "auto", "dontAsk":
		return "prompting"
	}
	return ""
}

// ObserveInput binds the owning built-in driver's current input to the exact
// operation forwarded by the MCP server, including a deferred tool's inner arguments.
func ObserveInput(ctx context.Context, driver Peer, generation, session, name string, args json.RawMessage, now func() time.Time) proto.SourcePermission {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var applied proto.RuntimeInputPermission
	if err := driver.Call(ctx, proto.MethodRuntimeInputPermission, proto.SessionEchoParams{SessionID: session}, &applied); err != nil {
		return proto.SourcePermission{}
	}
	return proto.SourcePermission{At: now().UTC(), Session: session, Generation: generation,
		Class: PermissionClass(applied.Mode), Digest: proto.SourceCallDigest(name, args)}
}
