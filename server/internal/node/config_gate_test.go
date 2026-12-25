package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A session's own hook holds a write to Persona's hook, role or launcher files for the owner, whose no stops it.
func TestWritingPersonaConfigAsksTheOwner(t *testing.T) {
	n := codexTestNode(t)
	n.dir = filepath.Join(n.home, ".persona")
	hub := withFakeHub(t, n)
	hub.mu.Lock()
	hub.answer = func(proto.Interaction) proto.Resolution { no := false; return proto.Resolution{Allow: &no} }
	hub.mu.Unlock()
	for i, file := range []string{"hooks/a.json", "roles/a.json", "app-server-launchers.json", "launcher-environment.json"} {
		input, _ := json.Marshal(map[string]string{"file_path": filepath.Join(n.dir, filepath.FromSlash(file)), "content": "{}"})
		raw, _ := json.Marshal(hookInput{HookEventName: "PreToolUse", SessionID: "33333333-3333-4333-8333-333333333333",
			ToolName: "Write", ToolUseID: "toolu_" + file, ToolInput: input})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := n.handleHook(ctx, sockRequest{Input: raw, Attempt: "a" + file})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(out)
		if !strings.Contains(string(b), `"permissionDecision":"deny"`) {
			t.Fatalf("%s, refused: %s", file, b)
		}
		cards := hub.interactions()
		if len(cards) != i+1 || cards[i].ToolName != "Write" || !strings.HasPrefix(cards[i].Summary, "persona-config: ") {
			t.Fatalf("%s: cards %+v", file, cards)
		}
	}
}
