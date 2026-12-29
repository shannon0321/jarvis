package assistant

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

var errFeedCursor = errors.New("invalid feed cursor")

const maxFeedKinds = 32

type feedCursor struct {
	Version      int       `json:"version"`
	Conversation string    `json:"conversation"`
	Since        time.Time `json:"since"`
	Until        time.Time `json:"until"`
	AfterAt      time.Time `json:"after_at"`
	AfterID      string    `json:"after_id"`
	Desc         bool      `json:"desc,omitempty"`
	Kinds        []string  `json:"kinds,omitempty"`
	Limit        int       `json:"limit,omitempty"`
}

func parseFeedCursor(raw, conversation string) (feedCursor, error) {
	var c feedCursor
	if len(raw) > 8192 {
		return c, errFeedCursor
	}
	body, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(body, &c) != nil || c.Version != 1 || c.Conversation != conversation ||
		c.Until.IsZero() || c.AfterAt.IsZero() || c.AfterID == "" || c.AfterAt.After(c.Until) || c.Since.After(c.Until) ||
		c.Limit < 0 || c.Limit > feedPage || len(c.Kinds) > maxFeedKinds ||
		(c.Desc && !c.Since.IsZero() && !c.AfterAt.After(c.Since)) {
		return feedCursor{}, errFeedCursor
	}
	return c, nil
}

// feedPageStore is optional so legacy Store implementations retain their original
// Feed behavior. Explicit pagination needs a store with this bounded query.
type feedPageStore interface {
	FeedPage(context.Context, string, time.Time, time.Time, time.Time, string, int) ([]managerstore.FeedRow, error)
}

type feedPageFilteredStore interface {
	FeedPageFiltered(context.Context, string, managerstore.FeedPageOptions) ([]managerstore.FeedRow, error)
}

type feedRoutedAgentStore interface {
	FeedRoutedAgent(context.Context, string, string, int) ([]managerstore.FeedRow, error)
}

type feedPageQuery struct {
	Since  time.Time
	Cursor string
	Desc   bool
	Kinds  []string
	Limit  int
}

func inFeedWindow(it FeedItem, c feedCursor) bool {
	return !it.At.After(c.Until) && it.At.After(c.Since)
}

func feedRowItem(row managerstore.FeedRow) FeedItem {
	return FeedItem{ID: row.ID, Conversation: row.Conversation, At: row.At, Kind: row.Kind, Ref: row.Ref, Body: row.Body, AfterSeq: row.AfterSeq}
}

// pagedFeed preserves since and until across every page. The cursor advances by
// (at,id), never by since: old updates may fill an entire first page.
func (s *Service) pagedFeed(ctx context.Context, conversation string, since time.Time, cursor string) ([]FeedItem, string, error) {
	items, next, _, err := s.pagedFeedWith(ctx, conversation, feedPageQuery{Since: since, Cursor: cursor})
	return items, next, err
}

func (s *Service) pagedFeedWith(ctx context.Context, conversation string, q feedPageQuery) ([]FeedItem, string, bool, error) {
	limit := q.Limit
	if limit <= 0 || limit > feedPage {
		limit = feedPage
	}
	c := feedCursor{Version: 1, Conversation: conversation, Since: q.Since, Until: decisionNow(), Desc: q.Desc, Kinds: q.Kinds, Limit: limit}
	if q.Cursor != "" {
		var err error
		c, err = parseFeedCursor(q.Cursor, conversation)
		if err != nil {
			return nil, "", false, err
		}
		if c.Limit > 0 {
			limit = c.Limit
		} else {
			limit = feedPage
		}
	}
	var items []FeedItem
	if st := s.store(); st != nil {
		var rows []managerstore.FeedRow
		var err error
		if fs, ok := st.(feedPageFilteredStore); ok {
			rows, err = fs.FeedPageFiltered(ctx, conversation, managerstore.FeedPageOptions{
				Since:    c.Since,
				Until:    c.Until,
				CursorAt: c.AfterAt,
				CursorID: c.AfterID,
				Kinds:    c.Kinds,
				Desc:     c.Desc,
				Limit:    limit + 1,
			})
		} else if ps, ok := st.(feedPageStore); ok && !c.Desc && len(c.Kinds) == 0 {
			rows, err = ps.FeedPage(ctx, conversation, c.Since, c.Until, c.AfterAt, c.AfterID, limit+1)
		} else {
			return nil, "", false, errors.New("feed pagination requires a compatible store")
		}
		if err != nil {
			return nil, "", false, err
		}
		for _, row := range rows {
			items = append(items, feedRowItem(row))
		}
	} else {
		s.tasks.mu.Lock()
		for _, it := range s.tasks.feed[conversation] {
			if len(c.Kinds) > 0 && !slices.Contains(c.Kinds, it.Kind) {
				continue
			}
			if !inFeedWindow(it, c) {
				continue
			}
			if c.Desc {
				if !c.AfterAt.IsZero() && !(it.At.Before(c.AfterAt) || it.At.Equal(c.AfterAt) && it.ID < c.AfterID) {
					continue
				}
			} else {
				if !(it.At.After(c.AfterAt) || it.At.Equal(c.AfterAt) && it.ID > c.AfterID) {
					continue
				}
			}
			items = append(items, it)
		}
		s.tasks.mu.Unlock()
		slices.SortFunc(items, func(a, b FeedItem) int {
			if c.Desc {
				return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID))
			}
			return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID))
		})
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		c.AfterAt, c.AfterID = last.At, last.ID
		raw, _ := json.Marshal(c)
		next = base64.RawURLEncoding.EncodeToString(raw)
	}
	return items, next, c.Desc, nil
}

// dispatchFeedItems looks up the feed item(s) in conversation that dispatched a task/agent (routed, plan, task)
// on demand, without paging the whole conversation history.
func (s *Service) dispatchFeedItems(ctx context.Context, conversation, todoID, planID, agent string) ([]FeedItem, error) {
	if s.ensureTodosLoaded(ctx) == nil {
		todoRead := s.todos.Read()
		// A released Agent whose task closed >3 days ago is omitted from the web client's windowed todo list, so
		// callers may know only the agent session_id. Recover its todo_id and plan_id from the in-memory inventory.
		if todoID == "" && agent != "" {
			var best *Todo
			var bestLinked time.Time
			for _, t := range todoRead.Entries() {
				for _, a := range t.Agents {
					if a.SessionID != agent || a.DismissedAt != nil {
						continue
					}
					better := best == nil ||
						(best.DoneAt != nil && t.DoneAt == nil) ||
						((best.DoneAt == nil) == (t.DoneAt == nil) &&
							(a.LinkedAt.After(bestLinked) ||
								a.LinkedAt.Equal(bestLinked) && (todoClosedTime(t).After(todoClosedTime(best)) ||
									todoClosedTime(t).Equal(todoClosedTime(best)) && t.ID < best.ID)))
					if better {
						best = t
						bestLinked = a.LinkedAt
					}
				}
			}
			if best != nil {
				todoID = best.ID
				if planID == "" {
					planID = best.PlanID
				}
			}
		}
		if todoID != "" && planID == "" {
			if t := todoRead.Item(todoID); t != nil {
				planID = t.PlanID
			}
		}
		todoRead.Close()
	}
	seen := map[string]FeedItem{}
	add := func(it FeedItem) {
		if it.Conversation == conversation {
			seen[it.ID] = it
		}
	}
	if st := s.store(); st != nil {
		if todoID != "" {
			rows, err := st.FeedByRef(ctx, todoID, []string{feedRouted, feedTask}, 10)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				add(feedRowItem(row))
			}
		}
		if planID != "" {
			rows, err := st.FeedByRef(ctx, planID, []string{feedPlan}, 5)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				add(feedRowItem(row))
			}
		}
		if agent != "" {
			if rs, ok := st.(feedRoutedAgentStore); ok {
				rows, err := rs.FeedRoutedAgent(ctx, conversation, agent, 5)
				if err != nil {
					return nil, err
				}
				for _, row := range rows {
					add(feedRowItem(row))
				}
			}
		}
	} else {
		s.tasks.mu.Lock()
		for _, it := range s.tasks.feed[conversation] {
			switch it.Kind {
			case feedPlan:
				if planID != "" && it.Ref == planID {
					add(it)
				}
			case feedTask:
				if todoID != "" && it.Ref == todoID {
					add(it)
				}
			case feedRouted:
				if todoID != "" && it.Ref == todoID {
					add(it)
					continue
				}
				if agent != "" && len(it.Body) > 0 {
					var body struct {
						NewAgent string `json:"new_agent"`
					}
					if json.Unmarshal(it.Body, &body) == nil && body.NewAgent == agent {
						add(it)
					}
				}
			}
		}
		s.tasks.mu.Unlock()
	}
	items := make([]FeedItem, 0, len(seen))
	for _, it := range seen {
		items = append(items, it)
	}
	slices.SortFunc(items, func(a, b FeedItem) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID)) })
	return items, nil
}
