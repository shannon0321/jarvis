package claude

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type input struct {
	id, client, text, context   string
	images                      []proto.Image
	queued, recorded, cancelled bool
	uncertain                   error
	uncertainAt                 time.Time
}

// errUncertain answers an input whose write failed midway: Claude may have it.
var errUncertain = &rpc.Error{Code: "assistant_delivery_unknown", Message: "assistant_delivery_unknown",
	Data: json.RawMessage(`{"delivered":"unknown"}`)}

// uncertainFor is how long an uncertain input keeps its session from moving to another runner: a turn it started would
// have shown by then. The answer to a repeat stays uncertain.
const uncertainFor = 2 * time.Minute

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Source    *imageSource    `json:"source,omitempty"`
	receipt   *proto.WorkReceipt
	synthetic bool
}

type imageSource struct {
	Type string `json:"type"`
	Mime string `json:"media_type"`
	Data string `json:"data"`
}

func (i *input) message() any {
	content := make([]block, 0, 2+len(i.images))
	for _, text := range []string{i.context, i.text} {
		if text != "" {
			content = append(content, block{Type: "text", Text: text})
		}
	}
	for _, img := range i.images {
		content = append(content, block{Type: "image", Source: &imageSource{Type: "base64", Mime: img.Mime, Data: img.Data}})
	}
	return map[string]any{"type": "user", "uuid": i.id, "message": map[string]any{"role": "user", "content": content}, "parent_tool_use_id": nil}
}

func (c *connection) send(ctx context.Context, s *session, p params) (any, error) {
	if len(p.Images) > proto.ImagesPerMessage {
		return nil, refuse(proto.CodeImagesOverLimit)
	}
	for _, image := range p.Images {
		if image.Data == "" || image.Mime != "image/png" && image.Mime != "image/jpeg" {
			return nil, refuse("invalid_image")
		}
		if _, err := base64.StdEncoding.DecodeString(image.Data); err != nil {
			return nil, refuse("invalid_image")
		}
	}
	if p.Text == "" && len(p.Images) == 0 {
		return nil, refuse("empty_input")
	}
	ctx, release, err := c.beginInputRPC(ctx, s)
	if err != nil {
		return nil, rpc.NotSent(err)
	}
	defer release()
	s.mu.Lock()
	if s.row.Archived {
		s.mu.Unlock()
		return nil, refuse("conversation_archived")
	}
	if prior := s.findInput(p.ClientMsgID); prior != nil && !prior.cancelled {
		queued := !prior.recorded
		err := prior.uncertain
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return delivery(queued), nil
	}
	w := s.worker
	s.mu.Unlock()
	if w == nil {
		if err := c.open(s); err != nil {
			return nil, err
		}
		s.mu.Lock()
		w = s.worker
		s.mu.Unlock()
		if w == nil {
			return nil, refuse("offline")
		}
	}
	in := &input{id: uuid(), client: p.ClientMsgID, text: p.Text, context: p.Context, images: p.Images}
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return nil, rpc.NotSent(err)
	}
	in.queued = s.turn != ""
	s.sent[in.id] = in
	if w.matcher != nil {
		if in.queued {
			s.recovery.unsafe = true
		} else {
			s.recovery = recoveryState{unsafe: len(in.images) > 0 || strings.TrimSpace(in.text) == ""}
			s.recovery.tracker.RecordUserInput(in.text, nil)
		}
	}
	if in.queued {
		s.order = append(s.order, in.id)
		s.updateQueue()
	} else {
		c.begin(s, in.id)
	}
	timeout := c.cfg.ControlTimeout
	if !w.firstInputWritten {
		timeout = max(timeout, startupTimeout)
	}
	s.mu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := w.write(writeCtx, in.message()); err != nil {
		s.mu.Lock()
		if !in.recorded {
			in.uncertain, in.uncertainAt = errUncertain, c.cfg.Clock.Now()
		}
		s.mu.Unlock()
		return nil, errUncertain
	}
	s.mu.Lock()
	w.firstInputWritten = true
	if ctx.Err() != nil {
		s.mu.Unlock()
		return nil, &rpc.Error{Code: "assistant_delivery_unknown", Data: json.RawMessage(`{"delivered":"unknown"}`)}
	}
	if !in.queued && !in.cancelled {
		c.recordInput(s, in)
	}
	queued := !in.recorded
	s.mu.Unlock()
	if s.modelResult == nil {
		c.publish()
	}
	return delivery(queued), nil
}

func delivery(queued bool) map[string]any {
	if queued {
		return map[string]any{"queued": true}
	}
	return map[string]any{"accepted": true, "delivered": "sent"}
}

func (s *session) findInput(client string) *input {
	if client != "" {
		for _, in := range s.sent {
			if in.client == client && !in.cancelled {
				return in
			}
		}
	}
	return nil
}

func (c *connection) begin(s *session, id string) {
	if s.turn == "" {
		if s.row.ModelFallback != nil && s.row.ModelFallback.Scope != "" && s.row.ModelFallback.Scope != "session" {
			s.row.ModelFallback = nil
		}
		s.turn = cmp.Or(id, uuid())
		now := c.cfg.Clock.Now()
		s.setFacets(func(f *proto.SessionFacets) { f.Turn = &proto.TurnState{ID: s.turn, StartedAt: now, Open: true} })
		s.row.Status, s.row.UpdatedAt = proto.StatusWorking, now
		s.row.SetTurnPhase(proto.TurnPhaseSubmitting, "")
		s.row.TurnError, s.row.TurnErrorKind, s.row.TurnErrorCode, s.row.TurnErrorResetsAt = "", "", "", nil
	}
}

func (c *connection) recordInput(s *session, in *input) {
	if in.recorded || in.cancelled {
		return
	}
	in.recorded = true
	in.uncertain = nil
	c.begin(s, in.id)
	if s.modelResult == nil && s.row.StartPhase() != "" && s.row.StartPhase() != proto.StartFirstInput {
		s.row.SetStartPhase(proto.StartFirstInput)
		_ = c.peer.Notify(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: s.row.SessionID, Phase: s.row.StartPhase()})
	}
	in.queued = in.queued && s.liveTurn.Turn != 0
	if !in.queued {
		c.sendDelta(s, "", "answer", "")
		seq := uint32(len(s.items[""]) + 1)
		s.liveTurn = proto.LiveAnchor{Turn: seq, NativeInputID: in.id, ClientMessageID: in.client}
		if s.modelResult == nil {
			_ = c.peer.Notify(proto.EventTurnStarted, proto.TurnBoundary{SessionID: s.row.SessionID, Turn: seq, InputSeq: seq, ClientMessageID: in.client})
		}
	}
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return id == in.id })
	s.updateQueue()
	facet := func() *proto.ItemFacets {
		return &proto.ItemFacets{Input: &proto.InputFacet{Via: proto.InputViaTyped}}
	}
	if in.text != "" {
		c.append(s, "", in.id, proto.Item{Role: "user", Kind: proto.KindText, Text: in.text, ClientMsgID: in.client, Queued: in.queued, Facets: facet()})
	}
	for _, img := range in.images {
		c.append(s, "", in.id, proto.Item{Role: "user", Kind: proto.KindImage, Image: &img, ClientMsgID: in.client, Queued: in.queued, Facets: facet()})
	}
	if s.modelResult == nil { // a launcher check's session is no one's (check)
		s.promptTitle(in.text)
		c.keepLogged(s.record()) // used now: a restart lists it for as long again (store.go)
	}
}

// promptTitle titles s after its first message while nobody named it, as the node titles any Claude session without a
// title of its own (title_source "prompt", which Persona's naming replaces once it has a better one); s.mu is held.
func (s *session) promptTitle(text string) {
	if s.row.Title != untitled || s.row.TitleManual {
		return
	}
	if title := harness.PromptTitle(text); title != "" {
		s.row.Title, s.row.TitleSource = title, proto.TitleSourcePrompt
	}
}

func (s *session) updateQueue() {
	s.row.Queued = make([]string, 0, len(s.order))
	for _, id := range s.order {
		s.row.Queued = append(s.row.Queued, s.sent[id].text)
	}
}

func (s *session) discardQueue() {
	for _, id := range s.order {
		in := s.sent[id]
		if in.uncertain == nil {
			in.cancelled = true
		}
	}
	s.order, s.row.Queued = nil, nil
}

type cancellation struct {
	Cancelled bool `json:"cancelled"`
}

func (c *connection) cancelInput(ctx context.Context, s *session, p params) (cancellation, error) {
	s.mu.Lock()
	in := s.sent[p.MessageUUID]
	if in == nil {
		in = s.findInput(p.ClientMsgID)
	}
	w := s.worker
	if in == nil || w == nil || in.recorded || in.cancelled || !in.queued {
		s.mu.Unlock()
		return cancellation{}, nil
	}
	s.mu.Unlock()
	raw, err := w.control(ctx, c.cfg.ControlTimeout, map[string]any{"subtype": "cancel_async_message", "message_uuid": in.id})
	if err != nil {
		return cancellation{}, err
	}
	var result cancellation
	if err := json.Unmarshal(raw, &result); err != nil {
		return cancellation{}, err
	}
	if result.Cancelled {
		s.mu.Lock()
		in.cancelled = true
		s.order = slices.DeleteFunc(s.order, func(id string) bool { return id == in.id })
		s.updateQueue()
		s.mu.Unlock()
		c.publishSoon()
	}
	return result, nil
}

type page struct {
	SessionID string       `json:"session_id"`
	Items     []proto.Item `json:"items"`
	History   string       `json:"history"`
	FromSeq   int          `json:"from_seq"`
	ToSeq     int          `json:"to_seq"`
	More      bool         `json:"more"`
	MoreAfter bool         `json:"more_after,omitempty"`
	HasMore   *bool        `json:"has_more,omitempty"`
}

func (c *connection) append(s *session, child, native string, item proto.Item) {
	items := s.items[child]
	item.Seq = len(items) + 1
	item.ID = strconv.Itoa(item.Seq)
	item.TS = c.cfg.Clock.Now()
	if item.Facets == nil {
		item.Facets = &proto.ItemFacets{}
	}
	item.Facets.TurnID = s.turn
	if child != "" {
		item.Facets.ParentID = child
	}
	s.items[child] = append(items, item)
	if child == "" {
		s.nativeIDs[item.ID] = native
		s.row.Rev++
		s.row.UpdatedAt = item.TS
		if item.Kind == proto.KindText && item.Text != "" {
			s.row.LastText = shortText(item.Text)
		}
	}
	if s.watches[child] {
		c.push(s, child, item.Seq-1, item.Seq, false)
	}
}

func (c *connection) push(s *session, child string, from, to int, moreAfter bool) {
	items := lightItems(s.items[child][from:to], true)
	id := s.row.SessionID
	if child != "" {
		id += "@" + child
	}
	_ = c.peer.NotifyContext(c.ctx, "session.items", page{SessionID: id, Items: items, History: s.history, FromSeq: from, ToSeq: to, MoreAfter: moreAfter})
}

func (c *connection) replay(s *session, child string, start, end int, reset bool) {
	harness.ReplayWatch(start, end, reset, func(from int, final bool) (int, bool) {
		to := min(from+100, end)
		c.push(s, child, from, to, final && to < end)
		return to, true
	})
}

func lightItems(items []proto.Item, lazy bool) []proto.Item {
	out := make([]proto.Item, 0, len(items))
	for _, it := range items {
		if lazy && it.Image != nil {
			it.Image = it.Image.Placeholder()
		}
		maxText := 24 << 10
		if it.Kind == proto.KindToolResult {
			maxText = 4 << 10
		}
		if len(it.Text) > maxText {
			it.FullSize, it.Text = len(it.Text), it.Text[:maxText]
		}
		out = append(out, it)
	}
	return out
}

func (c *connection) read(method string, s *session, child string, p params) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stored && child == "" && c.cfg.Transcript != nil {
		// Its conversation is its transcript's until something runs it again (open does the same). The node reads
		// that itself once it has found the file; a session that moved here from another runner may be asked first.
		_ = s.restoreTranscript(c.transcriptPath(s))
	}
	if child != "" && s.items[child] == nil && !slices.ContainsFunc(s.row.Subagents, func(a proto.Subagent) bool { return a.ID == child }) {
		return nil, refuse("not_found")
	}
	items := s.items[child]
	switch method {
	case "session.watch":
		from, reset := harness.WatchStart(p.SinceSeq, len(items), p.History, s.history)
		s.watches[child] = true
		c.replay(s, child, from, len(items), reset)
		return map[string]bool{"ok": true}, nil
	case "session.unwatch":
		delete(s.watches, child)
		return nil, nil
	case "session.item", "session.image":
		i, err := strconv.Atoi(p.ItemID)
		if err != nil || i < 1 || i > len(items) {
			return nil, refuse("not_found")
		}
		it := items[i-1]
		if method == "session.image" {
			if it.Image == nil {
				return nil, refuse("not_found")
			}
			return it.Image, nil
		}
		return map[string]any{"item": it}, nil
	}
	n := len(items)
	limit := min(cmp.Or(max(p.Limit, 0), 80), 500)
	var from, to int
	var more bool
	switch {
	case p.FromSeq > 0 || p.ThroughSeq > 0:
		from = min(max(0, p.FromSeq-1), n)
		end := min(max(from, cmp.Or(p.ThroughSeq, n)), n)
		to = min(from+limit, end)
		more = to < end
	case p.AfterSeq != nil:
		from = min(max(*p.AfterSeq, 0), n)
		to = min(from+limit, n)
		more = to < n
	default:
		to = n
		if p.BeforeSeq > 0 {
			to = min(p.BeforeSeq-1, n)
		}
		from = max(0, to-limit)
		if p.Turns > 0 && p.VisibleExchanges {
			from, _ = transcript.VisibleExchangeStart(items[:to], p.Turns)
		} else if p.Turns > 0 {
			turns, last := 0, ""
			for i := to - 1; i >= from; i-- {
				turn := items[i].Facets.TurnID
				if turn != "" && turn != last {
					turns++
					last = turn
					if turns > p.Turns {
						from = i + 1
						break
					}
				}
			}
		}
		more = from > 0
	}
	toSeq := n
	if p.AfterSeq != nil || p.FromSeq > 0 || p.ThroughSeq > 0 || p.VisibleExchanges && p.BeforeSeq > 0 {
		toSeq = to
	}
	out := page{SessionID: p.ID, Items: lightItems(items[from:to], p.LazyImages), History: s.history, FromSeq: from, ToSeq: toSeq, More: more}
	if p.AfterSeq != nil {
		out.MoreAfter = more
	} else if p.FromSeq == 0 && p.ThroughSeq == 0 {
		out.HasMore = &more
	}
	return out, nil
}

func (c *connection) history(p params) (any, error) {
	rows, _ := c.list()
	slices.SortFunc(rows, func(a, b proto.Session) int {
		if order := b.UpdatedAt.Compare(a.UpdatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
	rows = slices.DeleteFunc(rows, func(row proto.Session) bool {
		return row.UpdatedAt.Before(p.Since) || !p.Until.IsZero() && !row.UpdatedAt.Before(p.Until)
	})
	from := 0
	if p.Cursor != "" {
		at := slices.IndexFunc(rows, func(row proto.Session) bool { return row.SessionID == p.Cursor })
		if at < 0 {
			return nil, refuse("invalid_cursor")
		}
		from = at + 1
	}
	to := min(from+min(cmp.Or(max(p.Limit, 0), 200), 500), len(rows))
	next := ""
	if to < len(rows) {
		next = rows[to-1].SessionID
	}
	return map[string]any{"rows": rows[from:to], "next_cursor": next, "complete": false}, nil
}

func shortText(text string) string {
	runes := []rune(text)
	return string(runes[:min(len(runes), 240)])
}
