// Package uplink is what a supervisor Agent's work puts in front of the people above it, apart from the Agent's own
// words: the facts of a completion card the hub builds from the ledger, the optional on_done switch of a plan task, and
// the bounded record of what a supervisor Agent did about a to-do without telling anyone. It is pure: the root reads the
// to-do, the ledger and the delivery facts, and posts the card.
package uplink

// OnDoneWake is the one value of a plan task's on_done: the acceptance delivers one supervision message to the
// conversation above, so that it can go on with what it planned.
const OnDoneWake = "wake"

// Who accepted a to-do.
const (
	BySupervisor = "supervisor" // its supervisor Agent
	ByHub        = "hub"        // the hub's own checks
	ByRollUp     = "rollup"     // the hub, when every piece of the request was finished
	ByMain       = "main"       // the conversation that supervises it (the main conversation)
)

// Facts are what the hub knows of a request when its supervisor Agent or the hub accepted it.
type Facts struct {
	Criteria []Criterion
	PR       string // its pull request ("" when it has none)
	PRState  string // merged, open or closed; "" when not known
	Members  []Member
	Pieces   []Piece
	By       string // BySupervisor, ByHub or ByMain
	Agent    string // the supervisor Agent's session, short
}

// Criterion is one done_when with how it ended: State is met, not_met or pending; By is who recorded it as the ledger
// has it (agent:..., supervisor:..., hub, judge).
type Criterion struct{ Text, State, Evidence, By string }

// Member is an Agent that worked on the request, with its part when it had one.
type Member struct{ Title, Agent, Machine string }

// Piece is a part_of piece of the request and how it ended (Verdict: accepted, cancelled or open).
type Piece struct{ Title, Verdict string }
