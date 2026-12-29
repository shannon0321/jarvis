package membership

import (
	"slices"
	"strings"
)

// Scope says what a supervision signal kind is about.
type Scope int

const (
	// ToDo: the to-do as a whole. One signal of the kind stands for it, whoever works on it; its id is the to-do's and
	// the kind's.
	ToDo Scope = iota
	// Session: one Agent's session. When the to-do has several working members its id carries the session, so the
	// signals of two members live side by side in the queue, in expiry and in merging; a to-do with one member keeps
	// the id it always had.
	Session
)

type entry struct {
	Kind  string
	Scope Scope
}

// scopes is every kind of supervision signal, in the order of the assistant's sig* constants, and what it is about.
// A new kind has to choose here: the table's test lists them all.
var scopes = []entry{
	{"worker_stopped", Session}, {"worker_fault", Session}, {"worker_input", Session},
	{"check_due", ToDo}, {"todo_ready", ToDo}, {"parent_closeout", ToDo}, {"accepted", ToDo}, {"ready_for_main_closeout", ToDo}, {"main_reviewed", ToDo},
	{"delivery_update", ToDo},
}

// Kinds are every kind of supervision signal the table knows.
func Kinds() []string {
	out := make([]string, len(scopes))
	for i, s := range scopes {
		out[i] = s.Kind
	}
	return out
}

// ScopeOf is what a signal of kind is about; false for a kind the table does not know (it is then the to-do's).
func ScopeOf(kind string) (Scope, bool) {
	i := slices.IndexFunc(scopes, func(s entry) bool { return s.Kind == kind })
	if i < 0 {
		return ToDo, false
	}
	return scopes[i].Scope, true
}

// SessionBound says a signal of kind is about one Agent's session.
func SessionBound(kind string) bool {
	s, _ := ScopeOf(kind)
	return s == Session
}

// Separator joins a signal id and the session it is about.
const Separator = "#"

// SignalID is id as a signal of kind about session carries it: with several members the session is part of it, with
// one the id is what it always was, except for a member's estimate_due, which always names its session (the to-do's
// own estimate_due has none and must not share its id). A signal that names no session is the to-do's.
func SignalID(id, kind, session string, several bool) string {
	if session != "" && SessionBound(kind) && several {
		return id + Separator + session
	}
	return id
}

// OfKind says signal id is one of kind about to-do todo, whether or not it names a session: todo|kind, or that
// followed by the separator and a session.
func OfKind(id, todo, kind string) bool {
	base := todo + "|" + kind
	key, _, _ := strings.Cut(id, Separator)
	return key == base || kind == "worker_fault" && key == base+"@origin"
}
