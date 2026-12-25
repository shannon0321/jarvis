package agyruntime

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/sessionhistory"
)

func (r *Runtime) history(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Since, Until, Cursor string
		Limit                int
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	q, err := sessionhistory.Parse(p.Since, p.Until, p.Cursor, p.Limit, time.Now())
	if err != nil {
		return nil, err
	}
	disk, scanErr := r.refreshInventory(ctx)
	r.mu.Lock()
	claimed := r.claimedConversationsLocked()
	sessions := make(map[string]row, len(r.sessions)+len(disk))
	known := make(map[string]bool, len(r.sessions)+len(claimed))
	for conv := range claimed {
		known[conv] = true
	}
	for id, s := range r.sessions {
		if !s.StartedByPersona && !s.IsSubagent && s.Conversation != "" && id == "agy-"+s.Conversation && claimed[s.Conversation] {
			continue
		}
		if r.inventoryReady || s.StartedByPersona {
			sessions[id] = s
			known[s.Conversation] = true
		}
	}
	r.mu.Unlock()
	for _, s := range disk {
		if !known[s.Conversation] {
			sessions[s.SessionID] = s
		}
	}
	items := make([]sessionhistory.Item[row], 0, len(sessions))
	for _, s := range sessions {
		if q.In(s.UpdatedAt) {
			items = append(items, sessionhistory.Item[row]{Key: sessionhistory.KeyOf(s.UpdatedAt, s.SessionID), V: r.listRow(s)})
		}
	}
	after, _ := sessionhistory.DecodeCursor(q.Cursor)
	items = sessionhistory.After(sessionhistory.Sorted(items), after)
	page, next := sessionhistory.Merge([]sessionhistory.Part[row]{{Items: items}}, q.Limit)
	rows := make([]row, 0, len(page))
	for _, item := range page {
		rows = append(rows, item.V)
	}
	out := map[string]any{"rows": rows, "complete": scanErr == nil}
	if next != nil {
		out["next_cursor"] = sessionhistory.EncodeCursor(*next)
	}
	return out, nil
}
