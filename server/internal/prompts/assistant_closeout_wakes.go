package prompts

// ParentCloseoutChild summarizes one completed child for a parent closeout wake.
type ParentCloseoutChild struct {
	ID        string
	Title     string
	Cancelled bool
	PRs       []string
	Held      string // how far its work went out when that is short of live ("" when live or nothing to ship)
}

// ParentCloseoutWake describes the finished pieces for the parent owner.
type ParentCloseoutWake struct {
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
