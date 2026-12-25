package inboxconsumers

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// flowWindow is how far back the flow counts arrivals.
const flowWindow = 24 * time.Hour

// An item's bucket, by precedence: the highest any of its deliveries says.
type bucket int

const (
	unrouted bucket = iota
	delivered
	muted
	waiting
	attention
)

func bucketOf(r db.InboxDelivery) bucket {
	switch {
	case r.State == assistantwire.InboxDeliveryFailed || r.State == assistantwire.InboxDeliveryUncertain:
		return attention
	case r.State == assistantwire.InboxDeliveryPending || r.State == assistantwire.InboxDeliveryRunning:
		return waiting
	case r.Reason == assistantwire.InboxReasonGateArchived:
		return muted
	case r.State == assistantwire.InboxDeliveryDelivered && r.Reason != assistantwire.InboxReasonGateRetiered:
		return delivered
	}
	return unrouted
}

// Flow counts the items that took something in within the last day, each in exactly one bucket, by what the ledger
// says of the version it holds now.
func (d *Domain) Flow(ctx context.Context) (assistantwire.InboxFlowSnapshot, error) {
	since := d.deps.Clock.Now().Add(-flowWindow).UTC()
	arrivals, err := d.deps.Book.RecentArrivals(ctx, since)
	if err != nil {
		return assistantwire.InboxFlowSnapshot{}, err
	}
	var rows []db.InboxDelivery
	if st := d.deps.Store(); st != nil {
		if rows, err = st.InboxDeliveriesOf(ctx, slices.Collect(maps.Keys(arrivals))); err != nil {
			return assistantwire.InboxFlowSnapshot{}, err
		}
	}
	of := make(map[string]bucket, len(arrivals))
	for _, r := range rows {
		if r.Version == arrivals[r.ItemID] {
			of[r.ItemID] = max(of[r.ItemID], bucketOf(r))
		}
	}
	var n [attention + 1]int
	for id := range arrivals {
		n[of[id]]++
	}
	return assistantwire.InboxFlowSnapshot{Since: since, Received: len(arrivals), Muted: n[muted], Waiting: n[waiting],
		Delivered: n[delivered], Attention: n[attention], Unrouted: n[unrouted]}, nil
}

// Runs are a rule's latest deliveries, newest first.
func (d *Domain) Runs(ctx context.Context, ruleID string, limit int) (assistantwire.InboxFlowRuns, error) {
	out := assistantwire.InboxFlowRuns{Runs: []assistantwire.InboxDeliverySummary{}}
	st := d.deps.Store()
	if st == nil {
		return out, nil
	}
	rows, err := st.InboxRuleDeliveries(ctx, ruleID, limit)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Runs = append(out.Runs, assistantwire.InboxDeliverySummary{RuleID: r.RuleID, ItemID: r.ItemID, Version: r.Version,
			RunID: r.RunID, State: r.State, Reason: r.Reason, Outcome: r.Outcome, Ref: r.OutcomeRef, Error: r.Error,
			NotBefore: r.NotBefore, CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt})
	}
	return out, nil
}
