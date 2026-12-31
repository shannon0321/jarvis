package inboxconsumers

import (
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// maxNoteRunes clips a rule's note: it is the item's reason and the line its row shows.
const maxNoteRunes = 200

// Received plans what handles a new item version: the InboxReceived rules file it, set its tier or note why, and a
// filing or a tier is a row of the ledger, written in the item's own transaction. It runs on the ingest paths, at times
// under the Inbox's lock: no I/O, no locks, only the compiled rules in memory.
func (d *Domain) Received(ev assistantwire.InboxEvent, cooling func(string, time.Duration) bool) managerstore.InboxPlan {
	payload, err := json.Marshal(ev)
	if err != nil {
		return managerstore.InboxPlan{}
	}
	in := hookwire.Invocation{Plane: hookwire.Manager, Event: hookwire.InboxReceived, Payload: payload}
	now := d.deps.Clock.Now().UTC()
	in.Timestamp = now
	plan := d.gate(in, ev, now, cooling)
	if plan.Archive {
		return plan
	}
	if plan.Tier != "" {
		ev.Tier = plan.Tier
		in.Payload, _ = json.Marshal(ev)
	}
	for _, rule := range d.deps.Rules.MatchObserve(in) {
		at := now
		if c := rule.Coalesce; c != nil {
			if c.Cron != "" {
				next, err := d.deps.NextCron(c.Cron, now)
				if err != nil {
					// An approved schedule can lack an occurrence in the parser's search horizon.
					plan.Deliveries = append(plan.Deliveries, managerstore.InboxDelivery{RuleID: rule.ID, ItemID: ev.ItemID,
						Version: ev.Version, Source: ev.Source, AdapterID: ev.AdapterID,
						State: assistantwire.InboxDeliverySkipped, Reason: "schedule", NotBefore: now,
						CreatedAt: now, UpdatedAt: now, FinishedAt: &now})
					continue
				}
				at = next.UTC()
			} else {
				at = now.Add(time.Duration(c.WindowMS) * time.Millisecond)
			}
		}
		plan.Deliveries = append(plan.Deliveries, managerstore.InboxDelivery{RuleID: rule.ID, ItemID: ev.ItemID,
			Version: ev.Version, Source: ev.Source, AdapterID: ev.AdapterID, BatchKey: batchKey(rule, ev),
			RuleDigest: ruleDigest(rule), State: assistantwire.InboxDeliveryPending,
			NotBefore: at, CreatedAt: now, UpdatedAt: now})
	}
	return plan
}

func (d *Domain) gate(in hookwire.Invocation, ev assistantwire.InboxEvent, now time.Time, cooling func(string, time.Duration) bool) managerstore.InboxPlan {
	decision, rule := d.deps.Rules.Gate(in, cooling)
	var filing hookwire.InboxFiling
	if rule == "" || json.Unmarshal(decision.TransformPayload, &filing) != nil {
		return managerstore.InboxPlan{}
	}
	plan := managerstore.InboxPlan{Archive: filing.Archive, Tier: filing.Tier, Note: textfmt.Clip(textfmt.OneLine(filing.Note), maxNoteRunes),
		GateRuleID: rule}
	reason := assistantwire.InboxReasonGateArchived
	switch {
	case filing.Archive:
	case filing.Tier != "":
		reason = assistantwire.InboxReasonGateRetiered
	default:
		return plan // a note alone: the item says why, the ledger keeps nothing
	}
	plan.Deliveries = []managerstore.InboxDelivery{{RuleID: rule, ItemID: ev.ItemID, Version: ev.Version, Source: ev.Source,
		AdapterID: ev.AdapterID, BatchKey: ev.ThreadKey,
		State: assistantwire.InboxDeliveryDelivered, Reason: reason,
		Outcome:   textfmt.Clip(textfmt.OneLine(decision.Reason), maxNoteRunes),
		NotBefore: now, FinishedAt: &now, CreatedAt: now, UpdatedAt: now}}
	return plan
}

func ruleDigest(rule hookwire.RuleConfig) string {
	rule.Meta = nil
	raw, _ := json.Marshal(rule)
	return managerstore.BrickDigest(string(raw))
}

func batchKey(r hookwire.RuleConfig, ev assistantwire.InboxEvent) string {
	if r.Coalesce == nil {
		return ev.ItemID + ":" + ev.Version
	}
	switch r.Coalesce.By {
	case "rule":
		return r.ID
	case "source":
		return ev.Source
	case "conversation":
		if ev.Conversation != nil && ev.Conversation.ID != "" {
			if ev.AdapterID != "" {
				return "adapter:" + ev.AdapterID + ":" + ev.Conversation.ID
			}
			return ev.Source + ":" + ev.Conversation.ID
		}
	}
	return ev.ThreadKey
}
