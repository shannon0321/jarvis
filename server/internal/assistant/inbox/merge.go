package inbox

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// InboxMergeRef names a member of a merged row.
type InboxMergeRef struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	AccountName string `json:"account_name,omitempty"`
	Title       string `json:"title,omitempty"`
}

// tierRank orders tiers by how much they need the user: Needs you, FYI, Collapsed, untriaged.
func tierRank(t string) int {
	switch t {
	case TierAction:
		return 3
	case TierFYI:
		return 2
	case TierNoise:
		return 1
	}
	return 0
}

const mergeCtxMax = 6000

// liftMerged keeps a survivor's tier at the highest of the rows it stands for: its own before the merge and its members'
// now. A model's verdict on the merged row (triage) or a member's tier that moved since the merge never lowers it; the
// verdict still supplies the summary. The reason of the row the tier came from goes with it, and urgency with an action
// tier. Under b.mu; it reports whether it changed anything.
func (b *inboxBook) liftMerged(sv *InboxItem) bool {
	if len(sv.MergedFrom) == 0 {
		return false
	}
	tier, reason, urgent := "", "", false
	if t := strings.TrimSuffix(sv.PreMergeTier, "|"); t != "" {
		tier = t
	}
	for _, ref := range sv.MergedFrom {
		m := b.items[ref.ID]
		if m == nil || m.MergedInto != sv.ID {
			continue
		}
		if tierRank(m.Tier) > tierRank(tier) {
			tier, reason = m.Tier, m.Reason
		}
		urgent = urgent || m.Urgent
	}
	changed := false
	if tierRank(tier) > tierRank(sv.Tier) {
		sv.Tier, changed = tier, true
		if reason != "" {
			sv.Reason = reason
		}
	}
	if urgent && sv.Tier == TierAction && !sv.Urgent {
		sv.Urgent, changed = true, true
	}
	return changed
}

// followMerged reads what a round brought into members into their survivors: the survivor takes the newer message,
// reopens, and is judged again. A member whose survivor is gone is let go (its row shows again). Under b.mu; it
// returns changed with the survivors added.
func (b *inboxBook) followMerged(changed []*InboxItem, now time.Time) []*InboxItem {
	for _, it := range slices.Clone(changed) {
		if it.MergedInto == "" {
			continue
		}
		sv := b.items[it.MergedInto]
		if sv == nil || sv.MergedInto != "" {
			it.MergedInto = ""
			continue
		}
		if !it.UpdatedAt.After(sv.UpdatedAt) {
			continue
		}
		b.roundWrite(sv)
		sv.UpdatedAt, sv.Preview, sv.Sender, sv.Read = it.UpdatedAt, it.Preview, it.Sender, false
		sv.Count++
		sv.DoneAt, sv.DoneBy = nil, ""
		if tierRank(it.Tier) > tierRank(sv.Tier) {
			sv.Tier, sv.Reason = it.Tier, it.Reason
		}
		if it.Context != "" {
			sv.Context = textfmt.Cut(it.Context+"\n\n"+sv.Context, mergeCtxMax)
		}
		sv.TriagedAt, sv.RuleOf = "", ""
		b.chainAdd(sv, InboxChainEntry{Kind: ChainReceived, At: it.UpdatedAt.UTC(), Count: 1, Sender: it.Sender, Via: it.Source,
			Link: firstLink(it), Text: receivedText(b.userLang(), it, 1, it.Sender)})
		if !containsItem(changed, sv) {
			changed = append(changed, sv)
		}
	}
	return changed
}

// releaseMembers lets go the members whose survivor left memory (done long ago). Under b.mu.
func (b *inboxBook) releaseMembers() []*InboxItem {
	var out []*InboxItem
	for _, it := range b.items {
		if it.MergedInto != "" && b.items[it.MergedInto] == nil {
			it.MergedInto = ""
			out = append(out, it)
		}
	}
	return out
}
