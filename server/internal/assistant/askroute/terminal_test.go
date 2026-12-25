package askroute

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// A terminal dialog that grants the agent access (a folder trust prompt, Claude Code's Bypass Permissions confirmation)
// reads as ordinary choices but stays with the user: the screen reader marks it, and the supervisor never gets it.
func TestTerminalQuestionLeavesAccessToTheUser(t *testing.T) {
	for _, name := range []string{"claude-2.1.312-trust-162.txt", "claude-2.1.322-bypass-confirm-160.txt"} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("..", "..", "screen", "testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			d := screen.ParseDialog(string(b))
			if d == nil || d.Risk != screen.RiskAccess {
				t.Fatalf("dialog %+v", d)
			}
			if TerminalQuestion(proto.Interaction{Kind: proto.IxScreen, Dialog: d}) {
				t.Fatal("an access confirmation went to the supervisor")
			}
			d.Risk = ""
			if !TerminalQuestion(proto.Interaction{Kind: proto.IxScreen, Dialog: d}) {
				t.Fatal("the same choices without a risk are no terminal question")
			}
		})
	}
}
