// Package sessionstream restores complete snapshots at the manager's legacy event boundary.
package sessionstream

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Text map[string]*strings.Builder

// Apply accepts patches on one ordered node connection. Only the final fragment is published.
func (streams Text) Apply(id string, p proto.TextPatch) (string, bool) {
	b := streams[id]
	if p.Offset == 0 {
		b = &strings.Builder{}
		streams[id] = b
	}
	if b == nil || b.Len() != p.Offset || len(p.Text) > proto.TextPartBytes || p.Offset > nodeproto.RPCReadLimit-len(p.Text) {
		delete(streams, id)
		return "", false
	}
	b.WriteString(p.Text)
	if p.More {
		return "", false
	}
	if b.Len() == 0 {
		delete(streams, id)
	}
	return b.String(), true
}
