package inboxconsumers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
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

// RulesChanged applies the stored rules before the next arrival and wakes the runner.
func (d *Domain) RulesChanged() {
	d.deps.Rules.Refresh()
	d.Signal()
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
	if n, err := st.ExpireInboxDeliveries(ctx, now, breakerFailures); err == nil && n > 0 {
		d.changed(ctx)
	} else if err != nil && ctx.Err() == nil {
		d.deps.Logf("inbox: end the leases of deliveries: %v", err)
	}
	rules := map[string]hookwire.RuleConfig{}
	var policies []managerstore.InboxBatchRule
	own := ownRules
	if todos := d.deps.Todos; todos != nil {
		if links, comments := todos.Switches(ctx); links || comments {
			own = append(slices.Clip(own), assistantwire.InboxRuleBoundTodo) // switched off, its rows wait
		}
	}
	// Leave automatic input unclaimed until Main can take it. An owner's Send still goes through.
	holding := d.deps.Agents.MainHandingOver(ctx)
	for _, id := range own {
		if holding && id == assistantwire.InboxRuleDeliverToMain {
			continue
		}
		policies = append(policies, managerstore.InboxBatchRule{ID: id, Concurrent: maxRunningPerRule, MaxBatch: 1})
	}
	for _, rule := range d.deps.Rules.InboxObserveRules() {
		if holding && rule.Handler.Type == hookwire.Agent && rule.Handler.Target.Kind == TargetMain {
			continue
		}
		rules[rule.ID] = rule
		limits := rule.EffectiveLimits()
		p := managerstore.InboxBatchRule{ID: rule.ID, Digest: ruleDigest(rule), Hourly: limits.MaxRunsPerHour,
			Concurrent: limits.MaxConcurrent, MaxBatch: rule.Coalesce.BatchSize(), Agent: rule.Handler.Type == hookwire.Agent}
		if c := rule.Coalesce; c != nil {
			p.Window, p.Cron = c.WindowMS > 0, c.Cron != ""
		}
		policies = append(policies, p)
	}
	for ctx.Err() == nil && d.running.Load() < maxRunning {
		rows, err := st.ClaimInboxBatch(ctx, policies, maxRunning, now, now.Add(lease), newRunID())
		if err != nil {
			d.deps.Logf("inbox: claim a delivery: %v", err)
		}
		if len(rows) == 0 {
			break
		}
		rule := rules[rows[0].RuleID]
		d.running.Add(1)
		d.sends.Add(1)
		go func() {
			defer d.sends.Done()
			defer d.Signal() // there is room again
			defer d.running.Add(-1)
			d.send(context.WithoutCancel(ctx), rows, rule)
		}()
	}
	next, ok, err := st.NextInboxDelivery(ctx)
	if wait := next.Sub(now); err == nil && ok && wait > 0 && wait < tick {
		return wait
	}
	return tick // a row due now waits for a send to end, which signals
}

// send makes one attempt of the claimed batch and records how it ended.
func (d *Domain) send(ctx context.Context, rows []managerstore.InboxDelivery, rule hookwire.RuleConfig) {
	st := d.deps.Store()
	sending, cancel := context.WithTimeout(ctx, sendWait)
	defer cancel()
	bound := rows[0].RuleID == assistantwire.InboxRuleBoundTodo
	switch {
	case bound:
		rows[0] = d.sendBound(sending, rows[0])
	case rule.ID == "":
		rows[0] = d.attempt(sending, rows[0])
	default:
		d.attemptBatch(sending, rows, rule)
	}
	record, done := context.WithTimeout(ctx, recordWait)
	defer done()
	if err := st.SettleInboxBatch(record, rows, breakerFailures); err != nil {
		d.deps.Logf("inbox: record run %s: %v", rows[0].RunID, err)
	} else if rule.ID != "" || bound {
		d.changed(record)
	}
}

func (d *Domain) changed(ctx context.Context) {
	if d.deps.Changed != nil {
		d.deps.Changed(ctx)
	}
}

func (d *Domain) attemptBatch(ctx context.Context, rows []managerstore.InboxDelivery, rule hookwire.RuleConfig) {
	slices.SortFunc(rows, func(a, b managerstore.InboxDelivery) int {
		if n := b.CreatedAt.Compare(a.CreatedAt); n != 0 {
			return n
		}
		return strings.Compare(a.ItemID, b.ItemID)
	})
	first := rows[0]
	batch := assistantwire.InboxInvocationPayload{BatchKey: first.BatchKey, OmittedCount: first.OmittedCount}
	var selected []int
	for i, r := range rows {
		ev, ok, err := d.deps.Book.Event(ctx, r.ItemID, r.Version)
		switch {
		case err != nil:
			now := d.deps.Clock.Now()
			for j, row := range rows {
				rows[j] = ended(row, now, "", false, err)
			}
			return
		case !ok || ev.Version != r.Version || ev.ItemID != r.ItemID:
			rows[i] = ended(r, d.deps.Clock.Now(), "", false, nil)
			rows[i].State, rows[i].Reason = assistantwire.InboxDeliverySkipped, assistantwire.InboxReasonFiled
			if ok {
				rows[i].Reason = assistantwire.InboxReasonSuperseded
			}
		default:
			if t := rule.Handler.Target; t != nil && t.Kind == TargetAgent {
				ev.DeliveryID = ev.Version + ":" + ev.ItemID
			}
			batch.Items = append(batch.Items, ev)
			selected = append(selected, i)
		}
	}
	if len(selected) == 0 {
		return
	}
	raw := boundBatch(&batch)
	var ref, outcome string
	var uncertain bool
	var err error
	switch {
	case utf8.RuneCount(raw) > maxTextRunes:
		err = Refused{Err: errors.New("Inbox batch identifiers exceed the payload limit")}
	case rule.Handler.Type == hookwire.Agent:
		req := AgentDeliveryRequest{RunID: first.RunID, Event: batch.Items[0], Batch: &batch}
		if target := rule.Handler.Target; target.Kind == TargetAgent {
			ref, uncertain, err = d.specialist(ctx, rule.ID, rows[selected[0]].OutcomeRef, *target, req)
		} else {
			ref, uncertain, err = d.deps.Agents.Deliver(ctx, AgentTarget{Kind: TargetMain}, req)
		}
		if err != nil && !uncertain && rule.Coalesce != nil && rule.Coalesce.Cron != "" {
			err = Refused{Err: err} // the next cron tick owns the next automatic agent wake
		}
	default:
		answer, execErr := d.deps.Rules.Execute(ctx, rule, hookwire.Invocation{Plane: hookwire.Manager,
			Event: hookwire.InboxReceived, InvocationID: first.RunID, Payload: raw,
			Causal: hookwire.CausalContext{RootID: first.RunID, DispatchGen: 1, Trust: hookwire.TrustInternal}})
		outcome, err = answer.Reason, execErr
		if err == nil && answer.Action == hookwire.Deny {
			if outcome == "" {
				outcome = "handler refused the delivery"
			}
			err = Refused{Err: errors.New(outcome)}
		}
	}
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		uncertain, err = true, context.DeadlineExceeded
	}
	now := d.deps.Clock.Now()
	for _, i := range selected {
		r := rows[i]
		rows[i] = ended(r, now, ref, uncertain, err)
		if err == nil && rule.Handler.Settle == "handled" {
			if err := d.deps.Handle(ctx, r.ItemID, r.Version); err != nil {
				d.deps.Logf("inbox: file handled item %s: %v", r.ItemID, err)
			}
		}
		if err == nil {
			rows[i].Outcome = textfmt.Clip(textfmt.OneLine(outcome), maxNoteRunes)
		}
	}
}

// boundBatch budgets the encoded payload, including JSON escapes. Every selected item retains its identity.
func boundBatch(batch *assistantwire.InboxInvocationPayload) json.RawMessage {
	header, _ := json.Marshal(assistantwire.InboxInvocationPayload{BatchKey: batch.BatchKey, OmittedCount: batch.OmittedCount})
	budget := (maxTextRunes - utf8.RuneCount(header) - len(batch.Items)) / len(batch.Items)
	for i, ev := range batch.Items {
		full, _ := json.Marshal(ev)
		if utf8.RuneCount(full) <= budget {
			continue
		}
		content := []rune(ev.Text)
		ev.Text = ""
		base, _ := json.Marshal(ev)
		if utf8.RuneCount(base) > budget {
			ev = assistantwire.InboxEvent{ItemID: ev.ItemID, DeliveryID: ev.DeliveryID, Version: ev.Version, Source: ev.Source, Trust: ev.Trust, IngestOrigin: ev.IngestOrigin, Tier: ev.Tier}
		}
		n := sort.Search(min(len(content), budget)+1, func(n int) bool {
			ev.Text = string(content[:n])
			raw, _ := json.Marshal(ev)
			return utf8.RuneCount(raw) > budget
		})
		ev.Text = string(content[:max(n-1, 0)])
		batch.Items[i] = ev
	}
	raw, _ := json.Marshal(batch)
	return raw
}

// attempt sends what the row's item holds now to the main conversation, once under the row's run_id, and is the row as
// that left it. An item deleted meanwhile has nothing to send.
func (d *Domain) attempt(ctx context.Context, r managerstore.InboxDelivery) managerstore.InboxDelivery {
	ev, ok, err := d.deps.Book.Event(ctx, r.ItemID, "")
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
func ended(r managerstore.InboxDelivery, now time.Time, ref string, uncertain bool, err error) managerstore.InboxDelivery {
	now = now.UTC()
	r.UpdatedAt, r.FinishedAt, r.Error, r.Outcome, r.LeaseUntil = now, &now, "", "", nil
	if err != nil {
		r.Error = textfmt.Clip(textfmt.OneLine(err.Error()), maxErrorRunes)
	}
	var refused Refused
	switch {
	case err == nil:
		r.State, r.OutcomeRef = assistantwire.InboxDeliveryDelivered, ref
	case uncertain:
		if ref != "" {
			r.OutcomeRef = ref
		}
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
