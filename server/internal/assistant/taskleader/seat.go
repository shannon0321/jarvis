package taskleader

import "fmt"

// Choice is who the owner or the main conversation chose to supervise a to-do (todos.supervisor_choice).
type Choice string

const (
	Follow  Choice = ""      // whoever supervises the to-do it is a part of, else its conversation
	ByAgent Choice = "agent" // a supervisor Agent, which its parts share
	ByMain  Choice = "main"  // its conversation
)

// ReadChoice is a choice as todo_update and the API give it: agent, main, or parent (also "") to follow.
func ReadChoice(s string) (Choice, error) {
	switch c := Choice(s); c {
	case Follow, ByAgent, ByMain:
		return c, nil
	case "parent":
		return Follow, nil
	}
	return Follow, fmt.Errorf("supervisor is agent, main or parent, not %q", s)
}

// Seat is the to-do whose supervisor Agent is to supervise to-do id, "" for its conversation. request is the open to-do
// it is a part of, "" for none: a closed one supervises nothing.
func Seat(id string, own Choice, request string, requests Choice) string {
	return SeatChain([]SeatChoice{{id, own}, {request, requests}})
}

type SeatChoice struct {
	ID     string
	Choice Choice
}

// SeatChain reads open to-dos from self to root. The nearest choice wins.
func SeatChain(chain []SeatChoice) string {
	for _, step := range chain {
		switch step.Choice {
		case ByAgent:
			return step.ID
		case Follow:
			continue
		default:
			return ""
		}
	}
	return ""
}

// SeatedFrom is how many parts of a request are open at once when it gets a supervisor Agent without anybody choosing
// one: from then on each of them would wake its conversation.
const SeatedFrom = 4

// Acceptance is what decides who closes a to-do its supervisor Agent accepted.
type Acceptance struct {
	Part     bool     // it is a part of the to-do the Agent sits on: not that to-do, nor one that stands alone
	Effects  []string // the irreversible actions it declared
	Unread   bool     // what it, or a to-do its close would let start, declared could not be read
	Releases []string // the to-dos its close would let start that declared one
	Owner    bool     // a decision of the owner's about it is open, or the owner checks it themselves
}

// AgentCloses: the supervisor Agent's acceptance closes the to-do. Main closes every other one, on the evidence the
// Agent submitted: a request as a whole, and whatever an irreversible action or a decision of the owner's hangs on.
func (a Acceptance) AgentCloses() bool {
	return a.Part && len(a.Effects) == 0 && !a.Unread && len(a.Releases) == 0 && !a.Owner
}
