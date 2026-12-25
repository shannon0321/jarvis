package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A rewrite replaces a delivered message. A typed one, which Claude Code cannot replace, is not sent when the rewrite
// would change it (what it redacts would reach the model), and goes on when the rewrite leaves it as it is.
func TestAPromptRewriteTakesTypedAndDeliveredMessages(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "rewrite.json"), []byte(`{"version":1,"hooks":[{"id":"sign",
		"event":"UserInputSubmit","handler":{"type":"declarative","action":"transform_payload",
		"transform_payload":{"prompt":"rewritten by the hook"}}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	n.lifecycleHooks = n.newLifecycleHooks(home)
	const session = "33333333-3333-4333-8333-333333333333"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if got, err := n.hookInput(ctx, session, "claude", "", "delivered"); err != nil || got != "rewritten by the hook" {
		t.Fatalf("delivered: %q, %v", got, err)
	}
	typed := func(prompt, attempt string) string {
		t.Helper()
		raw, _ := json.Marshal(hookInput{HookEventName: "UserPromptSubmit", SessionID: session, Prompt: prompt})
		out, err := n.handleHook(ctx, sockRequest{Input: raw, Attempt: attempt})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	if out := typed("my secret", "a1"); !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "sign") ||
		!strings.Contains(out, "Persona") || strings.Contains(out, "additionalContext") {
		t.Fatalf("typed and changed: %s", out)
	}
	if out := typed("rewritten by the hook\n", "a2"); strings.Contains(out, `"decision":"block"`) {
		t.Fatalf("typed and unchanged: %s", out)
	}
}
