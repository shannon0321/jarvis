package hub

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCodexPushTitles(t *testing.T) {
	q := interactionPayload(proto.Interaction{Kind: proto.IxQuestion, Agent: "codex", Questions: []proto.Question{{Question: "Which color?"}}}, "server")
	if q["title"] != "Codex 在问你" || q["body"] != "Which color?" {
		t.Errorf("%v", q)
	}
}

func TestPaseoPushTitles(t *testing.T) {
	for _, tc := range []struct{ label, title string }{
		{"Team relay", "Team relay 需要你授权"},
		{"", "需要你授权"},
	} {
		p := interactionPayload(proto.Interaction{Kind: proto.IxPermission, Agent: "paseo", AgentLabel: tc.label}, "server")
		if got := p["title"]; got != tc.title {
			t.Errorf("label %q: got title %q, want %q", tc.label, got, tc.title)
		}
	}
}
