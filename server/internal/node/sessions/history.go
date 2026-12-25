package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionhistory"
)

// Sessions active in a time window, archived, finished and offline ones too (sessions.history; AGENTS/protocol/protocol.md
// "Session history"). The live list keeps only the recent: Claude transcripts of the last 7 days (the 80 newest),
// Codex rollouts of the last 14, and what each runtime chooses to push (the SDK's rt.recent: 7 days, 80). An
// extension reading the user's past sessions sees nothing older that way, so this lists by the window instead: the
// node reads its own Claude Code and Codex records with no age or count limit, and asks every runtime that declares
// caps.history. History rows are only read: they never enter the live list.

const runtimeHistoryTimeout = 30 * time.Second

// HistorySources reads the node's local history and the ready native runtimes.
type HistorySources interface {
	ClaudeHistory(sessionhistory.Query) []sessionhistory.Item[sessionhistory.Row]
	CodexHistory(sessionhistory.Query) []sessionhistory.Item[sessionhistory.Row]
	HistoryRuntimes(func(HistoryRuntime) bool)
	HistoryBlocked(id, cwd string) bool
}

type HistoryRuntime interface {
	HistoryCapability() (id string, supported bool)
	ReadHistory(context.Context, sessionhistory.Query) (RuntimeHistoryPage, error)
	NormalizeHistory([]proto.Session) []proto.Session
	EnrichHistoryRow(*proto.Session, json.RawMessage)
}

type RuntimeHistoryPage struct {
	Rows       []json.RawMessage `json:"rows"`
	NextCursor string            `json:"next_cursor"`
	Complete   bool              `json:"complete"`
}

type historyParams struct {
	Since   string `json:"since"`
	Until   string `json:"until"`
	Cursor  string `json:"cursor"`
	Limit   int    `json:"limit"`
	Source  string `json:"source"`
	Runtime string `json:"runtime"`
}

// History answers sessions.history: one page of every source's sessions in the window (or of the one source
// asked), merged newest first, and how each source answered.
func (d *Domain) History(ctx context.Context, raw json.RawMessage, sources HistorySources) (sessionhistory.Answer, error) {
	var p historyParams
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return sessionhistory.Answer{}, errors.New("sessions.history: malformed params")
	}
	q, err := sessionhistory.Parse(p.Since, p.Until, p.Cursor, p.Limit, d.now())
	if err != nil {
		return sessionhistory.Answer{}, err
	}
	switch p.Source {
	case "", sessionhistory.SourceClaude, sessionhistory.SourceCodex, sessionhistory.SourceRuntime:
	default:
		return sessionhistory.Answer{}, errors.Join(sessionhistory.ErrInvalid, errors.New("unknown source "+p.Source))
	}
	after, _ := sessionhistory.DecodeCursor(q.Cursor) // Parse checked it
	wants := func(source string) bool { return p.Source == "" || p.Source == source }
	ans := sessionhistory.Answer{Rows: []sessionhistory.Row{}, Complete: true}
	var parts []sessionhistory.Part[sessionhistory.Row]
	if wants(sessionhistory.SourceClaude) {
		parts = append(parts, sessionhistory.Part[sessionhistory.Row]{Items: sessionhistory.After(sources.ClaudeHistory(q), after)})
		ans.Sources = append(ans.Sources, sessionhistory.SourceState{Source: sessionhistory.SourceClaude, Honored: true, Complete: true})
	}
	if wants(sessionhistory.SourceCodex) {
		parts = append(parts, sessionhistory.Part[sessionhistory.Row]{Items: sessionhistory.After(sources.CodexHistory(q), after)})
		ans.Sources = append(ans.Sources, sessionhistory.SourceState{Source: sessionhistory.SourceCodex, Honored: true, Complete: true})
	}
	if wants(sessionhistory.SourceRuntime) {
		for h := range sources.HistoryRuntimes {
			id, supported := h.HistoryCapability()
			if p.Runtime != "" && p.Runtime != id {
				continue
			}
			part, state := runtimeHistory(ctx, h, id, supported, q, after, sources.HistoryBlocked)
			parts = append(parts, part)
			ans.Sources = append(ans.Sources, state)
		}
	}
	for _, s := range ans.Sources {
		ans.Complete = ans.Complete && s.Honored && s.Complete
	}
	page, next := sessionhistory.Merge(parts, q.Limit)
	for _, it := range page {
		ans.Rows = append(ans.Rows, it.V)
	}
	if next != nil {
		ans.NextCursor = sessionhistory.EncodeCursor(*next)
	}
	return ans, nil
}

// HistoryItem is a row of this node's with its key in the node's order.
func HistoryItem(r sessionhistory.Row) sessionhistory.Item[sessionhistory.Row] {
	return sessionhistory.Item[sessionhistory.Row]{Key: sessionhistory.KeyOf(r.At(), r.NodeKey()), V: r}
}

// runtimeHistory asks one runtime for the page: not at all when it does not declare caps.history. A session the live
// list leaves out for a blocked folder (blocked) is in no page either; it is dropped before paging, so a page stays full.
func runtimeHistory(ctx context.Context, h HistoryRuntime, id string, supported bool, q sessionhistory.Query, after *sessionhistory.Key, blocked func(sid, cwd string) bool) (sessionhistory.Part[sessionhistory.Row], sessionhistory.SourceState) {
	state := sessionhistory.SourceState{Source: sessionhistory.SourceRuntime, Runtime: id}
	if !supported {
		state.Reason = sessionhistory.ReasonUnsupported
		return sessionhistory.Part[sessionhistory.Row]{}, state
	}
	fetch := func(ctx context.Context, sub sessionhistory.Query) (sessionhistory.Page[sessionhistory.Row], error) {
		cctx, cancel := context.WithTimeout(ctx, runtimeHistoryTimeout)
		defer cancel()
		res, err := h.ReadHistory(cctx, sub)
		if err != nil {
			return sessionhistory.Page[sessionhistory.Row]{}, err
		}
		page := sessionhistory.Page[sessionhistory.Row]{NextCursor: res.NextCursor, Complete: res.Complete}
		// Keyed by the runtime's own ids and times, before normalizing: its order goes by them. A deleted session is
		// in no history; a row that does not read is dropped, as a list drops it.
		type decodedRow struct {
			row sessionhistory.Row
			raw json.RawMessage
		}
		rows := map[string]decodedRow{}
		var sessions []proto.Session
		for _, raw := range res.Rows {
			r, deleted, err := sessionhistory.RuntimeRow(raw)
			if err != nil || deleted || r.Session.SessionID == "" {
				continue
			}
			r.Session.PaneID = "" // a pane is the live list's (runtimes_events.go), never a past session's
			r.Source, r.Runtime = sessionhistory.SourceRuntime, id
			if _, dup := rows[r.Session.SessionID]; dup {
				continue
			}
			rows[r.Session.SessionID] = decodedRow{row: r, raw: raw}
			sessions = append(sessions, r.Session)
		}
		for _, s := range h.NormalizeHistory(sessions) {
			entry := rows[s.SessionID]
			r := entry.row
			key := sessionhistory.KeyOf(r.At(), r.NodeKey())
			if page.Reached == nil || page.Reached.Before(key) {
				page.Reached = &key // read, left out or not: the page goes on past it (Merge)
			}
			if blocked(s.SessionID, s.Cwd) {
				continue
			}
			h.EnrichHistoryRow(&s, entry.raw)
			s.Archived = r.Session.Archived
			r.Session = s
			page.Items = append(page.Items, sessionhistory.Item[sessionhistory.Row]{Key: key, V: r})
		}
		return page, nil
	}
	part, complete, err := sessionhistory.Collect(ctx, fetch, q, after, q.Limit)
	if err != nil {
		state.Reason = sessionhistory.ReasonFailed
		return sessionhistory.Part[sessionhistory.Row]{}, state
	}
	state.Honored, state.Complete = true, complete
	return part, state
}
