package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestSelfSettingsToolOnlyForAssistant(t *testing.T) {
	h := newTestHub(t)
	connectAssistant(t, h)
	for _, tool := range h.mcpTools(false) {
		if tool.Name == "persona_settings" {
			t.Fatal("ordinary agent gets self settings")
		}
	}
	found := false
	for _, tool := range h.mcpTools(true) {
		found = found || tool.Name == "persona_settings"
	}
	if !found || !h.isAssistantTool(context.Background(), "persona_settings") {
		t.Fatal("assistant lacks self settings")
	}
	// The list is the assistant's: its own settings and the hub's (settings.list), by domain; a prefix lists the keys.
	list := func(args string) string {
		res := h.asst().Tool(context.Background(), assistantwire.ToolCall{Name: "persona_settings", Arguments: json.RawMessage(args)})
		if res.IsError {
			t.Fatalf("list %s: %q", args, res.Content[0].Text)
		}
		return res.Content[0].Text
	}
	// The inbox's rules and the mail accounts are the manager's settings (extmgr), not connected here.
	if out := list(`{}`); !strings.Contains(out, "- assistant: ") || !strings.Contains(out, "- hub: ") || strings.Contains(out, "- mail") {
		t.Fatalf("list: %q", out)
	}
	if out := list(`{"action":"list","prefix":"assistant."}`); !strings.Contains(out, "assistant.notes get,set") {
		t.Fatalf("list assistant.: %q", out)
	}
	if out := list(`{"action":"list","prefix":"inbox."}`); strings.Contains(out, "inbox.rules") {
		t.Fatalf("list inbox.: %q", out)
	}
}
