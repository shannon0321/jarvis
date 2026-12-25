package inbox

import (
	"cmp"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// inboxBatch collects new items started by extension connectors during one round so sortBatch can apply mutes,
// deterministic rule tiers, and policies before persisting them synchronously with zero model calls.
type inboxBatch struct {
	items      map[string]*InboxItem
	from       map[string]string
	read       map[string]string
	registered map[string]string
	writes     map[string]*inboxWrite
}

func newInboxBatch() *inboxBatch {
	return &inboxBatch{items: map[string]*InboxItem{}, from: map[string]string{}, read: map[string]string{},
		writes: map[string]*inboxWrite{}}
}

// sortBatch files a round's new extension items synchronously under b.mu using deterministic rules (mutes, ruleTier,
// policies), never holding items back for a model call.
func (b *inboxBook) sortBatch(batch *inboxBatch, changed []*InboxItem, now time.Time) []*InboxItem {
	var kept []*InboxItem
	for _, it := range changed {
		if _, fresh := batch.items[it.ID]; !fresh {
			kept = append(kept, it)
		}
	}
	for _, it := range batch.items {
		if m := mutedBy(b.mutes, it); m != nil {
			b.roundWrite(it)
			b.fileMuted(it, now, m.Name)
		} else if it.TriagedAt != it.Last {
			b.roundWrite(it)
			it.Tier, it.Reason = cmp.Or(b.ruleTier(it), TierFYI), b.byRules()
			b.applyPolicyTier(it)
			it.TriageRev = inboxTriageRev
			it.TriagedAt = it.Last
			b.noteTriaged(it)
		}
		b.items[it.ID] = it
		kept = append(kept, it)
	}
	return kept
}

// InboxTriage is how inbox intake stands for the apps (GET /api/v1/inbox triage): always "ok" for rule sorting, plus
// any connector or mail source read errors reported in Sources.
type InboxTriage struct {
	State   string              `json:"state"`
	Reason  string              `json:"reason,omitempty"`
	Waiting int                 `json:"waiting"`
	Sources []InboxTriageSource `json:"sources,omitempty"`
}

// InboxTriageSource is one source's intake status.
type InboxTriageSource struct {
	Source  string `json:"source"`
	Name    string `json:"name,omitempty"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Waiting int    `json:"waiting"`
	// ReadError: the last round could not read the source (assistantwire.ReadTimeout / ReadRateLimited /
	// ReadFailed), so what it lists may be behind; ReadReason says so for people. Absent when it was read.
	ReadError  string `json:"read_error,omitempty"`
	ReadReason string `json:"read_reason,omitempty"`
}

// knownReadError is a read code this build has words for; any other (a newer hub's) is ReadFailed, so no raw i18n
// key shows.
func knownReadError(code string) string {
	switch code {
	case assistantwire.ReadTimeout, assistantwire.ReadRateLimited, assistantwire.ReadLoginRefused, assistantwire.ReadFailed:
		return code
	}
	return assistantwire.ReadFailed
}
