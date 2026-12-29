package inboxconsumers

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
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

func bucketOf(r managerstore.InboxDelivery) bucket {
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
	rows, err := d.current(ctx, arrivals)
	if err != nil {
		return assistantwire.InboxFlowSnapshot{}, err
	}
	var paused int
	if st := d.deps.Store(); st != nil {
		paused, err = st.InboxPausedRules(ctx)
		if err != nil {
			return assistantwire.InboxFlowSnapshot{}, err
		}
	}
	of := make(map[string]bucket, len(arrivals))
	for _, r := range rows {
		of[r.ItemID] = max(of[r.ItemID], bucketOf(r))
	}
	var n [attention + 1]int
	for id := range arrivals {
		n[of[id]]++
	}
	return assistantwire.InboxFlowSnapshot{Since: since, Received: len(arrivals), Muted: n[muted], Waiting: n[waiting],
		Delivered: n[delivered], Attention: n[attention], Unrouted: n[unrouted], PausedRules: paused}, nil
}

// current are the ledger rows of the version each item of versions holds.
func (d *Domain) current(ctx context.Context, versions map[string]string) ([]managerstore.InboxDelivery, error) {
	st := d.deps.Store()
	if st == nil || len(versions) == 0 {
		return nil, nil
	}
	rows, err := st.InboxDeliveriesOf(ctx, slices.Collect(maps.Keys(versions)))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(r managerstore.InboxDelivery) bool { return r.Version != versions[r.ItemID] }), nil
}

// Deliveries are what handled the version each item holds (versions: item id to version), newest change first.
func (d *Domain) Deliveries(ctx context.Context, versions map[string]string) (map[string][]assistantwire.InboxDeliverySummary, error) {
	rows, err := d.current(ctx, versions)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b managerstore.InboxDelivery) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	out := map[string][]assistantwire.InboxDeliverySummary{}
	for _, r := range rows {
		out[r.ItemID] = append(out[r.ItemID], summary(r))
	}
	return out, nil
}

// Summary is the flow in a line for the Inbox's listing; nil while no rule runs or is paused.
func (d *Domain) Summary(ctx context.Context) (*assistantwire.InboxFlowSummary, error) {
	st := d.deps.Store()
	if st == nil {
		return nil, nil
	}
	paused, err := st.InboxPausedRules(ctx)
	active := max(0, len(d.deps.Rules.InboxObserveRules())-paused)
	if err != nil || active+paused == 0 {
		return nil, err
	}
	flow, err := d.Flow(ctx)
	if err != nil {
		return nil, err
	}
	return &assistantwire.InboxFlowSummary{ActiveRules: active, PausedRules: flow.PausedRules, Attention: flow.Attention}, nil
}

// Runs are a rule's latest deliveries, newest first.
func (d *Domain) Runs(ctx context.Context, ruleID string, limit int) (assistantwire.InboxFlowRuns, error) {
	st := d.deps.Store()
	if st == nil {
		return assistantwire.InboxFlowRuns{Runs: []assistantwire.InboxDeliverySummary{}}, nil
	}
	rows, err := st.InboxRuleDeliveries(ctx, ruleID, limit)
	if err != nil {
		return assistantwire.InboxFlowRuns{}, err
	}
	return assistantwire.InboxFlowRuns{Runs: summaries(rows)}, nil
}

func summaries(rows []managerstore.InboxDelivery) []assistantwire.InboxDeliverySummary {
	out := make([]assistantwire.InboxDeliverySummary, len(rows))
	for i, r := range rows {
		out[i] = summary(r)
	}
	return out
}

func summary(r managerstore.InboxDelivery) assistantwire.InboxDeliverySummary {
	return assistantwire.InboxDeliverySummary{RuleID: r.RuleID, ItemID: r.ItemID, Version: r.Version, RunID: r.RunID,
		State: r.State, Reason: r.Reason, Outcome: r.Outcome, Ref: r.OutcomeRef, Error: r.Error, NotBefore: r.NotBefore,
		CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt, OmittedCount: r.OmittedCount}
}
