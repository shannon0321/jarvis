package assistant

import (
	"regexp"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// pausedLedgerMove is the store of a test that holds the first ledger write that names a supervisor Agent: the moment
// of attachSupervisor between linkPlanAgent (the Agent's row exists) and giveToSupervisor (the ledger names it).
type pausedLedgerMove struct {
	*managerstore.Store
	s       *Service
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

// While the hub attaches the supervisor Agent of a request (its row exists, its ledger move has not happened), the
// signals of the request's pieces are held like those before the row existed: nothing reaches the main conversation, and
// each signal reaches the supervisor Agent once the attach ends (an estimate and a question for the request's own
// to-do; a to-do that waits for review has no estimate due, so the review is raised for the piece).

var toldRe = regexp.MustCompile(`\((todo_\w+), signals?=([a-z_, ]+), link /todos/\w+\)`)
