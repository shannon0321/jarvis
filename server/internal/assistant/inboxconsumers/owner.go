package inboxconsumers

import (
	"context"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// What the owner asks of the consumers: an item sent to the main conversation, and a failed or uncertain run sent
// again.

var (
	errNoItem  = errors.New("no such inbox item")
	errNoRun   = errors.New("no such delivery run")
	errNoStore = errors.New("the delivery ledger is not available")
)

// Send is the owner's "Send to Main": what the item holds now goes to the main conversation once. Asked again, it
// answers the row that version already has.
func (d *Domain) Send(ctx context.Context, itemID string) (assistantwire.InboxDeliverySummary, error) {
	st := d.deps.Store()
	if st == nil {
		return assistantwire.InboxDeliverySummary{}, errNoStore
	}
	ev, ok, err := d.deps.Book.Event(ctx, itemID)
	if err != nil {
		return assistantwire.InboxDeliverySummary{}, err
	}
	if !ok {
		return assistantwire.InboxDeliverySummary{}, errNoItem
	}
	now := d.deps.Clock.Now().UTC()
	r, err := st.AddInboxDelivery(ctx, db.InboxDelivery{RuleID: assistantwire.InboxRuleOwnerSend, ItemID: ev.ItemID,
		Version: ev.Version, Source: ev.Source, AdapterID: ev.AdapterID, BatchKey: ev.ThreadKey,
		Trust: assistantwire.TrustExternalUntrusted, State: assistantwire.InboxDeliveryPending,
		NotBefore: now, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return assistantwire.InboxDeliverySummary{}, err
	}
	d.Signal()
	return summary(r), nil
}

// Retry sends a failed or uncertain run again under the same run_id, which the node keeps from going twice while it
// remembers it. A run with nothing failed or uncertain is answered as it is.
func (d *Domain) Retry(ctx context.Context, runID string) (assistantwire.InboxFlowRuns, error) {
	st := d.deps.Store()
	if st == nil {
		return assistantwire.InboxFlowRuns{}, errNoStore
	}
	rows, err := st.RetryInboxRun(ctx, runID, d.deps.Clock.Now().UTC())
	if err != nil {
		return assistantwire.InboxFlowRuns{}, err
	}
	if len(rows) == 0 {
		return assistantwire.InboxFlowRuns{}, errNoRun
	}
	d.Signal()
	return assistantwire.InboxFlowRuns{Runs: summaries(rows)}, nil
}
