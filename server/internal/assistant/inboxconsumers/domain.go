// Package inboxconsumers is what handles an Inbox item's new version: it plans the version's declarative filing and
// deliveries, which the Inbox writes in the item's own transaction, and reads their ledger back as the owner's flow.
package inboxconsumers

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// Store reads the delivery ledger.
type Store interface {
	InboxDeliveriesOf(ctx context.Context, itemIDs []string) ([]db.InboxDelivery, error)
	InboxRuleDeliveries(ctx context.Context, ruleID string, limit int) ([]db.InboxDelivery, error)
}

var _ Store = (*db.DB)(nil)

// Book is what the flow reads of the Inbox.
type Book interface {
	// RecentArrivals is the version of each item that took something in since.
	RecentArrivals(ctx context.Context, since time.Time) (map[string]string, error)
}

type Clock interface{ Now() time.Time }

type Dependencies struct {
	Store func() Store // nil without a database: nothing is in the ledger
	Book  Book
	Clock Clock
}

type Domain struct{ deps Dependencies }

func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() Store { return nil }
	}
	return &Domain{deps: deps}
}
