package sessionlist

// Facts is what the filters, the counts and the folds read of an item, for a reader that selects rows itself instead
// of asking Query: with the item's Machine, ID and UpdatedAt, the same rows in the same order and the same Counts.
// spec/fixtures/session-rows holds both sides to it. SearchText is left out: q stays the index's.
type Facts struct {
	Project  string `json:"project,omitempty"`
	Group    string `json:"group,omitempty"`
	State    string `json:"state,omitempty"`
	Source   string `json:"source,omitempty"`
	Provider string `json:"provider,omitempty"`
	Pane     string `json:"pane,omitempty"`
	Todo     string `json:"todo,omitempty"`
	// Root is the session the item is folded under (Options.Under selects by it, Options.Roots leaves it out).
	Root string `json:"root,omitempty"`
	// RootsState and RootsWaiting are State and Waiting under Options.Roots; RootsState only when it differs.
	RootsState   string `json:"roots_state,omitempty"`
	Waiting      bool   `json:"waiting,omitempty"`
	RootsWaiting bool   `json:"roots_waiting,omitempty"`
	JustFinished bool   `json:"just_finished,omitempty"`
	Private      bool   `json:"private,omitempty"`
	Hidden       bool   `json:"hidden,omitempty"`
	Assistant    bool   `json:"assistant,omitempty"`
	ChildOnly    bool   `json:"child_only,omitempty"`
	Supervisor   bool   `json:"supervisor,omitempty"`
}

// Facts are v's.
func (v Item) Facts() Facts {
	f := Facts{Project: v.Project, Group: v.Group, State: v.State, Source: v.Source, Provider: v.Provider, Pane: v.PaneSource,
		Todo: v.todo(), Root: v.root(), Waiting: waitingOf(v, false), RootsWaiting: waitingOf(v, true), JustFinished: v.JustFinished,
		Private: v.Private, Hidden: v.HiddenByDirectory, Assistant: v.Assistant, ChildOnly: v.ChildOnly, Supervisor: v.Supervisor}
	if state := stateOf(v, true); state != v.State {
		f.RootsState = state
	}
	return f
}
