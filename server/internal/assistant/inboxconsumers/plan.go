package inboxconsumers

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// maxNoteRunes clips a rule's note: it is the item's reason and the line its row shows.
const maxNoteRunes = 200

// Received plans what handles a new item version: the InboxReceived rules file it, set its tier or note why, and a
// filing or a tier is a row of the ledger, written in the item's own transaction. It runs on the ingest paths, at times
// under the Inbox's lock: no I/O, no locks, only the compiled rules in memory.
func (d *Domain) Received(ev assistantwire.InboxEvent) db.InboxPlan {
	payload, err := json.Marshal(ev)
	if err != nil {
		return db.InboxPlan{}
	}
	decision, rule := d.deps.Rules.Gate(hookwire.Invocation{Plane: hookwire.Manager, Event: hookwire.InboxReceived,
		Payload: payload})
	var filing hookwire.InboxFiling
	if rule == "" || json.Unmarshal(decision.TransformPayload, &filing) != nil {
		return db.InboxPlan{}
	}
	plan := db.InboxPlan{Archive: filing.Archive, Tier: filing.Tier, Note: textfmt.Clip(textfmt.OneLine(filing.Note), maxNoteRunes),
		GateRuleID: rule}
	reason := assistantwire.InboxReasonGateArchived
	switch {
	case filing.Archive:
	case filing.Tier != "":
		reason = assistantwire.InboxReasonGateRetiered
	default:
		return plan // a note alone: the item says why, the ledger keeps nothing
	}
	now := d.deps.Clock.Now().UTC()
	plan.Deliveries = []db.InboxDelivery{{RuleID: rule, ItemID: ev.ItemID, Version: ev.Version, Source: ev.Source,
		AdapterID: ev.AdapterID, BatchKey: ev.ThreadKey, Trust: assistantwire.TrustExternalUntrusted,
		State: assistantwire.InboxDeliveryDelivered, Reason: reason,
		Outcome:   textfmt.Clip(textfmt.OneLine(decision.Reason), maxNoteRunes),
		NotBefore: now, FinishedAt: &now, CreatedAt: now, UpdatedAt: now}}
	return plan
}
