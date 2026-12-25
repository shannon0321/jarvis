package toolcli

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// personad tool from a hook's command is refused before anything reaches the node.
func TestAHookCommandMayNotCallTools(t *testing.T) {
	t.Setenv(hookwire.HookEnv, "1")
	old := dial
	t.Cleanup(func() { dial = old })
	dial = func(context.Context, any) ([]byte, error) {
		t.Fatal("the node was asked")
		return nil, nil
	}
	res, err := call(t.Context(), "agent_read", map[string]any{})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].Text, "PERSONA_HOOK=1") {
		t.Fatalf("%+v %v", res, err)
	}
}
