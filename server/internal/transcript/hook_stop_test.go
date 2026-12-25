package transcript

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A turn hooks kept going to their limit says so in the chat, in every language; other hook messages stay out of it.
func TestAStopAtTheHookLimitIsShown(t *testing.T) {
	var m Meta
	items := func(event, content string) []proto.Item {
		raw, _ := json.Marshal(map[string]any{"type": "attachment", "uuid": "h1", "timestamp": "2026-01-02T00:00:00Z",
			"attachment": map[string]string{"type": "hook_system_message", "hookEvent": event, "content": content}})
		return ParseLine(1, raw, &m)
	}
	for _, l := range i18n.Langs {
		notice := i18n.T(l, "node-hooks.continue_limit", i18n.Args{"limit": hookwire.ContinueLimit, "rule": "keep-going"})
		got := items("Stop", "noted\n"+notice)
		if len(got) != 1 || got[0].Kind != proto.KindNotice || !strings.Contains(got[0].Text, "keep-going") {
			t.Fatalf("%s: %+v", l, got)
		}
		if got := items("PreToolUse", notice); len(got) != 0 {
			t.Fatalf("%s: another hook's: %+v", l, got)
		}
	}
	if got := items("Stop", "a plugin's note"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}
