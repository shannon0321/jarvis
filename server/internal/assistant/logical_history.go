package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func visibleSegments(c *managerstore.LogicalConversation) []conversationlog.Segment {
	out := make([]conversationlog.Segment, 0, len(c.Segments))
	for _, seg := range c.Segments {
		if seg.State == "active" || seg.State == "retired" {
			out = append(out, seg)
		}
	}
	return out
}

func (s *Service) physicalHistoryCall(ctx context.Context, machine, method string, p map[string]any, out any) error {
	ctx = context.WithValue(ctx, logicalSourceKey{}, true)
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var params historyParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return err
	}
	data, handled, err := s.historyCall(ctx, machine, method, raw, params)
	if !handled {
		return s.transcriptHistory.ReadLogicalSegment(ctx, machine, method, raw, out)
	}
	if err != nil {
		return err
	}
	return history.Deliver(data, out)
}

func (s *Service) logicalHistoryCall(ctx context.Context, st logicalConversationStore, c *managerstore.LogicalConversation, method string, raw json.RawMessage) (json.RawMessage, error) {
	var p historyParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if method == "session.item" || method == "session.image" {
		return s.logicalFullItem(ctx, c, method, p)
	}
	if method == DeviceAssistantHandoff {
		p.Turns, p.LazyImages = 6, true
		page, err := s.logicalHistoryPage(ctx, st, c, p)
		if err != nil {
			return nil, err
		}
		h := mainHandoff{Partial: page.Partial}
		if hs, ok := s.store().(conversationHistoryStore); ok {
			segs := visibleSegments(c)
			for i := len(segs) - 1; i >= 0; i-- {
				seg := segs[i]
				source, e := hs.ConversationHistory(ctx, seg.MachineID, seg.SessionID)
				if e != nil {
					return nil, e
				}
				if source != nil && source.SummaryKnown {
					h.Summary = source.Summary
					break
				}
			}
		}
		for _, it := range page.Items {
			if it.Kind != proto.KindText || (it.Role != "user" && it.Role != "assistant") || prompts.DecisionDelivery(it) != nil {
				continue
			}
			if !conversationlog.PayloadComplete(it) {
				h.Partial = true
				continue
			}
			text := strings.TrimSpace(transcript.StripInjected(it.Text))
			if text == "" {
				continue
			}
			h.Recent = append(h.Recent, struct {
				Role string `json:"role"`
				Text string `json:"text"`
			}{it.Role, clip(text, 800)})
		}
		if len(h.Recent) > 12 {
			h.Recent = h.Recent[len(h.Recent)-12:]
		}
		return json.Marshal(h)
	}
	if p.UserInputs {
		return s.logicalUserInputs(ctx, st, c, p)
	}
	page, err := s.logicalHistoryPage(ctx, st, c, p)
	if err != nil {
		return nil, err
	}
	s.receipts(c.MachineID, c.SessionID).Attach(ctx, page.Items)
	return json.Marshal(page)
}

func (s *Service) logicalFullItem(ctx context.Context, c *managerstore.LogicalConversation, method string, p historyParams) (json.RawMessage, error) {
	segs := visibleSegments(c)
	if len(segs) == 0 {
		return nil, logicalRefusal(ctx, "unavailable")
	}
	seg, source := segs[0], p.ItemID
	if id, item, ok := proto.ParseSegmentItemID(p.ItemID); ok {
		for _, candidate := range segs {
			if candidate.Ordinal > 1 && candidate.ID == id {
				seg, source = candidate, item
				break
			}
		}
	}
	st, ok := s.store().(logicalConversationStore)
	if !ok {
		return nil, logicalRefusal(ctx, "unavailable")
	}
	check := func() error {
		var tail historyPage
		if err := s.physicalHistoryCall(ctx, seg.MachineID, DeviceSessionItems, map[string]any{"session_id": seg.SessionID, "limit": 1, "lazy_images": true, "strict_read": p.Strict}, &tail); err != nil {
			return err
		}
		if tail.History == "" {
			return logicalRefusal(ctx, "missing_generation")
		}
		if err := st.ObserveConversationSource(ctx, seg.MachineID, seg.SessionID, tail.History); err != nil {
			return err
		}
		return s.checkLogicalRead(ctx, st, c)
	}
	if err := check(); err != nil {
		return nil, err
	}
	params := map[string]any{"session_id": seg.SessionID, "item_id": source, "strict_read": p.Strict}
	// Fetch the item first even for images: prove it is inside the frozen public
	// range before fetching or returning its bytes through a scoped logical link.
	var it proto.Item
	if err := s.physicalHistoryCall(ctx, seg.MachineID, "session.item", params, &it); err != nil {
		return nil, err
	}
	projected, ok, err := seg.Project(it, c.MachineID, c.SessionID, c.History)
	if err != nil {
		return nil, err
	}
	if !ok || projected.ID != p.ItemID {
		return nil, logicalRefusal(ctx, "private_segment")
	}
	if method == "session.image" {
		var image proto.Image
		if err := s.physicalHistoryCall(ctx, seg.MachineID, method, params, &image); err != nil {
			return nil, err
		}
		if err := check(); err != nil {
			return nil, err
		}
		return json.Marshal(image)
	}
	if err := check(); err != nil {
		return nil, err
	}
	return json.Marshal(s.receipts(c.MachineID, c.SessionID).Item(ctx, projected))
}

// Physical line intervals, not normalized-item counts, compose the public cursor.
// A second read of the root detects activation or source rewrites during a page.
func (s *Service) logicalHistoryPage(ctx context.Context, st logicalConversationStore, c *managerstore.LogicalConversation, p historyParams) (historyPage, error) {
	var missing error
	page, err := p.LogicalPage(c.MachineID, c.SessionID, c.History, visibleSegments(c), func(seg conversationlog.Segment, params map[string]any) (historyPage, error) {
		var source historyPage
		if err := s.physicalHistoryCall(ctx, seg.MachineID, DeviceSessionItems, params, &source); err != nil {
			// An older Node could accept a successor before its first rollout
			// existed. Only a reader opening the chat may preview the frozen
			// prefix. It cannot stand in for the target on a catch-up or a handoff.
			if asksForRows(ctx) && !p.Strict && p.After == nil && p.Through == nil && p.Before == nil &&
				c.Switch == nil && seg.State == "active" && seg.Offset > 0 && missingTranscript(err) {
				missing = err
				return historyPage{Partial: true}, nil
			}
			return source, err
		}
		if source.History == "" {
			// Only a prepared successor can become a noninitial active segment.
			if p.Strict || seg.Ordinal <= 1 || seg.State != "active" || seg.FrozenEnd != nil ||
				seg.SourceHistory != "" || !source.UnversionedEmpty() {
				return source, logicalRefusal(ctx, "missing_generation")
			}
			if _, older := params["before_seq"]; older {
				// The node also uses this reply for a missing source on older reads.
				var latest historyPage
				probe := map[string]any{"session_id": seg.SessionID, "limit": 1, "lazy_images": true}
				if err := s.physicalHistoryCall(ctx, seg.MachineID, DeviceSessionItems, probe, &latest); err != nil || !latest.UnversionedEmpty() {
					return source, logicalRefusal(ctx, "missing_generation")
				}
			}
			// The native (0, 0] span projects to the handoff point. No native
			// generation is recorded until the first versioned page arrives.
			source.FromSeq, source.ToSeq = new(0), new(0)
		}
		if source.History != seg.SourceHistory {
			return source, st.ObserveConversationSource(ctx, seg.MachineID, seg.SessionID, source.History)
		}
		return source, nil
	})
	if err != nil {
		return page, err
	}
	if missing != nil && len(page.Items) == 0 {
		return historyPage{}, missing
	}
	return page, s.checkLogicalRead(ctx, st, c)
}

func missingTranscript(err error) bool {
	var re *rpc.Error
	var data struct{ Reason string }
	return errors.As(err, &re) && re.Code == proto.CodeNotFound &&
		json.Unmarshal(re.Data, &data) == nil && data.Reason == proto.NotFoundNoTranscript
}

func (s *Service) checkLogicalRead(ctx context.Context, st logicalConversationStore, c *managerstore.LogicalConversation) error {
	latest, err := st.LogicalConversation(ctx, c.MachineID, c.SessionID)
	if err != nil {
		return err
	}
	if latest == nil || latest.Deleted {
		return managerstore.ErrConversationDeleted
	}
	before, _ := c.Active()
	after, _ := latest.Active()
	if latest.Epoch != c.Epoch || latest.History != c.History ||
		(before.FrozenEnd == nil) != (after.FrozenEnd == nil) || intValue(before.FrozenEnd) != intValue(after.FrozenEnd) {
		s.logicalChanged()
		return managerstore.ErrConversationHistoryChanged
	}
	return nil
}

func (s *Service) feedTailSeq(ctx context.Context, machine, session string) *int {
	history := s.historyDB(ctx)
	current := func(h *conversationlog.ConversationHistory) bool {
		row, known := s.historySession(ctx, h.MachineID, h.SessionID)
		return known && s.historyMatches(h, row.Rev)
	}
	if st, ok := s.store().(logicalConversationStore); ok {
		c, err := s.physicalLogicalConversation(ctx, st, machine, session)
		if err != nil {
			return nil
		}
		if c != nil {
			active, _ := c.Active()
			if seq := s.transcriptHistory.TailSeq(ctx, history, active, current); s.checkLogicalRead(ctx, st, c) == nil {
				return seq
			}
			return nil
		}
	}
	return s.transcriptHistory.TailSeq(ctx, history, conversationlog.Segment{MachineID: machine, SessionID: session}, current)
}

func (s *Service) logicalUserInputs(ctx context.Context, st logicalConversationStore, c *managerstore.LogicalConversation, p historyParams) (json.RawMessage, error) {
	out, err := history.LogicalInputs(ctx, c.History, visibleSegments(c), s.physicalHistoryCall, st.ObserveConversationSource)
	if err != nil {
		return nil, err
	}
	if err := s.checkLogicalRead(ctx, st, c); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
