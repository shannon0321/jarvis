package inbox

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// inboxPoliciesKey is where the policies are kept.
const inboxPoliciesKey = "inbox_policies"

// InboxPolicy assigns a tier to items matching a source and tag value.
type InboxPolicy struct {
	ID        string    `json:"id"`
	Source    string    `json:"source"`
	Tag       string    `json:"tag"`
	Value     string    `json:"value"`
	Name      string    `json:"name"`
	Tier      string    `json:"tier,omitempty"` // action | fyi | noise; "" leaves the tier to triage
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// policyTagRank orders the tags from the most specific: a sender's policy beats its chat's.
var policyTagRank = []string{connector.TagSender, connector.TagChat, connector.TagRepo}

// policyOf is the policy that applies to it, nil when none does; under b.mu.
func (b *inboxBook) policyOf(it *InboxItem) *InboxPolicy {
	if len(b.policies) == 0 {
		return nil
	}
	var best *InboxPolicy
	rank := len(policyTagRank)
	for _, o := range mutesOf(it) {
		r := slices.Index(policyTagRank, o.Tag)
		if r < 0 || r >= rank {
			continue
		}
		for i := range b.policies {
			if p := &b.policies[i]; p.Source == it.Source && p.Tag == o.Tag && p.Value == o.Value {
				best, rank = p, r
				break
			}
		}
	}
	return best
}

// applyPolicyTier gives a just triaged item the tier its policy sets: when that changes the tier, the reason says
// which policy did (the model's summary and title stay); a tier that is not Needs you is not urgent. It says whether
// it changed the item; under b.mu.
func (b *inboxBook) applyPolicyTier(it *InboxItem) bool {
	p := b.policyTierChange(it)
	if p == nil {
		return false
	}
	it.Tier, it.Reason = p.Tier, b.policyReason(p.Name)
	if it.Tier != TierAction {
		it.Urgent = false
	}
	return true
}

// policyTierChange is the policy that would change its tier, nil when none would; under b.mu.
func (b *inboxBook) policyTierChange(it *InboxItem) *InboxPolicy {
	p := b.policyOf(it)
	if p == nil || p.Tier == "" || it.Tier == p.Tier {
		return nil
	}
	return p
}

// policyReason is an item's reason when policy name set its tier.
func (b *inboxBook) policyReason(name string) string {
	return i18n.T(b.userLang(), "assistant-inbox.by_policy", i18n.Args{"name": name})
}

// loadInboxPolicies reads the policies kept; false when the database could not be read.
func (d *Domain) loadInboxPolicies(ctx context.Context) bool {
	st := d.deps.Settings()
	if st == nil {
		return true
	}
	b := &d.inboxBook
	var kept []InboxPolicy
	if _, err := st.Setting(ctx, inboxPoliciesKey, &kept); err != nil {
		d.deps.Logf("inbox: policies: %v", err)
		return false
	}
	b.mu.Lock()
	// Older settings can contain policies that only set Twin. They have no tier to apply.
	b.policies = slices.DeleteFunc(kept, func(p InboxPolicy) bool { return p.Tier == "" })
	b.mu.Unlock()
	return true
}

// applyRuledPolicies gives the round's items its rules triaged (a connector's tier, no model to wait for) their
// policy's tier; the ones the model sorts get it when it answers. Under b.mu.
func (b *inboxBook) applyRuledPolicies(items []*InboxItem) {
	for _, it := range items {
		if it.open() && it.Tier != "" && it.tiered() {
			b.roundWrite(it)
			b.applyPolicyTier(it)
		}
	}
}
