package inbox

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// EncodeExternal builds the Inbox row for the HTTP ingestion transaction, with what the consumers planned for it:
// when a rule filed it (doneAt, archivedByGate) and the ledger rows written in that transaction.
func (d *Domain) EncodeExternal(spec assistantwire.InboxHTTPItem) (raw []byte, doneAt *time.Time, deliveries []managerstore.InboxDelivery, archivedByGate bool, err error) {
	it := InboxItem{
		ID: spec.ID, Source: pushedSource, Kind: "external", Account: "http:" + spec.Source, AccountName: spec.Source,
		Where: spec.Source, Title: spec.Title, Sender: spec.SenderDisplay, Preview: spec.Preview, Body: spec.Body, Context: spec.Context,
		StartedAt: spec.Timestamp, UpdatedAt: spec.Timestamp, Count: 1, Last: spec.Last, Tier: TierAction,
		TriagedBy: "rules", TriagedAt: spec.Last, TriageRev: 1, FolderOf: spec.Last,
		ArrivedOf: spec.Last, ArrivedAt: spec.ArrivedAt, Meta: spec.Metadata, ChainSeq: 1,
		Connector: &InboxConnector{Thread: spec.Source + ":" + spec.ExternalID, Label: spec.Source, URL: spec.URL, RuleTier: TierAction},
	}
	it.Chain = []InboxChainEntry{{
		ID: "c1", At: it.UpdatedAt, Kind: ChainReceived, Count: 1, Sender: it.Sender, Via: it.Source,
		Text:     receivedText(d.userLang(), &it, 1, it.Sender),
		Link:     sourceLink(&it),
		Messages: []InboxChainMessage{{Sender: it.Sender, Text: textfmt.Clip(it.Preview, chainMessageText)}},
	}}
	if d.deps.Consumers != nil {
		now := d.deps.Clock.Now()
		d.mu.Lock()
		plan := d.planItem(&it, pushEvent(&it, spec), now, func(*InboxItem) {})
		d.mu.Unlock()
		d.applyPlan(&it, plan, now)
		deliveries, archivedByGate = plan.Deliveries, plan.Archive
	}
	raw, err = json.Marshal(&it)
	return raw, it.DoneAt, deliveries, archivedByGate, err
}

// PublishExternal installs the row already committed by the ingestion transaction.
func (d *Domain) PublishExternal(ctx context.Context, raw []byte) error {
	var it InboxItem
	if err := json.Unmarshal(raw, &it); err != nil {
		return err
	}
	d.mu.Lock()
	d.items[it.ID] = &it
	d.touched(it.ID)
	d.mu.Unlock()
	d.inboxChanged(ctx, []assistantwire.InboxChangedItem{{ID: it.ID, Source: it.Source, Kind: it.Kind, Title: it.Title}})
	return nil
}

func (d *Domain) RecordMainForward(ctx context.Context, itemID, machineID, sessionID string) {
	d.mu.Lock()
	it := d.items[itemID]
	if it != nil {
		d.chainAdd(it, InboxChainEntry{Kind: ChainHandling, At: d.deps.Clock.Now().UTC(),
			Text: i18n.T(d.userLang(), "assistant-inbox_chain.forwarded_main"),
			Link: &InboxChainLink{Type: LinkSession, MachineID: machineID, SessionID: sessionID}})
	}
	d.mu.Unlock()
	if it != nil {
		_ = d.saveInbox(ctx, []*InboxItem{it})
	}
}
