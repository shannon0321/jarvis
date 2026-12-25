package assistant

import (
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A call in Antigravity's spelling of a Persona tool (mcp_persona_<tool>), as a node's MCP server of an older build
// passes it on, runs the tool it names; an unknown name in that spelling fails with the one unknown-tool message.
func TestAToolCallInAntigravitysSpellingRunsTheToolItNames(t *testing.T) {
	s, d, _, _ := privacyService(t)
	d.setSessions("server", []proto.Session{{SessionID: "main", Cwd: "/home/u/.persona/assistant"}})
	plain := privacyCall(t, s, "server", "main", "list_followups", true)
	spelled := privacyCall(t, s, "server", "main", "mcp_persona_list_followups", true)
	if plain.IsError || !reflect.DeepEqual(plain, spelled) {
		t.Fatalf("spelled call = %+v, want the plain call's %+v", spelled, plain)
	}
	unknown := privacyCall(t, s, "server", "main", "mcp_persona_nope", true)
	if !unknown.IsError || len(unknown.Content) != 1 || unknown.Content[0].Text != toolreg.Unknown("nope").Error() {
		t.Fatalf("unknown spelled call = %+v", unknown)
	}
}
