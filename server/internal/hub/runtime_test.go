package hub

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A runtime's card is pushed under its own name: its label, else the agent it names.
func TestRuntimePushTitle(t *testing.T) {
	for _, c := range []struct{ agent, label, title string }{
		{"acme", "Acme", "Acme 需要你授权"}, // i18n-ignore: the hub's zh-Hans push text
		{"rt", "rt", "rt 需要你授权"},       // i18n-ignore: the hub's zh-Hans push text
	} {
		p := interactionPayload(proto.Interaction{Kind: proto.IxPermission, Agent: c.agent, AgentLabel: c.label, Summary: "echo hi"}, "server")
		alert := p
		if alert["title"] != c.title {
			t.Errorf("%s: %v", c.agent, alert)
		}
	}
}
