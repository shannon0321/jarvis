// Package history projects durable conversation pages and reads their native source.
package history

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type PageStore interface {
	ConversationItems(context.Context, string, string, string, int, int, int, bool) ([]conversationlog.Item, error)
	ConversationExchangeItems(context.Context, string, string, string, int, int, int, int, func(proto.Item) bool) ([]conversationlog.Item, int, error)
}

type PositionStore interface {
	ConversationHistory(context.Context, string, string) (*conversationlog.ConversationHistory, error)
}

func (d *Domain) TailSeq(ctx context.Context, store PositionStore, seg conversationlog.Segment, current func(*conversationlog.ConversationHistory) bool) *int {
	machine, session := seg.MachineID, seg.SessionID
	if machine == "" || session == "" || d.available(ctx, machine, session) != nil {
		return nil
	}
	if seg.FrozenEnd != nil {
		return projectTail(seg, seg.FrozenEnd)
	}
	var stored *conversationlog.ConversationHistory
	if store != nil {
		if h, err := store.ConversationHistory(ctx, machine, session); err == nil && h != nil && (seg.SourceHistory == "" || h.History == seg.SourceHistory) {
			stored = h
			// A feed anchor needs only the verified end, never the payload of its last item.
			if h.History != "" && h.TailSeq != nil && conversationlog.Covers(h.Coverage, *h.TailSeq, *h.TailSeq) && current(h) {
				return projectTail(seg, h.TailSeq)
			}
		}
	}
	read, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	params, _ := json.Marshal(map[string]any{"session_id": session, "limit": 1, "lazy_images": true})
	var page Page
	err := d.read(read, PhysicalRead{Machine: machine, Method: assistantwire.DeviceSessionItems, Params: params, UseConfiguredDevices: seg.ID != ""}, &page)
	if err == nil && !page.Partial && !page.MoreAfter && !page.Bare(stored) {
		if seg.SourceHistory != "" && page.History != "" && page.History != seg.SourceHistory {
			return nil
		}
		if page.ToSeq != nil && (seg.SourceHistory == "" || page.History == seg.SourceHistory) {
			return projectTail(seg, page.ToSeq)
		}
	}
	if stored != nil {
		return projectTail(seg, stored.TailSeq)
	}
	return nil
}

func projectTail(seg conversationlog.Segment, to *int) *int {
	if to == nil {
		return nil
	}
	seq, err := seg.Seq(*to)
	if err != nil {
		return nil
	}
	return &seq
}

type Store interface {
	PageStore
	PutConversationPage(context.Context, conversationlog.ConversationPage) error
}

var (
	ErrGenerationUnavailable = errors.New("runtime did not provide a history generation")
	ErrBareSource            = errors.New("runtime does not find the transcript of a stored conversation")
)

type Handoff struct {
	Summary string
	Partial bool
	Recent  []struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
}

type Params struct {
	SessionID        string `json:"session_id"`
	ItemID           string `json:"item_id"`
	Before           *int   `json:"before_seq"`
	After            *int   `json:"after_seq"`
	From             *int   `json:"from_seq"`
	Through          *int   `json:"through_seq"`
	Limit            int    `json:"limit"`
	Turns            int    `json:"turns"`
	VisibleExchanges bool   `json:"visible_exchanges"`
	LazyImages       bool   `json:"lazy_images"`
	FoldWork         bool   `json:"fold_work"`
	FoldRange        bool   `json:"fold_range"`
	FromID           string `json:"from_id"`
	ThroughID        string `json:"through_id"`
	Strict           bool   `json:"strict_read"`
	SourceRows       bool   `json:"source_rows,omitempty"`
	UserInputs       bool   `json:"user_inputs"`
	TurnTelemetry    int    `json:"turn_telemetry"`
}

type Page struct {
	Items       []proto.Item `json:"items"`
	History     string       `json:"history"`
	FromSeq     *int         `json:"from_seq,omitempty"`
	ToSeq       *int         `json:"to_seq,omitempty"`
	HasMore     *bool        `json:"has_more,omitempty"`
	MoreAfter   bool         `json:"more_after,omitempty"`
	More        bool         `json:"more,omitempty"`
	FoldedRange bool         `json:"folded_range,omitempty"`
	// Partial marks uncertain position coverage or source freshness. Items own their payload references.
	Partial bool `json:"partial,omitempty"`
}

// Bare reports that p, the newest page, comes from a source without the transcript that h was read from: it has no row
// and ends before the last one known of the same generation. What is cut or rewound keeps its first rows or gets another
// name. This source looks in the wrong place or has not loaded the transcript. It knows nothing of the conversation.
func (p Page) Bare(h *conversationlog.ConversationHistory) bool {
	return h != nil && p.History == h.History && len(p.Items) == 0 && p.ToSeq != nil && *p.ToSeq < h.End()
}

// BareSource reports the same of page as the answer to any query. That nothing is before or after a line can be the
// truth or all that such a source knows, which its newest page tells.
func (d *Domain) BareSource(ctx context.Context, machine string, p Params, page Page, h *conversationlog.ConversationHistory) bool {
	if intValue(p.After) <= 0 && intValue(p.Before) <= 0 && p.Through == nil {
		return page.Bare(h)
	}
	if h.End() == 0 || len(page.Items) > 0 || page.History != h.History {
		return false
	}
	var newest Page
	err := d.Read(ctx, machine, assistantwire.DeviceSessionItems, map[string]any{"session_id": p.SessionID, "limit": 1, "lazy_images": true}, &newest)
	return err == nil && newest.Bare(h)
}

// ApplyPresentation folds work and strips image bytes only after source items and coverage are known.
func (p *Page) ApplyPresentation(params Params) {
	if params.Before != nil && *params.Before > 0 && params.After == nil && params.Through == nil && !params.Strict && !params.FoldWork && !p.Partial && p.History != "" {
		p.Items = transcript.AgeResults(p.Items, params.SessionID, p.History)
	}
	if params.FoldRange && params.FoldWork && params.Through != nil {
		p.Items, p.FoldedRange = transcript.FoldWorkRange(p.Items, intValue(params.From), *params.Through, p.More, params.FromID, params.ThroughID)
	} else if params.FoldWork && params.After == nil && params.Through == nil {
		p.Items = transcript.FoldWork(p.Items)
	}
	if params.LazyImages {
		p.Items = proto.WithoutImageData(p.Items)
	}
	if params.TurnTelemetry == 1 && !params.Strict && !p.Partial {
		conversationlog.AttachTurnTelemetry(p.Items, conversationlog.ProjectTurnTelemetry(p.Items, false))
	}
}

func historyItem(row conversationlog.Item, h *conversationlog.ConversationHistory) proto.Item {
	it := ProjectReply(row.Item)
	if !row.Complete {
		it.Stored = &proto.StoredItem{Complete: false, SourceBytes: row.SourceBytes,
			MachineID: h.MachineID, SessionID: h.SessionID, History: h.History, ItemID: it.ID}
	}
	return it
}

func pageItems(rows []conversationlog.Item, h *conversationlog.ConversationHistory) []proto.Item {
	items := make([]proto.Item, len(rows))
	for i, row := range rows {
		items[i] = historyItem(row, h)
	}
	return items
}

func ProjectPage(ctx context.Context, st PageStore, h *conversationlog.ConversationHistory, p Params, fresh, allowPartial bool) (Page, bool) {
	unknownTail := h.TailSeq == nil
	if unknownTail {
		if !fresh || len(h.Coverage) == 0 {
			return Page{}, false
		}
		copy := *h
		end := h.Coverage[len(h.Coverage)-1].Through
		copy.TailSeq = &end
		h = &copy
	}
	// Any source change may be a rewind, even when the file grew. Verify the
	// generation before using old ranges; offline fallback is explicitly partial.
	if !fresh {
		return Page{}, false
	}
	want := p.positions(*h.TailSeq)
	from, through, newest := want.From, want.Through, !p.forward()
	if through < from {
		return Page{}, false
	}
	var span *conversationlog.Range
	for _, r := range h.Coverage {
		back := newest && (r.From < through || (through == 0 && r.From == 0)) && r.Through >= through
		forward := !newest && r.From <= from && (r.Through > from || (from == *h.TailSeq && r.Through == from))
		if back || forward {
			copy := r
			span = &copy
			break
		}
	}
	if span == nil {
		return Page{}, false
	}
	from, through = max(from, span.From), min(through, span.Through)
	limit := p.PageLimit()
	var rows []conversationlog.Item
	var err error
	turns, seen := min(p.Turns, 10), 0
	if newest && turns > 0 {
		rows, seen, err = st.ConversationExchangeItems(ctx, h.MachineID, h.SessionID, h.History, from, through, limit, turns, p.exchangeInput)
	} else {
		rows, err = st.ConversationItems(ctx, h.MachineID, h.SessionID, h.History, from, through, limit, newest)
	}
	if err != nil {
		return Page{}, false
	}
	items := pageItems(rows, h)
	full := len(items) >= limit || turns > 0 && seen == turns
	for _, it := range items {
		if !p.LazyImages && it.Image != nil && it.Stored != nil && !it.Stored.Complete {
			return Page{}, false
		}
	}
	// A covered suffix or prefix does not prove a larger requested window. Fill
	// it from the source while online; retain partial data when the source fails.
	missing := !full && ((newest && span.From > want.From) || (!newest && through < min(want.Through, *h.TailSeq)))
	if missing && !allowPartial {
		return Page{}, false
	}
	if full {
		if newest {
			from = max(from, items[0].Seq-1)
		} else {
			through = items[len(items)-1].Seq
		}
	}
	answer := Page{Items: items, History: h.History, FromSeq: &from, ToSeq: &through,
		Partial: missing || unknownTail || h.History == ""}
	switch {
	case newest:
		answer.HasMore = new(from > 0)
	case p.Through != nil:
		answer.More = through < min(*p.Through, *h.TailSeq)
	default:
		answer.MoreAfter = through < *h.TailSeq
	}
	return answer, true
}

// PageLimit keeps durable reads and cross-segment pages on the same source budget.
func (p Params) PageLimit() int {
	switch {
	case p.Through != nil:
		return 1000
	case p.After != nil:
		return 500
	case p.Turns > 0 && p.VisibleExchanges:
		return transcript.VisibleExchangePageLimit
	case p.Turns > 0:
		return 2000
	}
	if p.Limit > 0 && p.Limit <= 500 {
		return p.Limit
	}
	return 80
}

func (p Params) exchangeInput(it proto.Item) bool {
	if p.VisibleExchanges {
		return transcript.IsVisibleExchange(it)
	}
	return transcript.IsPagePrompt(it)
}

func intValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// rereadLines bounds how much of a long last exchange is read again: less than a page, so one read also brings new rows.
const rereadLines = 400

// ExchangeStart is the line before the last exchange stored up to end, or before its newest rereadLines. An exchange
// that was compacted starts at the compaction: nothing before it changes, and storing it again would ask for the
// summary once more.
func ExchangeStart(ctx context.Context, st PageStore, h *conversationlog.ConversationHistory, end int) (int, error) {
	rows, _, err := st.ConversationExchangeItems(ctx, h.MachineID, h.SessionID, h.History, 0, end, rereadLines, 1, transcript.IsPagePrompt)
	if err != nil || len(rows) == 0 {
		return end, err
	}
	start := max(0, rows[0].Item.Seq-1)
	for _, row := range rows {
		if row.Item.Compact != nil {
			start = row.Item.Seq
		}
	}
	return start, nil
}

// Remember stores only coverage the source page proves. No content-equality deduplication.
func (d *Domain) Remember(ctx context.Context, st Store, machine, sid string, previous *conversationlog.ConversationHistory, p Params, page Page, revision int64) error {
	batch, err := d.preparePage(ctx, machine, sid, previous, p, page, revision)
	if err != nil {
		return err
	}
	return d.storePage(ctx, st, batch)
}

func (d *Domain) preparePage(ctx context.Context, machine, sid string, previous *conversationlog.ConversationHistory, p Params, page Page, revision int64) (conversationlog.ConversationPage, error) {
	var batch conversationlog.ConversationPage
	if page.Partial {
		return batch, errors.New("source did not prove page coverage")
	}
	if page.History == "" {
		return batch, ErrGenerationUnavailable
	}
	if err := d.available(ctx, machine, sid); err != nil {
		return batch, err
	}
	from, through := 0, 0
	if p.After != nil {
		from = max(0, *p.After)
	}
	if p.Through != nil {
		from = max(0, intValue(p.From)-1)
	}
	if page.FromSeq != nil {
		from = *page.FromSeq
	}
	if p.After == nil && page.FromSeq == nil && (page.HasMore == nil || *page.HasMore) && len(page.Items) > 0 {
		from = max(0, page.Items[0].Seq-1)
	}
	if page.ToSeq != nil {
		through = *page.ToSeq
	}
	for _, it := range page.Items {
		through = max(through, it.Seq)
	}
	through = max(from, through)
	expected, history := "", page.History
	if previous != nil {
		expected = previous.History
	}
	if previous != nil && history != expected && from != 0 {
		return batch, conversationlog.ErrConversationHistoryChanged
	}
	tail := page.ToSeq != nil && (p.Before == nil || *p.Before <= 0) && p.Through == nil && !page.MoreAfter
	for _, item := range page.Items {
		if item.ID == "" {
			return batch, errors.New("source item has no stable identity")
		}
	}
	return conversationlog.ConversationPage{MachineID: machine, SessionID: sid, History: history, ExpectedHistory: expected,
		Revision: revision, FromSeq: from, ThroughSeq: through, Tail: tail, Items: page.Items}, nil
}

type itemLookupStore interface {
	ConversationItem(context.Context, string, string, string, string) (*conversationlog.Item, error)
}

func storedItemCurrent(ctx context.Context, st itemLookupStore, page conversationlog.ConversationPage, it proto.Item) bool {
	existing, err := st.ConversationItem(ctx, page.MachineID, page.SessionID, page.History, it.ID)
	if err != nil || existing == nil || !existing.Complete || existing.Item.Seq != it.Seq || len(existing.Item.Text) != it.FullSize {
		return false
	}
	return transcript.LightItem(existing.Item).Text == it.Text
}

func (d *Domain) storePage(ctx context.Context, st Store, page conversationlog.ConversationPage) error {
	var items []proto.Item
	upgradeCtx, cancelUpgrades := context.WithTimeout(ctx, 10*time.Second)
	defer cancelUpgrades()
	lookup, _ := st.(itemLookupStore)
	sameHistory := lookup != nil && page.ExpectedHistory != "" && page.ExpectedHistory == page.History
	upgrades := 0
	for i, it := range page.Items {
		// Full source text below the storage limit is worth recovering; oversized
		// output remains a reference and cannot turn a page into an unbounded fetch.
		if it.FullSize > 0 && it.FullSize <= conversationlog.MaxItemBytes && upgrades < 2 && upgradeCtx.Err() == nil {
			if sameHistory && storedItemCurrent(upgradeCtx, lookup, page, it) {
				continue
			}
			upgrades++
			var full proto.Item
			if err := d.Read(upgradeCtx, page.MachineID, "session.item", map[string]any{"session_id": page.SessionID, "item_id": it.ID}, &full); err == nil && full.ID == it.ID && full.Seq == it.Seq {
				if items == nil {
					items = slices.Clone(page.Items)
				}
				items[i] = full
			}
		}
	}
	if items != nil {
		var check Page
		err := d.Read(upgradeCtx, page.MachineID, assistantwire.DeviceSessionItems, map[string]any{"session_id": page.SessionID, "after_seq": page.ThroughSeq, "limit": 1, "lazy_images": true}, &check)
		if err == nil {
			if check.History != "" && check.History != page.History {
				return conversationlog.ErrConversationHistoryChanged
			}
			page.Items = items
		}
	}
	return st.PutConversationPage(ctx, page)
}

func ProjectHandoff(ctx context.Context, st PageStore, h *conversationlog.ConversationHistory, allowPartial bool) (Handoff, bool) {
	if h.TailSeq == nil {
		return Handoff{}, false
	}
	partial := !h.SummaryKnown || !conversationlog.Covers(h.Coverage, 0, *h.TailSeq)
	if partial && !allowPartial {
		return Handoff{}, false
	}
	rows, err := st.ConversationItems(ctx, h.MachineID, h.SessionID, h.History, 0, *h.TailSeq, 500, true)
	if err != nil {
		return Handoff{}, false
	}
	result := Handoff{Summary: h.Summary, Partial: partial}
	afterCompact := 0
	for _, row := range rows {
		if row.Item.Compact != nil {
			afterCompact = max(afterCompact, row.Item.Seq)
		}
	}
	for _, row := range rows {
		it := ProjectReply(row.Item)
		if !row.Complete {
			result.Partial = true
			if !allowPartial {
				return Handoff{}, false
			}
		}
		if !row.Complete || it.Seq <= afterCompact || it.Kind != proto.KindText || (it.Role != "user" && it.Role != "assistant") {
			continue
		}
		text := strings.TrimSpace(transcript.StripInjected(it.Text))
		if text == "" {
			continue
		}
		result.Recent = append(result.Recent, struct {
			Role string `json:"role"`
			Text string `json:"text"`
		}{it.Role, textfmt.Clip(text, 800)})
	}
	if len(result.Recent) > 12 {
		result.Recent = result.Recent[len(result.Recent)-12:]
	}
	total := 0
	for i := len(result.Recent) - 1; i >= 0; i-- {
		total += len([]rune(result.Recent[i].Text))
		if total > 6000 {
			result.Recent = result.Recent[i+1:]
			break
		}
	}
	if len(result.Recent) == 0 && result.Summary == "" {
		return Handoff{}, false
	}
	return result, true
}
