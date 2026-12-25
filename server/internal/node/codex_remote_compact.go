package node

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The user's /compact to a Codex session Persona drives through its app-server (#10188
// "Sessions on the daemon (app-server route)"). The app-server runs no slash commands: a turn's text is the model's
// input, and the TUI runs its own commands before it calls the app-server. Sent as a turn, /compact was answered by
// the model as words. It goes as thread/compact/start instead, the call the TUI's /compact makes and the assistant's
// own compaction uses (assistant_compact.go): Codex writes the rollout's compacted line and its ContextCompaction item,
// which the session shows as it does a terminal's compaction, and no user message.

// codexCompactCommand: text is Codex's /compact and nothing else, with no photos. A skill would be named in the text,
// so none goes with it either.
func codexCompactCommand(text string, images []proto.Image) bool {
	return len(images) == 0 && strings.TrimSpace(text) == "/compact"
}

// compactCodex compacts the thread of session id, which its app-server runs and Persona has joined, while no turn runs
// in it. Codex's compaction is a task of its own that takes the place of a running turn instead of waiting for it,
// and the TUI refuses /compact mid-turn too. So a thread the node saw busy is refused, and one it saw idle is read from
// the app-server just before: a turn begun since the node last heard is not cut short. Refused, nothing is sent; it is
// never steered into the turn.
func (n *Node) compactCodex(ctx context.Context, id string) error {
	c, t, err := n.codexOwner(id)
	if err != nil {
		return refusal("codex_read_only", err.Error(), nil)
	}
	if err := c.turns().Compact(ctx, t.nativeTurn()); err != nil {
		return err
	}
	n.logf("codex %s: compacting, as the user asked", short(id))
	n.notifyCodex()
	return nil
}
