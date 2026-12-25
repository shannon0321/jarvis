package terminal

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
)

// scrolledUpRE is Claude Code's pill while its fullscreen transcript is scrolled away from the end (2.1.311 to
// 2.1.321): "Jump to bottom" or "N new messages", the key that scrolls back where it names one ("(ctrl+End)"; on macOS
// "(click)" or ": fn+↓ to scroll"), then ↓.
var scrolledUpRE = lazyre.New(`(?i)(?:\bjump to bottom|\b\d+ new messages?)(?: \(([^)\n]*)\))?[^\n]*?↓`)

// scrollToBottom is Claude Code's own scroll:bottom, ctrl+End, bound on every platform, pressed when the pill names
// no key.
var scrollToBottom = []string{"ctrl+end"}

// ScrolledUp: the screen is a fullscreen Claude Code scrolled up, showing older lines rather than the end where a
// queued message and its hint are (#4537), and the keys that bring the end back.
func ScrolledUp(screen string) ([]string, bool) {
	m := scrolledUpRE.FindStringSubmatch(screen)
	if m == nil {
		return nil, false
	}
	if keys := harness.StrokeKeys(strings.Fields(m[1])); keys != nil {
		return keys, true
	}
	return scrollToBottom, true
}
