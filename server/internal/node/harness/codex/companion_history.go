package codex

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func (p *companion) loadTurns(ctx context.Context, thread string) ([]nativeTurn, error) {
	params := map[string]any{"threadId": thread, "sortDirection": "asc", "itemsView": "full", "limit": 50}
	var turns []nativeTurn
	for {
		var page struct {
			Data []nativeTurn `json:"data"`
			Next string       `json:"nextCursor"`
		}
		if err := p.wire.Call(ctx, "thread/turns/list", params, &page); err != nil {
			return nil, err
		}
		turns = append(turns, page.Data...)
		if page.Next == "" {
			return turns, nil
		}
		if params["cursor"] == page.Next {
			return nil, errors.New("app-server repeated the turn cursor")
		}
		params["cursor"] = page.Next
	}
}

func (s *companionSession) rewindIndex(p runtimeParams) int {
	if p.NumTurns > 0 && p.NumTurns <= len(s.turns) {
		return len(s.turns) - p.NumTurns
	}
	if item := cmp.Or(p.AtItem, p.ItemID); item != "" {
		return slices.Index(s.turns, s.itemTurn(item))
	}
	matches, after := 0, 0
	for i := len(s.items) - 1; i >= 0; i-- {
		item := s.items[i]
		if item.Role != "user" || item.Kind != proto.KindText {
			continue
		}
		if item.Text == p.Prompt {
			matches++
			if matches == p.Occurrence && (p.PromptsAfter == nil || *p.PromptsAfter == after) {
				turn := s.itemTurn(item.ID)
				for _, first := range s.items[:i] {
					if first.Role == "user" && first.Kind == proto.KindText && first.Facets != nil && first.Facets.TurnID == turn {
						return -1 // A steered message cannot be removed independently from its native turn.
					}
				}
				return slices.Index(s.turns, turn)
			}
		}
		after++
	}
	return -1
}

func (p *companion) rewind(ctx context.Context, s *companionSession, thread string, params runtimeParams) (any, error) {
	r := p.r
	if params.Restore != "" && params.Restore != "conversation" {
		return nil, &rpc.Error{Code: "rewind_unsupported"}
	}
	r.mu.Lock()
	busy := s.turn != "" || len(s.cards) != 0
	index := s.rewindIndex(params)
	turns := slices.Clone(s.turns)
	r.mu.Unlock()
	if busy {
		return nil, &rpc.Error{Code: "conversation_busy"}
	}
	if index < 0 {
		return nil, &rpc.Error{Code: "rewind_mismatch"}
	}
	var response threadReply
	err := p.wire.Call(ctx, "thread/revert", map[string]string{"threadId": thread, "beforeTurnId": turns[index]}, &response)
	var native *RPCError
	useRollback := errors.As(err, &native) && native.Code == -32601 // an app-server without revert rolls back instead
	if err != nil && !useRollback {
		return nil, err
	}
	if useRollback {
		if err := p.wire.Call(ctx, "thread/rollback", map[string]any{"threadId": thread, "numTurns": len(turns) - index}, &response); err != nil {
			return nil, err
		}
	} else if response.TurnsCursor != "" || index > 0 && len(response.Thread.Turns) == 0 {
		var err error
		response.Thread.Turns, err = p.loadTurns(ctx, thread)
		if err != nil {
			return nil, err
		}
	}
	retained := response.Thread.Turns
	if response.Thread.ID != thread || !slices.EqualFunc(turns[:index], retained, func(id string, t nativeTurn) bool { return id == t.ID }) {
		p.r.unhandled(s, "session.rewind", "", "invalid_rewind_response")
		return nil, &rpc.Error{Code: "rewind_mismatch"}
	}
	history := p.lockHistory(retained)
	unknown := p.restoreLocked(s, history)
	r.unlockAndSend()
	for _, item := range unknown {
		r.unhandled(s, "session.rewind", item.Type, "unknown_or_malformed_item")
	}
	return map[string]any{"prompt": params.Prompt, "restore": "conversation", "code_restored": false, "input_cleared": true}, nil
}

func (r *Runtime) read(s *companionSession, method string, p runtimeParams) (any, error) {
	r.mu.Lock()
	defer r.unlockAndSend()
	switch method {
	case "session.info":
		return s.snapshot(), nil
	case "session.unwatch":
		s.watched = false
		return nil, nil
	case "session.item", "session.image":
		for _, item := range s.items {
			if item.ID == p.ItemID {
				if method == "session.item" {
					return map[string]any{"item": item}, nil
				}
				if item.Image != nil {
					return item.Image, nil
				}
				break
			}
		}
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	end := len(s.items)
	if p.Before > 0 {
		end = min(end, p.Before-1)
	}
	start := 0
	hasMore, moreAfter := false, false
	switch {
	case method == "session.watch":
		s.watched = true
		start, reset := harness.WatchStart(p.Since, end, p.History, s.history)
		r.replay(s, start, end, reset)
		return map[string]bool{"ok": true}, nil
	case p.Through > 0:
		end = min(len(s.items), p.Through)
		start = min(max(0, p.From-1), end)
	case p.After != nil:
		start = min(max(0, *p.After), end)
		if p.History != "" && p.History != s.history {
			start = 0
		}
		moreAfter = end-start > 500
		end = min(end, start+500)
	default:
		if p.Turns > 0 && p.VisibleExchanges {
			start, _ = transcript.VisibleExchangeStart(s.items[:end], p.Turns)
		} else if p.Turns > 0 {
			turns := min(p.Turns, 10)
			for i := end - 1; i >= 0; i-- {
				item := s.items[i]
				if item.Role == "user" && item.Kind == proto.KindText {
					turns--
					if turns == 0 {
						start = i
						break
					}
				}
			}
		} else {
			limit := p.Limit
			if limit <= 0 {
				limit = 80
			}
			start = max(0, end-min(limit, 500))
		}
		hasMore = start > 0
	}
	items := append([]proto.Item{}, s.items[start:end]...)
	if p.LazyImages {
		for i, item := range items {
			items[i] = transcript.LightItem(item)
		}
	}
	result := map[string]any{"items": items, "history": s.history, "from_seq": start, "to_seq": end, "has_more": hasMore, "more_after": moreAfter}
	if p.StrictRead && p.SourceRows {
		result["strict_read"] = true
	}
	return result, nil
}

type projectedHistory struct {
	turns []nativeTurn
	rows  int
}

// lockHistory returns with Runtime.mu held for the ordered commit. Decode
// under only this companion's lock so unrelated sessions can still read.
func (p *companion) lockHistory(turns []nativeTurn) projectedHistory {
	p.historyMu.Lock()
	defer p.historyMu.Unlock()
	h := projectedHistory{turns: turns}
	for _, turn := range turns {
		for j := range turn.Items {
			item := &turn.Items[j]
			item.project(turn.ID, p.r.cfg.Clock.Now().UTC())
			item.Raw = nil
			h.rows += len(item.rows)
		}
	}
	p.r.mu.Lock()
	return h
}

func (p *companion) appendHistoryLocked(s *companionSession, h projectedHistory) []nativeItem {
	var unknown []nativeItem
	s.items = slices.Grow(s.items, h.rows)
	seen := make(map[string]bool, len(s.turns)+len(h.turns))
	for _, id := range s.turns {
		seen[id] = true
	}
	for _, turn := range h.turns {
		if !seen[turn.ID] {
			seen[turn.ID] = true
			s.turns = append(s.turns, turn.ID)
		}
		for _, item := range turn.Items {
			if !p.applyItemLocked(s, turn.ID, item, itemReplay) {
				unknown = append(unknown, item)
			}
		}
	}
	return unknown
}

func (p *companion) restoreLocked(s *companionSession, history projectedHistory) []nativeItem {
	r := p.r
	s.items, s.turns = nil, nil
	clear(s.live)
	clear(s.deltas)
	clear(s.reasoning)
	s.revision++
	s.row.LastText = ""
	s.history = s.row.SessionID + ":" + strconv.Itoa(s.revision)
	watched := s.watched
	s.watched = false
	unknown := p.appendHistoryLocked(s, history)
	s.watched = watched
	if watched {
		r.replay(s, 0, len(s.items), true)
	}
	return unknown
}

func (r *Runtime) replay(s *companionSession, start, end int, reset bool) {
	harness.ReplayWatch(start, end, reset, func(from int, final bool) (int, bool) {
		to := min(from+100, end)
		items := make([]proto.Item, 0, to-from)
		for _, item := range s.items[from:to] {
			items = append(items, transcript.LightItem(item))
		}
		r.notifyLocked("session.items", map[string]any{"session_id": s.row.SessionID, "items": items,
			"history": s.history, "from_seq": from, "to_seq": to, "more_after": final && to < end})
		return to, true
	})
	s.sent = end
}
