package assistant

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"
)

func pageItems(t *testing.T, out map[string]any) []FeedItem {
	t.Helper()
	raw, err := json.Marshal(out["items"])
	if err != nil {
		t.Fatal(err)
	}
	var items []FeedItem
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	return items
}

func TestFeedPaginationCursorRoundtrip(t *testing.T) {
	s, _ := newTaskService(t)
	old := time.Now().UTC().Add(-3 * time.Hour)
	since := old.Add(time.Hour)
	body, _ := json.Marshal(map[string]any{"text": "Old progress"})
	s.tasks.mu.Lock()
	// Reverse insertion order also verifies store-less (at,id) ordering and
	// tie-breaking, rather than relying on the map's append order.
	for i := 499; i >= 0; i-- {
		s.tasks.feed["page-chat"] = append(s.tasks.feed["page-chat"], FeedItem{ID: fmt.Sprintf("page-%03d", i), Conversation: "page-chat", At: since.Add(time.Second), Kind: feedNotice, Body: body})
	}
	s.tasks.feed["page-chat"] = append(s.tasks.feed["page-chat"], FeedItem{ID: "new-progress", Conversation: "page-chat", At: since.Add(time.Minute), Kind: feedNotice, Body: json.RawMessage(`{"text":"New progress"}`)})
	s.tasks.mu.Unlock()
	path := "/api/v1/assistant/conversations/page-chat/feed"
	code, first := inboxCall(t, s, "GET", path+"?paginate=1&since="+url.QueryEscape(since.Format(time.RFC3339Nano)), "")
	if code != 200 {
		t.Fatalf("first page: %d %v", code, first)
	}
	items := pageItems(t, first)
	cursor, ok := first["next_cursor"].(string)
	if len(items) != 500 || !ok || cursor == "" || items[0].ID != "page-000" || items[499].ID != "page-499" {
		t.Fatalf("first page: %d items, cursor %q", len(items), cursor)
	}
	window, err := parseFeedCursor(cursor, "page-chat")
	if err != nil || !window.Since.Equal(since) {
		t.Fatalf("cursor window: %+v %v", window, err)
	}
	s.tasks.mu.Lock()
	s.tasks.feed["page-chat"] = append(s.tasks.feed["page-chat"], FeedItem{ID: "after-window", Conversation: "page-chat", At: window.Until.Add(time.Second), Kind: feedNotice})
	s.tasks.mu.Unlock()
	code, second := inboxCall(t, s, "GET", path+"?cursor="+url.QueryEscape(cursor), "")
	more := pageItems(t, second)
	if code != 200 || len(more) != 1 || more[0].ID != "new-progress" || second["next_cursor"] != "" {
		t.Fatalf("second page: %d %v", code, second)
	}
	if len(items)+len(more) != 501 {
		t.Fatal("updated old cards starved new progress")
	}
	_, legacy := inboxCall(t, s, "GET", path+"?since="+url.QueryEscape(since.Format(time.RFC3339Nano)), "")
	if _, present := legacy["next_cursor"]; present {
		t.Fatal("legacy response acquired pagination fields")
	}
	for _, query := range []string{"cursor=", "cursor=invalid", "cursor=" + url.QueryEscape(cursor) + "&since=" + url.QueryEscape(since.Format(time.RFC3339Nano))} {
		if code, _ := inboxCall(t, s, "GET", path+"?"+query, ""); code != 400 {
			t.Fatalf("invalid cursor query %q: %d", query, code)
		}
	}
	if code, _ := inboxCall(t, s, "GET", "/api/v1/assistant/conversations/other-chat/feed?cursor="+url.QueryEscape(cursor), ""); code != 400 {
		t.Fatalf("cross-conversation cursor: %d", code)
	}
}

func TestFeedConcurrentReadersKeepTheirOwnCursorAcrossTies(t *testing.T) {
	s, _ := newTaskServiceOn(t, todoTestDB(t))
	const conversation = "tied-feed"
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	plan := &TaskPlan{ID: "tied-plan", Conversation: conversation, State: planStarted, CreatedAt: at, UpdatedAt: at,
		Tasks: []PlanTask{{Title: "Check", Prompt: "Check the log", Machine: "box", Cwd: "/work"}}}
	if err := s.savePlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if _, _, err := s.appendFeedItem(t.Context(), id, false, conversation, feedPlan, plan.ID, nil, at); err != nil {
			t.Fatal(err)
		}
	}
	// A version-one cursor from before order, kinds and limit were added.
	legacy := rawJSON(map[string]any{"version": 1, "conversation": conversation, "until": at, "after_at": at, "after_id": "a"})
	const path = "/api/v1/assistant/conversations/" + conversation + "/feed?"
	for _, test := range []struct {
		name, query string
		pages       []string
	}{
		{"legacy", "cursor=" + base64.RawURLEncoding.EncodeToString(legacy), []string{"bc"}},
		{"descending", "order=desc&kinds=plan&limit=1", []string{"c", "b", "a"}},
		{"lookup", "plan_id=" + plan.ID, []string{"abc"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			query := test.query
			for i, want := range test.pages {
				code, page := inboxCall(t, s, "GET", path+query+"&slim=1", "")
				var got string
				for _, item := range pageItems(t, page) {
					got += item.ID
				}
				plans, _ := page["plans"].(map[string]any)
				next, _ := page["next_cursor"].(string)
				if code != 200 || plans[plan.ID] == nil || got != want || (next == "") != (i == len(test.pages)-1) {
					t.Fatalf("page %d: want %q with plan, got %d %v", i, want, code, page)
				}
				query = "cursor=" + url.QueryEscape(next)
			}
		})
	}
}

func TestFeedPaginationRejectsInvalidCursorState(t *testing.T) {
	now := time.Now().UTC()
	base := feedCursor{Version: 1, Conversation: "chat", Until: now, AfterAt: now.Add(-time.Minute), AfterID: "synthetic-card"}
	for _, change := range []func(*feedCursor){
		func(c *feedCursor) { c.Version = 2 },
		func(c *feedCursor) { c.Until = time.Time{} },
		func(c *feedCursor) { c.AfterAt = c.Until.Add(time.Second) },
		func(c *feedCursor) { c.AfterID = "" },
		func(c *feedCursor) { c.Since = c.Until.Add(time.Second) },
		func(c *feedCursor) { c.Limit = feedPage + 1 },
		func(c *feedCursor) { c.Desc = true; c.Since = c.AfterAt },
	} {
		c := base
		change(&c)
		raw, _ := json.Marshal(c)
		if _, err := parseFeedCursor(base64.RawURLEncoding.EncodeToString(raw), "chat"); err == nil {
			t.Fatalf("accepted invalid cursor: %+v", c)
		}
	}
}

func TestFeedWindowDescKindsSlimAndDispatch(t *testing.T) {
	for _, withDB := range []bool{false, true} {
		name := "memory"
		if withDB {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			var st Store
			if withDB {
				st = todoTestDB(t)
			}
			s, _ := newTaskServiceOn(t, st)
			ctx := t.Context()
			base := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)

			conv := "main-window-chat"
			seed := []struct {
				id, kind, ref string
				at            time.Time
				body          any
			}{
				{"f1", feedTask, "todo_old", base.Add(1 * time.Second), nil},
				{"f2", feedReceipt, "todo_old", base.Add(2 * time.Second), map[string]string{"text": "hidden receipt"}},
				{"f3", feedReport, "todo_old", base.Add(3 * time.Second), map[string]string{"text": "hidden report"}},
				{"f4", feedRouted, "todo_old", base.Add(4 * time.Second), map[string]string{"new_agent": "sess_old", "text": "started"}},
				{"f5", feedNotice, "", base.Add(5 * time.Second), map[string]string{"text": "notice 1"}},
				{"f6", feedReview, "todo_old", base.Add(6 * time.Second), map[string]string{"text": "hidden review"}},
				{"f7", feedNotice, "", base.Add(7 * time.Second), map[string]string{"text": "notice 2"}},
			}
			for _, it := range seed {
				if _, _, err := s.appendFeedItem(ctx, it.id, false, conv, it.kind, it.ref, it.body, it.at); err != nil {
					t.Fatal(err)
				}
			}

			path := "/api/v1/assistant/conversations/" + conv + "/feed"
			code, first := inboxCall(t, s, "GET", path+"?paginate=1&order=desc&limit=2&kinds=task,routed,notice&slim=1", "")
			if code != 200 {
				t.Fatalf("first desc page: %d %v", code, first)
			}
			if _, hasCards := first["task_cards"]; hasCards {
				t.Fatal("slim=1 must omit task_cards")
			}
			if _, hasViews := first["views"]; hasViews {
				t.Fatal("slim=1 must omit views")
			}
			if first["order"] != "desc" {
				t.Fatalf("order = %v, want desc", first["order"])
			}
			items := pageItems(t, first)
			if len(items) != 2 || items[0].ID != "f7" || items[1].ID != "f5" {
				t.Fatalf("page 1 items = %+v, want [f7, f5]", items)
			}
			cur, _ := first["next_cursor"].(string)
			if cur == "" {
				t.Fatal("expected next_cursor for older items")
			}
			code, second := inboxCall(t, s, "GET", path+"?cursor="+url.QueryEscape(cur)+"&slim=1", "")
			if code != 200 {
				t.Fatalf("second desc page: %d %v", code, second)
			}
			items2 := pageItems(t, second)
			if len(items2) != 2 || items2[0].ID != "f4" || items2[1].ID != "f1" {
				t.Fatalf("page 2 items = %+v, want [f4, f1]", items2)
			}
			if next, _ := second["next_cursor"].(string); next != "" {
				t.Fatalf("expected exhausted cursor, got %q", next)
			}

			// Dispatch lookup finds the routed item by agent session id and task item by todo_id on demand.
			code, disp := inboxCall(t, s, "GET", path+"?slim=1&todo_id=todo_old&agent=sess_old", "")
			if code != 200 {
				t.Fatalf("dispatch lookup: %d %v", code, disp)
			}
			ditems := pageItems(t, disp)
			if len(ditems) != 2 || ditems[0].ID != "f1" || ditems[1].ID != "f4" {
				t.Fatalf("dispatch items = %+v, want [f1, f4]", ditems)
			}

			// Plan-dispatched >3d released agent (no feedRouted row, client knows only agent session_id): server
			// recovers todo_id and plan_id from its in-memory todo inventory and returns the plan + task feed items.
			oldClosed := base.Add(-10 * 24 * time.Hour)
			planTodo := Todo{
				ID: "todo_plan_old", Title: "Old plan task", PlanID: "plan_old_1", CreatedAt: oldClosed, UpdatedAt: oldClosed, DoneAt: &oldClosed,
				Agents: []TodoAgent{{MachineID: "box", SessionID: "sess_plan_only", LinkedAt: oldClosed, ReleasedAt: &oldClosed}},
			}
			if err := s.ensureTodosLoaded(ctx); err != nil {
				t.Fatal(err)
			}
			ed := s.todos.Edit()
			ed.Put(planTodo.ID, &planTodo)
			ed.Close()
			if _, _, err := s.appendFeedItem(ctx, "f_plan_old", false, conv, feedPlan, "plan_old_1", map[string]any{"plan": map[string]any{"id": "plan_old_1", "conversation": conv, "state": "started", "tasks": []any{}}}, oldClosed); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.appendFeedItem(ctx, "f_task_old", false, conv, feedTask, "todo_plan_old", nil, oldClosed.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			code, planDisp := inboxCall(t, s, "GET", path+"?slim=1&agent=sess_plan_only", "")
			if code != 200 {
				t.Fatalf("plan agent dispatch lookup: %d %v", code, planDisp)
			}
			pitems := pageItems(t, planDisp)
			if len(pitems) != 2 || pitems[0].ID != "f_plan_old" || pitems[1].ID != "f_task_old" {
				t.Fatalf("plan agent dispatch items = %+v, want [f_plan_old, f_task_old]", pitems)
			}

			// Invalid combinations are rejected with 400.
			for _, bad := range []string{
				"order=sideways",
				"limit=0",
				"cursor=" + url.QueryEscape(cur) + "&order=desc",
				"cursor=" + url.QueryEscape(cur) + "&todo_id=todo_old",
				"todo_id=todo_old&order=desc",
				"agent=sess_old&limit=10",
			} {
				if code, _ := inboxCall(t, s, "GET", path+"?"+bad, ""); code != 400 {
					t.Fatalf("query %q: status %d, want 400", bad, code)
				}
			}
		})
	}
}
