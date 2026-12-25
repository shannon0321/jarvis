package history

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// ReceiptStore keeps model prompts and delivery ids independent of display data.
type ReceiptStore interface {
	PutTranscriptReceipt(context.Context, string, string, string, proto.TranscriptReceipt) error
	TranscriptReceipts(context.Context, string, string, []string) (map[string]proto.TranscriptReceipt, error)
}

// Receipts resolves display snapshots in the public conversation's namespace.
type Receipts struct {
	Store            ReceiptStore
	Machine, Session string
}

// Attach runs on the visible items, after segment IDs have been projected.
func (r Receipts) Attach(ctx context.Context, items []proto.Item) bool {
	var batch receiptBatch
	for i := range items {
		it := &items[i]
		batch.add(r.Session, it.ID, it.Role, it.Kind, it.Text, &it.Receipt)
	}
	return r.resolve(ctx, batch)
}

func (r Receipts) Item(ctx context.Context, it proto.Item) proto.Item {
	items := []proto.Item{it}
	r.Attach(ctx, items)
	return items[0]
}

type receiptLink struct {
	dst                          **proto.TranscriptReceipt
	target, checkpoint, decision string
}

type receiptBatch struct {
	links []receiptLink
	ids   []string
}

func (b *receiptBatch) add(session, id, role, kind, text string, dst **proto.TranscriptReceipt) {
	if role != "user" || kind != proto.KindText {
		return
	}
	target, checkpoint, decision := transcript.ReceiptKeys(session, id, text)
	if checkpoint == "" && decision == "" {
		return
	}
	if checkpoint != "" {
		b.ids = append(b.ids, checkpoint)
	}
	if decision != "" {
		b.ids = append(b.ids, decision)
	}
	b.links = append(b.links, receiptLink{dst, target, checkpoint, decision})
}

func (r Receipts) resolve(ctx context.Context, batch receiptBatch) bool {
	if r.Store == nil || r.Session == "" || len(batch.ids) == 0 {
		return false
	}
	records, err := r.Store.TranscriptReceipts(ctx, r.Machine, r.Session, batch.ids)
	if err != nil {
		return false
	}
	changed := false
	for _, l := range batch.links {
		receipt := proto.TranscriptReceipt{Handoff: records[l.checkpoint].Handoff, Decisions: records[l.decision].Decisions}
		if h := receipt.Handoff; h != nil && h.ToSegment != l.target {
			receipt.Handoff = nil
		}
		if receipt.Handoff != nil || len(receipt.Decisions) != 0 {
			*l.dst = &receipt
			changed = true
		}
	}
	return changed
}
