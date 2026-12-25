package prompts

// ParentCloseoutChild summarizes one completed child for a parent closeout wake.
type ParentCloseoutChild struct {
	ID    string
	Title string
	PRs   []string
	Held  string // how far its work went out when that is short of live ("" when live or nothing to ship)
}

// ParentCloseoutWake is the localized event-driven closeout guidance emitted when every part_of child
// of an open parent to-do (with no active Agent) has completed (#13100).
type ParentCloseoutWake struct {
	Language string
	Children []ParentCloseoutChild
	Notes    string
	Concern  bool // the parent is a concern: only reporting its outcome to the owner closes it
}

// Held: a child's work went out short of live.
func (w ParentCloseoutWake) Held() bool {
	for _, c := range w.Children {
		if c.Held != "" {
			return true
		}
	}
	return false
}

// RenderParentCloseoutWake renders the localized parent closeout wake text.
func RenderParentCloseoutWake(w ParentCloseoutWake) string {
	return render("assistant/parent_closeout_wake", w)
}
