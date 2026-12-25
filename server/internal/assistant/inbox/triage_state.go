package inbox

import (
	"cmp"
	"context"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// inboxTriageRev stamps the tiering revision on each item when rules assign its tier.
const inboxTriageRev = 1

// triageInbox sorts open items whose content changed since they were last looked at using pure deterministic rules
// (ruleTier, user policies, and merged-row lifting), with zero automatic model calls.
func (d *Domain) triageInbox(ctx context.Context) {
	b := &d.inboxBook
	if !b.triaging.TryLock() {
		return
	}
	defer b.triaging.Unlock()
	now := d.deps.Clock.Now()
	b.mu.Lock()
	var writes []*inboxWrite
	for _, it := range b.items {
		if !it.open() || it.tiered() {
			continue
		}
		w := beginWrite(it)
		it.Tier, it.Reason = cmp.Or(b.ruleTier(it), TierFYI), b.byRules()
		b.applyPolicyTier(it)
		b.liftMerged(it)
		it.TriageRev, it.RuleOf = inboxTriageRev, ""
		it.TriagedAt = it.Last
		b.noteTriaged(it)
		if it.Read && it.Tier != TierAction && it.open() {
			b.file(it, now, "read")
		}
		b.settle(w)
		writes = append(writes, w)
	}
	b.mu.Unlock()
	if len(writes) > 0 {
		d.saveWrites(ctx, writes, "its triage")
	}
	d.RouteTasks(ctx)
}

// ruleTier takes source and item facts from the book, under its lock.
func (b *inboxBook) ruleTier(it *InboxItem) string {
	facts := TriageFacts{Kind: it.Kind}
	if it.Connector != nil {
		facts.Connector = true
		facts.RuleTier = it.Connector.RuleTier
		if facts.RuleTier == "" {
			facts.Extension = b.fromExtension(it.Source) || !b.builtinSource(it.Source)
		}
	} else {
		facts.BroadcastOnly = it.Lark != nil && it.Lark.AtAll && !it.Lark.AtMe
		facts.DirectMail = it.Mail != nil && it.Mail.Direct
		if it.Moment != nil {
			facts.Notice = it.Moment.Notice
		}
	}
	return RuleTier(facts)
}

// ReplyInDoubt: a send may have gone out though no answer said so: the link to the hub dropped while it was out,
// the time ran out, or the hub says a send under its id was cut off before (assistantwire.CodeAssistantInDoubt).
func ReplyInDoubt(err error) bool {
	var re *rpc.Error
	return errors.Is(err, rpc.ErrDropped) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &re) && re.Code == assistantwire.CodeAssistantInDoubt
}
