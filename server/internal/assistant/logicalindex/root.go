package logicalindex

import (
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Rows reads the cached logical conversations and their index (Cache.Read).
type Rows func() ([]managerstore.LogicalConversation, Index, error)

// Root is the logical conversation that session belongs to under any of a
// computer's physical identities (aliases); nil when none. Even an exact match
// must not hide a conflicting root after devices were absorbed: ambiguity
// fails closed.
func Root(index Index, aliases []string, session string) (*managerstore.LogicalConversation, error) {
	var found *managerstore.LogicalConversation
	for _, alias := range aliases {
		c := index[[2]string{alias, session}]
		if c == nil {
			continue
		}
		if found != nil && (found.MachineID != c.MachineID || found.SessionID != c.SessionID) {
			return nil, managerstore.ErrConversationEpoch
		}
		found = c
	}
	return found, nil
}

// Rooted reports whether a logical conversation is rooted on machine; false
// while the rows cannot be read.
func Rooted(rows Rows, machine string) bool {
	conversations, _, err := rows()
	if err != nil {
		return false
	}
	for i := range conversations {
		if conversations[i].MachineID == machine {
			return true
		}
	}
	return false
}

// ActiveOn is the active segment of the first conversation rooted on machine
// that has one; false when none, or while the rows cannot be read.
func ActiveOn(rows Rows, machine string) (conversationlog.Segment, bool) {
	conversations, _, err := rows()
	if err != nil {
		return conversationlog.Segment{}, false
	}
	for i := range conversations {
		if conversations[i].MachineID == machine {
			if a, ok := conversations[i].Active(); ok {
				return a, true
			}
		}
	}
	return conversationlog.Segment{}, false
}
