package prompts

// TodoAccepted is what an on_done wake says of the to-do that ended: Outcome "cancelled" or "cannot" (closed as
// cannot-do) with the closer's words in Reason, else it was accepted: who accepted it (By: supervisor, hub, or rollup),
// the supervisor Agent's session, its pull request with the state the hub saw, a concise one-sentence Reason summary,
// its TodoID for on-demand lookup, and any pieces.
type TodoAccepted struct {
	Outcome, Reason        string
	By, Agent, PR, PRState string
	TodoID                 string
	HasProofs              bool
	Pieces                 []TodoAcceptedPiece
}

// TodoAcceptedPiece is one piece of the accepted request and how it ended.
type TodoAcceptedPiece struct{ Title, Verdict string }

func RenderTodoAccepted(v TodoAccepted) string { return render("assistant/todo_accepted", v) }
