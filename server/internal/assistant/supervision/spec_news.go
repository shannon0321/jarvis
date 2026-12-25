package supervision

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// SpecReader is the reference a conversation or Agent (self) reads and writes a to-do's specification as: the to-do's
// supervisor when that is self as a supervisor Agent (leader), else self.
func SpecReader(supervisor, leader, self string) string {
	if supervisor == leader {
		return supervisor
	}
	return self
}

// ReadSpec records that the supervisor read specification revision rev (seen: the last it read), and reports whether
// that is a later one.
func ReadSpec(seen *int, rev int) bool {
	if rev <= *seen {
		return false
	}
	*seen = rev
	return true
}

func WithSpecEditor(ctx context.Context, ref string) context.Context {
	return todorecord.WithSpecEditor(ctx, ref)
}
func SpecEditor(ctx context.Context) string { return todorecord.SpecEditor(ctx) }
