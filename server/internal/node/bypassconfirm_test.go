package node

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// bypassConfirm is Claude Code 2.1.322's Bypass Permissions confirmation as a fresh 160×50 pane shows it: the cursor
// on "No, exit", blank rows under it.
func bypassConfirm(t *testing.T) string {
	return screenFixture(t, "claude-2.1.322-bypass-confirm-160.txt")
}

// startInBypassPane makes herdr open pane w1:p2 for a start into workspace w1, with a claude whose screen is first
// the Bypass Permissions confirmation and, after any keys, its empty input box.
func startInBypassPane(t *testing.T, f *fakeHerdr) {
	f.reply("tab.create", map[string]any{"tab": map[string]any{"tab_id": "w1:t2"}, "root_pane": map[string]any{"pane_id": "w1:p2"}})
	startHerdr(f, "w1:p2", proto.StatusIdle)
	f.screenSteps("w1:p2", isKeys(), bypassConfirm(t), screenFixture(t, "claude-2.1.312-empty-162.txt"))
}

// A start that did not ask for bypass (no mode chosen: the launcher's own flag shows the confirmation) never gets it
// accepted: nothing is pressed, and the start says what to do (#3294).
func TestStartWithoutBypassLeavesTheConfirmationToThePerson(t *testing.T) {
	for _, mode := range []string{"", "default", "plan"} {
		t.Run("mode="+mode, func(t *testing.T) {
			n, f, home := herdrNode(t)
			cwd := mkdir(t, filepath.Join(home, "proj"))
			startInBypassPane(t, f)
			params := map[string]any{"cwd": cwd, "workspace_id": "w1", "prompt": "fix the build"}
			if mode != "" {
				params["permission_mode"] = mode
			}
			_, err := request(t, n, "session.start", params)
			if err == nil || !strings.Contains(err.Error(), "Bypass Permissions confirmation") {
				t.Fatalf("err %v", err)
			}
			if got := f.trace("pane.send_keys", "agent.prompt"); len(got) != 0 {
				t.Errorf("pressed or typed: %v", got)
			}
		})
	}
}
