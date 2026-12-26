package inboxconsumers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// ownRules are the rules this build can send for; the rows of others wait for a build that can.
var ownRules = []string{assistantwire.InboxRuleDeliverToMain, assistantwire.InboxRuleOwnerSend}

// Run sends what is due until ctx ends, woken by Signal, else by the next row's time. It returns once every send it
// started has been recorded.
func (d *Domain) Run(ctx context.Context) {
	defer d.Wait()
	for {
		wait := d.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-d.kick:
		case <-d.deps.Clock.After(wait):
		}
	}
}

// Signal wakes Run: a row was added or put back to pending, or a send ended.
func (d *Domain) Signal() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// Delivering reports whether a send is under way, which an update of the manager waits for.
func (d *Domain) Delivering() bool { return d.running.Load() > 0 }

// Wait returns once every send started is recorded.
func (d *Domain) Wait() { d.sends.Wait() }

// Step ends the leases that ran out, starts every send that is due and there is room for, and says how long until
// there may be more to do. A send outlives ctx: it is recorded even as Run stops.
func (d *Domain) Step(ctx context.Context) time.Duration {
	d.deps.Rules.Refresh() // off every lock: the ingest paths read the compiled rules alone
	st := d.deps.Store()
	if st == nil {
		return tick
	}
	now := d.deps.Clock.Now()
	if _, err := st.ExpireInboxDeliveries(ctx, now); err != nil && ctx.Err() == nil {
		d.deps.Logf("inbox: end the leases of deliveries: %v", err)
	}
	for ctx.Err() == nil && d.running.Load() < maxRunning {
		r, ok, err := st.ClaimInboxDelivery(ctx, ownRules, maxRunningPerRule, now, now.Add(lease), newRunID())
		if err != nil {
			d.deps.Logf("inbox: claim a delivery: %v", err)
		}
		if !ok {
			break
		}
		d.running.Add(1)
		d.sends.Add(1)
		go func() {
			defer d.sends.Done()
			defer d.Signal() // there is room again
			defer d.running.Add(-1)
			d.send(context.WithoutCancel(ctx), r)
		}()
	}
	next, ok, err := st.NextInboxDelivery(ctx)
	if wait := next.Sub(now); err == nil && ok && wait > 0 && wait < tick {
		return wait
	}
	return tick // a row due now waits for a send to end, which signals
}

// send makes one attempt of the claimed row r and records how it ended.
func (d *Domain) send(ctx context.Context, r db.InboxDelivery) {
	st := d.deps.Store()
	sending, cancel := context.WithTimeout(ctx, sendWait)
	defer cancel()
	after := d.attempt(sending, r)
	record, done := context.WithTimeout(ctx, recordWait)
	defer done()
	if err := st.SettleInboxDelivery(record, after); err != nil {
		d.deps.Logf("inbox: record the delivery of %s: %v", r.ItemID, err)
	}
}

// attempt sends what the row's item holds now to the main conversation, once under the row's run_id, and is the row as
// that left it. An item deleted meanwhile has nothing to send.
func (d *Domain) attempt(ctx context.Context, r db.InboxDelivery) db.InboxDelivery {
	ev, ok, err := d.deps.Book.Event(ctx, r.ItemID)
	switch {
	case err != nil:
		return ended(r, d.deps.Clock.Now(), "", false, err)
	case !ok:
		gone := ended(r, d.deps.Clock.Now(), "", false, nil)
		gone.State, gone.Reason = assistantwire.InboxDeliverySkipped, assistantwire.InboxReasonFiled
		return gone
	}
	ev.Text = textfmt.Clip(ev.Text, maxTextRunes)
	ref, uncertain, err := d.deps.Agents.Deliver(ctx, AgentTarget{Kind: TargetMain}, AgentDeliveryRequest{RunID: r.RunID, Event: ev})
	return ended(r, d.deps.Clock.Now(), ref, uncertain, err)
}

// ended is r once its attempt ended: delivered; uncertain when it may have arrived, never sent again by itself; failed
// when refused or out of attempts; else pending again after a wait. A refusal's words are the owner's (Outcome); any
// other error is detail.
func ended(r db.InboxDelivery, now time.Time, ref string, uncertain bool, err error) db.InboxDelivery {
	now = now.UTC()
	r.UpdatedAt, r.FinishedAt, r.Error, r.Outcome, r.OutcomeRef, r.LeaseUntil = now, &now, "", "", "", nil
	if err != nil {
		r.Error = textfmt.Clip(textfmt.OneLine(err.Error()), maxErrorRunes)
	}
	var refused Refused
	switch {
	case err == nil:
		r.State, r.OutcomeRef = assistantwire.InboxDeliveryDelivered, ref
	case uncertain:
		r.State = assistantwire.InboxDeliveryUncertain
	case !errors.As(err, &refused) && r.Attempts <= len(retryAfter):
		r.State, r.NotBefore, r.FinishedAt = assistantwire.InboxDeliveryPending, now.Add(retryAfter[r.Attempts-1]), nil
	default:
		r.State = assistantwire.InboxDeliveryFailed
		if errors.As(err, &refused) {
			r.Outcome = r.Error
		}
	}
	return r
}

// newRunID names a row's sends: the node keeps one run_id from going twice.
func newRunID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "inbox-run-" + hex.EncodeToString(b)
}
