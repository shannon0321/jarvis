package node

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// The hook itself: a Cua Driver MCP tool and a Bash cua-driver call of an Agent's session are denied with the reason;
// anything else is left to the usual flow.
func TestCuaGateHook(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	n.gateOnce.Do(func() {
		n.toolPolicy = gates.New(gates.Dependencies{OS: "darwin", ReadCUA: func(_ context.Context, tool string, _ map[string]any) (json.RawMessage, bool) {
			switch tool {
			case "list_apps":
				return json.RawMessage(`{"apps":[{"name":"System Settings","bundle_id":"com.apple.systempreferences","pid":70,"running":true}]}`), true
			case "list_windows":
				return json.RawMessage(`{"windows":[]}`), true
			}
			return nil, false
		}})
	})
	const agent = "33333333-3333-4333-8333-333333333333"
	hook := func(tool, input string) string {
		t.Helper()
		raw, _ := json.Marshal(hookInput{HookEventName: "PreToolUse", SessionID: agent, ToolName: tool, ToolUseID: "toolu_1",
			ToolInput: json.RawMessage(input)})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := n.handleHook(ctx, sockRequest{Input: raw, Attempt: "a1"})
		if err != nil {
			t.Fatal(err)
		}
		if out == nil {
			return ""
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	if out := hook("mcp__cua-driver__click", `{"app": "System Settings", "element_token": "s1:5"}`); !strings.Contains(out, `"permissionDecision":"deny"`) ||
		!strings.Contains(out, "do this themselves") {
		t.Fatalf("denied, with the reason: %s", out)
	}
	if out := hook("mcp__cua-driver__click", `{"app": "Calculator", "element_token": "s1:5"}`); out != "" {
		t.Fatalf("Calculator: left to the usual flow: %s", out)
	}
	if out := hook("Bash", `{"command": "cua-driver call click '{\"pid\": 70}'"}`); !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Fatalf("a Bash cua-driver call at System Settings' pid: %s", out)
	}
	if out := hook("Bash", `{"command": "ls"}`); out != "" {
		t.Fatalf("an Agent's other Bash: nothing: %s", out)
	}
}

func TestCuaOnlyHookTakesOnlyCuaDriverCommands(t *testing.T) {
	// Restored after RunHook sets it: left behind, the later tests' node.sock would sit under a removed temporary
	// directory, past macOS's Unix socket path limit (#4581).
	t.Setenv("PERSONA_HOME", t.TempDir())
	for input, want := range map[string]bool{
		`{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": {"command": "cua-driver call click '{}'"}}`: true,
		`{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": {"command": "ls -la"}}`:                     false,
		`{"hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": {"file_path": "cua-driver"}}`:               false,
	} {
		var out strings.Builder
		start := time.Now()
		// No node is there to answer: a command that is not the gate's returns at once, printing nothing; one that is
		// would try the node (and, finding none, print nothing too).
		nodeclient.RunHook(context.Background(), []string{nodeclient.HomeFlag, t.TempDir(), nodeclient.CuaOnlyFlag}, strings.NewReader(input), &out)
		if out.Len() != 0 {
			t.Errorf("%s: printed %q", input, out.String())
		}
		if !want && time.Since(start) > time.Second {
			t.Errorf("%s: not the gate's, yet it took %v", input, time.Since(start))
		}
	}
}
