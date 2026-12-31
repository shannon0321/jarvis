// Package inboxconsumers is what handles an Inbox item's new version: it plans the version's declarative filing and
// deliveries, which the Inbox writes in the item's own transaction, plans what the open to-dos are owed (bound_todo),
// runs the deliveries that wait, sends the items the owner sends to the main conversation, and reads the ledger back as
// the owner's flow.
package inboxconsumers

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Store is the delivery ledger (satisfied by *managerstore.Store).
type Store interface {
	InboxAgent(context.Context, string, string) (string, error)
	BindInboxAgent(context.Context, string, string, string, string) error
	AddressInboxBatch(context.Context, string, string, []string) error
	InboxDeliveriesOf(ctx context.Context, itemIDs []string) ([]managerstore.InboxDelivery, error)
	InboxRuleDeliveries(ctx context.Context, ruleID string, limit int) ([]managerstore.InboxDelivery, error)
	AddInboxDelivery(ctx context.Context, r managerstore.InboxDelivery) (managerstore.InboxDelivery, error)
	ClaimInboxBatch(ctx context.Context, rules []managerstore.InboxBatchRule, maxRunning int, now, lease time.Time, runID string) ([]managerstore.InboxDelivery, error)
	SettleInboxBatch(ctx context.Context, rows []managerstore.InboxDelivery, breaker int) error
	ExpireInboxDeliveries(ctx context.Context, now time.Time, breaker int) (int64, error)
	RetryInboxRun(ctx context.Context, runID string, now time.Time) ([]managerstore.InboxDelivery, error)
	NextInboxDelivery(ctx context.Context) (time.Time, bool, error)
	InboxPausedRules(ctx context.Context) (int, error)
	SetInboxRulePaused(ctx context.Context, rule string, paused bool, now time.Time) error
}

var _ Store = (*managerstore.Store)(nil)

// Book is what the consumers read of the Inbox.
type Book interface {
	// RecentArrivals is the version of each item that took something in since.
	RecentArrivals(ctx context.Context, since time.Time) (map[string]string, error)
	// Event reads the first alert of a folded version, otherwise the current item; ok is false when there is no such item.
	Event(ctx context.Context, id, version string) (ev assistantwire.InboxEvent, ok bool, err error)
	// BoundItems are the open items bound_todo reads, all of them or those named, and the owner's own mail addresses.
	BoundItems(ctx context.Context, ids ...string) (items []assistantwire.InboxBoundItem, ownMail []string, err error)
	// Sent notes on an item what became of a version sent to a to-do, and links an item with none to that to-do. It
	// reports whether the note changed.
	Sent(ctx context.Context, itemID string, sent assistantwire.InboxTodoForward) bool
}

// Agents sends items to conversations.
type Agents interface {
	MainHandingOver(context.Context) bool
	// Deliver sends req's item to to, once under req.RunID (the node keeps one run_id from going twice), and says
	// where it went. uncertain: it may have arrived although err; a Refused err: nothing went and no retry would.
	Deliver(ctx context.Context, to AgentTarget, req AgentDeliveryRequest) (ref string, uncertain bool, err error)
}

// The targets: the main conversation, a to-do's bound agent, and the conversation that supervises a to-do, which takes
// what its agent could not.
const (
	TargetMain       = "main"
	TargetAgent      = "agent"
	TargetBoundTodo  = "bound_todo"
	TargetSupervisor = "supervisor"
)

// AgentTarget is where a delivery goes: the to-do TodoID's agent Conversation, resumed first when Stopped, or its
// supervisor. The main conversation needs neither.
type AgentTarget struct {
	Kind         string
	TodoID       string
	Conversation proto.Session
	Stopped      bool
}

// AgentDeliveryRequest is what a delivery takes: the run it is, and the item.
type AgentDeliveryRequest struct {
	RunID string
	Event assistantwire.InboxEvent
	Batch *assistantwire.InboxInvocationPayload // nil for the owner's single-item send
	// Text is bound_todo's message, and URL the pull request or issue it is about.
	Text, URL string
}

// Refused is a delivery that did not go and would not go again.
type Refused struct{ Err error }

func (r Refused) Error() string { return r.Err.Error() }
func (r Refused) Unwrap() error { return r.Err }

// Rules are the owner's lifecycle hooks as the consumers read them.
type Rules interface {
	// Gate is what the InboxReceived rules decide of in, and the deciding rule's id, "" when none decides. It reads the
	// compiled rules alone, no file, store or handler, so it may run under the Inbox's lock.
	Gate(in hookwire.Invocation, cooling func(string, time.Duration) bool) (hookwire.Decision, string)
	MatchObserve(in hookwire.Invocation) []hookwire.RuleConfig
	InboxObserveRules() []hookwire.RuleConfig
	Execute(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation) (hookwire.Decision, error)
	// Refresh compiles the rules again if they moved. It may read files and the store, so it runs under no lock.
	Refresh()
}

// noRules decide nothing: a manager without lifecycle hooks.
type noRules struct{}

func (noRules) Gate(hookwire.Invocation, func(string, time.Duration) bool) (hookwire.Decision, string) {
	return hookwire.Decision{Action: hookwire.Pass}, ""
}

func (noRules) Refresh()                                               {}
func (noRules) MatchObserve(hookwire.Invocation) []hookwire.RuleConfig { return nil }
func (noRules) InboxObserveRules() []hookwire.RuleConfig               { return nil }
func (noRules) Execute(context.Context, hookwire.RuleConfig, hookwire.Invocation) (hookwire.Decision, error) {
	panic("no Inbox observe rule to execute")
}

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type Dependencies struct {
	Store       func() Store // nil without a database: nothing is in the ledger
	Book        Book
	Agents      Agents
	Specialists Specialists
	Rules       Rules // nil: none
	Clock       Clock
	Logf        func(string, ...any)
	NextCron    func(expr string, after time.Time) (time.Time, error)
	Handle      func(context.Context, string, string) error
	Changed     func(context.Context)
	Todos       Todos                           // nil: bound_todo sends nothing
	Lang        func(context.Context) i18n.Lang // the owner's language, for a delivery's outcome line
}

type Domain struct {
	deps    Dependencies
	kick    chan struct{}
	sends   sync.WaitGroup
	running atomic.Int32
}

func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() Store { return nil }
	}
	if deps.Logf == nil {
		deps.Logf = func(string, ...any) {}
	}
	if deps.Rules == nil {
		deps.Rules = noRules{}
	}
	return &Domain{deps: deps, kick: make(chan struct{}, 1)}
}
