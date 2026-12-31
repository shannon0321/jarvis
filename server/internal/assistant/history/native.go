package history

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// UnversionedEmpty matches the node's empty reply for a session awaiting its
// first record. Older-page queries can also return it for a missing source.
func (p Page) UnversionedEmpty() bool {
	return p.History == "" && p.Items != nil && len(p.Items) == 0 &&
		p.HasMore != nil && !*p.HasMore && p.FromSeq == nil && p.ToSeq == nil &&
		!p.MoreAfter && !p.More && !p.FoldedRange && !p.Partial
}

// ReadSourcePage forwards the native query without requesting display folds.
// Unknown query fields stay with the node that understands them.
func (d *Domain) ReadSourcePage(ctx context.Context, machine string, raw json.RawMessage, out *Page) error {
	var query struct {
		FoldWork bool           `json:"fold_work"`
		Params   jsontext.Value `json:",embed"`
	}
	if err := json.Unmarshal(raw, &query); err != nil {
		return err
	}
	return d.read(ctx, PhysicalRead{Machine: machine, Method: assistantwire.DeviceSessionItems, Params: query.Params}, out)
}

// ProjectReply also handles records written by earlier nodes and managers.
// Keep item identities, source coverage and non-reply payloads intact.
func ProjectReply(it proto.Item) proto.Item {
	projectText(it.Role, it.Kind, &it.Text, false)
	return it
}

func projectText(role, kind string, text *string, room bool) bool {
	if role != "assistant" || kind != proto.KindText && kind != "" {
		return false
	}
	visible, echoed := transcript.ReplyText(*text, room)
	*text = visible
	return echoed
}

// A native relay owns reply text and receipt lookup fields. Everything else, including
// nested values from a newer node, passes through without normalization.
type nativeItem struct {
	ID      string                   `json:"id,omitempty"`
	Role    string                   `json:"role,omitempty"`
	Kind    string                   `json:"kind,omitempty"`
	Text    string                   `json:"text,omitempty"`
	Source  json.RawMessage          `json:"source,omitempty"`
	Receipt *proto.TranscriptReceipt `json:"receipt,omitempty"`
	Extra   jsontext.Value           `json:",embed"`
}

type NativePage struct {
	Items []nativeItem   `json:"items"`
	Extra jsontext.Value `json:",embed"`
}

func (p *NativePage) Project(ctx context.Context, r Receipts) bool {
	changed, room := false, false
	var batch receiptBatch
	for i := range p.Items {
		it := &p.Items[i]
		if it.Role == "user" && it.Kind == proto.KindText {
			input := proto.Item{Role: it.Role, Kind: it.Kind, Text: it.Text}
			if it.Source != nil {
				_ = json.Unmarshal(it.Source, &input.Source)
			}
			room = transcript.IsRoomInput(input)
		}
		if projectText(it.Role, it.Kind, &it.Text, room) {
			changed = true
		}
		batch.add(r.Session, it.ID, it.Role, it.Kind, it.Text, &it.Receipt)
	}
	return r.resolve(ctx, batch) || changed
}

// ReadPublic handles a native response that bypasses durable history. Unmatched
// replies, including frames outside the recognized shape, pass through verbatim.
func (d *Domain) ReadPublic(ctx context.Context, req PhysicalRead, receipts Receipts, out any) error {
	raw, err := d.source.ReadPhysical(ctx, req)
	if err != nil || out == nil || len(raw) == 0 && !req.UseConfiguredDevices {
		return err
	}
	if req.Method == assistantwire.DeviceSessionItems {
		var page NativePage
		if json.Unmarshal(raw, &page) == nil && page.Project(ctx, receipts) {
			return Deliver(page, out)
		}
	} else {
		page := NativePage{Items: make([]nativeItem, 1)}
		if json.Unmarshal(raw, &page.Items[0]) == nil && page.Project(ctx, receipts) {
			return Deliver(page.Items[0], out)
		}
	}
	return Deliver(raw, out)
}

type LivePage struct {
	MachineID *string        `json:"machine_id,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	History   string         `json:"history,omitempty"`
	FromSeq   *int           `json:"from_seq,omitempty"`
	ToSeq     *int           `json:"to_seq,omitempty"`
	Items     []proto.Item   `json:"items"`
	Extra     jsontext.Value `json:",embed"`
}

// ProjectLive maps the visible part of a native event into its public range.
// The decoded frame owns the slice and retains any extra node fields.
func (p *LivePage) ProjectLive(seg conversationlog.Segment, machine, session, history string) error {
	items := p.Items[:0]
	for _, it := range p.Items {
		projected, visible, err := seg.Project(it, machine, session, history)
		if err != nil {
			return err
		}
		if visible {
			items = append(items, ProjectReply(projected))
		}
	}
	p.Items = items
	if p.FromSeq != nil && p.ToSeq != nil {
		from, to, err := seg.Span(*p.FromSeq, *p.ToSeq)
		if err != nil {
			return err
		}
		p.FromSeq, p.ToSeq = &from, &to
	}
	p.History, p.SessionID = history, session
	if p.MachineID != nil {
		p.MachineID = &machine
	}
	return nil
}

// LiveEvent carries the identity that the Manager can project. Runtime-specific
// fields and native turn identifiers pass through unchanged.
type LiveEvent struct {
	MachineID *string        `json:"machine_id,omitempty"`
	SessionID string         `json:"session_id"`
	Text      *string        `json:"text,omitempty"`
	Phase     string         `json:"phase,omitempty"`
	InputSeq  livePosition   `json:"input_seq,omitzero"`
	Extra     jsontext.Value `json:",embed"`
}

// ProjectDelta operates on the reconstructed snapshot, never individual patches.
func (e *LiveEvent) ProjectDelta() bool {
	if e.Text == nil || e.Phase != "" && e.Phase != "answer" {
		return false
	}
	visible := textfmt.LiveReply(*e.Text)
	changed := visible != *e.Text
	e.Text = &visible
	return changed
}

// A legacy peer can explicitly clear an input anchor. Keep that null distinct
// from both zero and an event that never carried the field.
type livePosition struct {
	present bool
	seq     *uint32
}

func (p *livePosition) UnmarshalJSON(raw []byte) error {
	p.present = true
	return json.Unmarshal(raw, &p.seq)
}

func (p livePosition) MarshalJSON() ([]byte, error) { return json.Marshal(p.seq) }

func (e *LiveEvent) ProjectAnchor(seg conversationlog.Segment) bool {
	if e.InputSeq.seq == nil || *e.InputSeq.seq == 0 {
		return true
	}
	seq, visible, err := seg.ProjectSeq(int(*e.InputSeq.seq))
	if !visible || err != nil {
		return false
	}
	e.InputSeq.seq = new(uint32(seq))
	return true
}
