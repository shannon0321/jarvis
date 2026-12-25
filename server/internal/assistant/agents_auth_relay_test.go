package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const relayLink = "https://accounts.example.com/oauth/device/verify?flow_id=F&user_code=ABCD-EFGH"

func printedBy(tool, text string) []proto.Item {
	return []proto.Item{
		{ID: "u1", Kind: proto.KindToolUse, ToolUseID: "t1", ToolName: tool},
		{ID: "r1", Kind: proto.KindToolResult, ToolUseID: "t1", Text: text},
	}
}

func TestCommandPrinted(t *testing.T) {
	cut := []proto.Item{
		{ID: "u1", Kind: proto.KindToolUse, ToolUseID: "t1", ToolName: "BashOutput"},
		{ID: "r1", Kind: proto.KindToolResult, ToolUseID: "t1", Text: "…", FullSize: 9000},
	}
	full := func(id string) (string, bool) { return "Open " + relayLink + ". It expires in 10 minutes", id == "r1" }
	if !commandPrinted(cut, relayLink, full) {
		t.Error("a long output a page cut: its whole text is read")
	}
	for text, want := range map[string]bool{
		relayLink:                           true,
		"(" + relayLink + ")":               true,
		relayLink + ", then":                true,
		relayLink + ".":                     true,
		relayLink + "X":                     false,
		relayLink + ".evil":                 false,
		strings.TrimSuffix(relayLink, "GH"): false,
	} {
		if got := commandPrinted(printedBy("Bash", text), relayLink, nil); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
	// Go's encoding/json writes & as \u0026: the whole link is printed, its start before an & is not.
	b, _ := json.Marshal(map[string]string{"url": relayLink})
	if !commandPrinted(printedBy("Bash", string(b)), relayLink, nil) {
		t.Errorf("%s: the link a JSON printer escaped is not found", b)
	}
	if head := strings.Split(relayLink, "&")[0]; commandPrinted(printedBy("Bash", string(b)), head, nil) {
		t.Errorf("%s: %q, the start of a longer link, is taken as printed", b, head)
	}
}

func TestGoldenAuthRelayed(t *testing.T) {
	golden(t, "agent_auth_relayed", renderAuthRelayed("示例 CLI", ""))
	golden(t, "agent_auth_relayed.no_app", renderAuthRelayed("", ""))
}
