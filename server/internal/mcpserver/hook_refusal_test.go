package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// A hook's command cannot call Persona's tools through its MCP server: it would run the hooks again.
func TestAHookCommandMayNotCallTools(t *testing.T) {
	t.Setenv(hookwire.HookEnv, "1")
	old := dialNode
	t.Cleanup(func() { dialNode = old })
	dialNode = func(context.Context, any) ([]byte, error) {
		t.Fatal("the node was asked")
		return nil, nil
	}
	res := callTool(t.Context(), "agent_read", json.RawMessage(`{}`))
	raw, _ := json.Marshal(res)
	if res["isError"] != true || !json.Valid(raw) || !strings.Contains(string(raw), "PERSONA_HOOK=1") {
		t.Fatalf("%s", raw)
	}
}
