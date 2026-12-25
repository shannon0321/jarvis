package node

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
)

// visualizationHTML reads one visualization item's HTML fragment. The marker's path is only trusted inside this Codex
// home's visualizations tree, under the directory of the session that owns the item, so a marker cannot reach
// arbitrary node files.
func (n *Node) visualizationHTML(sessionID, itemID string) (string, error) {
	f, err := n.file(sessionID)
	if err != nil {
		return "", n.readErr(sessionID, err)
	}
	n.refresh(sessionID, f)
	it, err := f.Full(itemID)
	if err != nil {
		return "", fmt.Errorf("session %s: %w", sessionID, err)
	}
	if it.Visualization == nil {
		return "", fmt.Errorf("no visualization %s in session %s", itemID, sessionID)
	}
	home := n.codexHome()
	return sessions.ReadVisualization(home, it.Visualization.Path, sessionID, func() string {
		return mainThread(home, sessionID)
	})
}
