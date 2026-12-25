package prompts

// Board is Main's board of open work (assistant/board.md): a model-only block of the [Tasks Watch] kind, one line per
// open to-do (RenderBoardLine), whole or as the changes since the board Base. Revision names the board it brings
// Main to; At is when it was read. More counts the open to-dos past the block's byte budget.
type Board struct {
	Revision, Base, At string
	Lines, Closed      []string
	More               int
}

// BoardLine is one open to-do on the board: its id, who holds its next move (next_actor), its phase and since when,
// its next check, the id of a decision open on it and its stall in a few words. Times are already written; Title is
// already clipped.
type BoardLine struct {
	ID, Actor, Phase, Since, Check, Decision, Stalled, Err, Title string
	Subtask                                                       bool
	Steps                                                         TaskProgress
	WaitingOn, Unblocks                                           []string
}

func RenderBoard(b Board) string { return render("assistant/board", b) }

func RenderBoardLine(l BoardLine) string { return render("assistant/board_line", l) }
