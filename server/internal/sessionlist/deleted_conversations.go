package sessionlist

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Conversation is the Manager's independent tombstone for a Persona chat.
type Conversation struct {
	Hidden  bool      `json:"hidden_segment,omitempty"`
	Machine string    `json:"machine_id"`
	ID      string    `json:"session_id"`
	Space   string    `json:"space,omitempty"`
	At      time.Time `json:"at"`
}

// ProjectConversations preserves the synthetic tombstones that the Hub needs
// to revoke old chat links while withholding any original content.
func ProjectConversations(rows []proto.Session, notes map[string]Conversation, machine string, complete bool,
	lookup func(string) (Conversation, bool), sameMachine func(string, string) bool,
	tombstone func(Conversation) proto.Session,
) []proto.Session {
	if len(notes) == 0 {
		return rows
	}
	kept := rows[:0]
	seen := map[string]bool{}
	for _, row := range rows {
		if note, found := lookup(row.SessionID); found {
			if note.Hidden {
				continue
			}
			note.Machine = machine
			row = tombstone(note)
			seen[note.ID] = true
		}
		kept = append(kept, row)
	}
	if complete {
		var missing []string
		for _, note := range notes {
			if sameMachine(note.Machine, machine) && !seen[note.ID] && !note.Hidden {
				seen[note.ID] = true
				missing = append(missing, note.ID)
			}
		}
		slices.Sort(missing)
		for _, id := range missing {
			if note, ok := lookup(id); ok {
				note.Machine = machine
				kept = append(kept, tombstone(note))
			}
		}
	}
	return kept
}
