package conversation

import (
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// assistant.main_compact_window (#7314): the main conversation is compacted at about this many tokens instead of its
// model's whole window. It runs all day, so every turn re-reads its context and a start after the prompt cache expired
// rewrites all of it; on a 1M model it was compacted only at 750K when idle, or near 1M by Claude Code. The manager
// sends the window with the main conversation's starts and messages next to is_main; the node applies it only there,
// and only on a managed launcher whose declared window is larger (node/assistant_compaction_policy.go capMain). Every
// other conversation and every Agent keeps its launcher's window.
const (
	defaultMainCompactWindow = assistantwire.DefaultMainCompactWindow
	// minMainCompactWindow: the main conversation's fixed part (instructions, tools, the snapshot) is tens of thousands of
	// tokens and Claude Code compacts about 33K short of the window, so a smaller window would compact every few turns.
	minMainCompactWindow = 100_000
	// maxMainCompactWindow only catches a mistyped number: a window at or above the model's changes nothing.
	maxMainCompactWindow = 10_000_000
)

func ValidMainWindow(w int) bool {
	return w == 0 || w >= minMainCompactWindow && w <= maxMainCompactWindow
}

// MainWindow is the window in effect: the saved one, else defaultMainCompactWindow; 0 follows the launcher.
func MainWindow(w *int) int {
	if w != nil && ValidMainWindow(*w) {
		return *w
	}
	return defaultMainCompactWindow
}

func ParseMainWindow(raw json.RawMessage) (int, error) {
	var n *int // null is refused, not read as 0: that would turn the cap off
	if err := json.Unmarshal(raw, &n); err != nil || n == nil || !ValidMainWindow(*n) {
		return 0, errors.New("value must be 0 (follow the launcher) or a whole number of tokens, 100000–10000000")
	}
	return *n, nil
}

func IdlePolicy(release *int) assistantwire.IdleCompaction {
	if release != nil && *release >= assistantwire.MinReleaseMinutes && *release <= assistantwire.MaxReleaseMinutes {
		return assistantwire.IdleCompaction{ReleaseMinutes: *release}
	}
	return assistantwire.IdleCompaction{}
}
