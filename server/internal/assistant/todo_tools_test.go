package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// todoTool runs one of the todo tools from conversation conv1.
func (e *todoEnv) tool(name string, args map[string]any) (string, error) {
	e.t.Helper()
	return runJSON(e.t, e.s, "conv1", name, args)
}

// todoByID is the todo as the apps read it now.
func (e *todoEnv) todo(id string) (Todo, bool) {
	e.t.Helper()
	var res struct{ Todos []Todo }
	_ = json.Unmarshal(e.must("GET", "/api/v1/todos", "").Body.Bytes(), &res)
	for _, t := range res.Todos {
		if t.ID == id {
			return t, true
		}
	}
	return Todo{}, false
}

// idIn is the first todo id in a tool's answer.
func idIn(t *testing.T, res string) string {
	t.Helper()
	i := strings.Index(res, "todo_")
	if i < 0 {
		t.Fatalf("no todo id in %q", res)
	}
	return strings.Fields(res[i:])[0]
}

// The assistant's todo tools on the user's own to-dos: created with a reminder, not twice; listed open first, newest
// first, and filtered; changed ("" clears); completed and reopened without a card; read in full. A due date or priority
// an older caller still sends is ignored like any other unknown argument: it neither fails nor sets anything.
func TestTodoTools(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		loc := e.s.location(context.Background())
		remind := time.Now().In(loc).Add(2 * time.Hour).Format("2006-01-02 15:04")
		res, err := e.tool("todo_create", map[string]any{"title": "Submit the homework", "notes": "course page link",
			"due": time.Now().In(loc).AddDate(0, 0, 3).Format(todo.DueDateLayout), "remind": remind, "priority": "high"})
		if err != nil || !strings.HasPrefix(res, "Created: ") || !strings.Contains(res, " · remind ") || strings.Contains(res, "priority") ||
			strings.Contains(res, "due") {
			t.Fatalf("create: %s %v", res, err)
		}
		id := idIn(t, res)
		got, ok := e.todo(id)
		if !ok || got.DueDate != "" || got.DueAt != nil || got.RemindAt == nil || got.Priority != "" ||
			got.Notes != "course page link" || len(got.Agents) != 0 || got.Origin != "" {
			t.Fatalf("stored: %+v", got)
		}
		if res, err := e.tool("todo_create", map[string]any{"title": "Submit the homework"}); err != nil ||
			!strings.Contains(res, "Already there") || idIn(t, res) != id {
			t.Fatalf("created twice: %s %v", res, err)
		}
		other, err := e.tool("todo_create", map[string]any{"title": "Renew the domain"})
		if err != nil {
			t.Fatal(err)
		}

		list, err := e.tool("todo_list", map[string]any{"due_before": "2020-01-01"}) // a filter that is gone filters nothing
		if err != nil {
			t.Fatal(err)
		}
		a, b := strings.Index(list, idIn(t, other)), strings.Index(list, id)
		if a < 0 || b < 0 || a >= b || strings.Contains(list, "course page link") {
			t.Fatalf("list, newest first without notes: %s", list)
		}
		if notes, err := e.tool("todo_list", map[string]any{"include_notes": true}); err != nil || !strings.Contains(notes, "notes: course page link") {
			t.Fatalf("list with explicit notes: %s %v", notes, err)
		}
		if list, _ := e.tool("todo_list", map[string]any{"query": "domain"}); !strings.Contains(list, idIn(t, other)) || strings.Contains(list, id) {
			t.Fatalf("query: %s", list)
		}

		if res, err := e.tool("todo_update", map[string]any{"id": id, "remind": "", "due": "2026-12-01", "priority": "low"}); err != nil ||
			!strings.HasPrefix(res, "Updated: ") {
			t.Fatalf("update: %s %v", res, err)
		}
		got, _ = e.todo(id)
		if got.DueAt != nil || got.DueDate != "" || got.RemindAt != nil || got.Priority != "" || got.Notes != "course page link" ||
			got.Title != "Submit the homework" {
			t.Fatalf("updated: %+v", got)
		}
		if _, err := e.tool("todo_update", map[string]any{"id": id}); err == nil {
			t.Error("an update with nothing to change went through")
		}
		if _, err := e.tool("todo_update", map[string]any{"id": id, "title": " "}); err == nil {
			t.Error("an empty title was taken")
		}
		if _, err := e.tool("todo_update", map[string]any{"id": id, "remind": "2020-01-01 09:00"}); err == nil {
			t.Error("a reminder in the past was taken")
		}

		if res, err := e.tool("todo_update", map[string]any{"id": id, "state": "done"}); err != nil || !strings.HasPrefix(res, "Completed: ") {
			t.Fatalf("complete: %s %v", res, err)
		}
		if got, _ = e.todo(id); got.DoneAt == nil {
			t.Fatal("not done")
		}
		if list, _ := e.tool("todo_list", nil); strings.Contains(list, id) {
			t.Fatalf("a done one is listed as open: %s", list)
		}
		if res, err := e.tool("todo_update", map[string]any{"id": id, "state": "open"}); err != nil || !strings.HasPrefix(res, "Reopened: ") {
			t.Fatalf("reopen: %s %v", res, err)
		}
		if got, _ = e.todo(id); got.DoneAt != nil {
			t.Fatal("still done")
		}
		// A due date and priority the owner's apps still set are not the model's to read.
		e.must("PATCH", "/api/v1/todos/"+id, `{"due_date":"2026-12-01","priority":"high"}`)
		res, err = e.tool("todo_get", map[string]any{"id": id})
		if err != nil || !strings.Contains(res, "Submit the homework") || !strings.Contains(res, "notes:\ncourse page link") ||
			strings.Contains(res, "priority") || strings.Contains(res, "due") {
			t.Fatalf("get: %s %v", res, err)
		}
		if list, _ := e.tool("todo_list", nil); !strings.Contains(list, id) || strings.Contains(list, "priority") || strings.Contains(list, "due") {
			t.Fatalf("list shows the plan: %s", list)
		}
		if got, err := e.tool("todo_get", map[string]any{"todo_id": id}); err != nil || !strings.Contains(got, "Submit the homework") {
			t.Fatalf("todo_id, as task_review names it: %s %v", got, err)
		}
		if _, err := e.tool("todo_get", map[string]any{"id": "todo_none"}); err == nil {
			t.Error("an unknown id was read")
		}
		if len(e.s.pendingQuestions()) != 0 {
			t.Error("a card was shown for the user's own to-do")
		}
	})
}

// A task whose agent never started stays visible to the assistant, with why, instead of reading as finished work (#6014).
func TestTodoToolsFailedStart(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		ctx := context.Background()
		task, err := e.s.createTodo(ctx, "Fix the build", "", "conv1", "plan_failed")
		if err != nil {
			t.Fatal(err)
		}
		reason := "claude did not start within 3m0s: the tab's shell had not run it yet"
		if err := e.s.failTodo(ctx, task.ID, reason); err != nil {
			t.Fatal(err)
		}
		line := task.ID + ` "Fix the build" [failed to start, task]`
		for _, args := range []map[string]any{nil, {"status": "open"}} {
			list, err := e.tool("todo_list", args)
			if err != nil || !strings.Contains(list, line) {
				t.Fatalf("list %v: %s %v", args, list, err)
			}
		}
		got, err := e.tool("todo_get", map[string]any{"id": task.ID})
		if err != nil || !strings.Contains(got, line) || !strings.Contains(got, "failed to start: "+reason) {
			t.Fatalf("get: %s %v", got, err)
		}
		// It says it still waits on the owner and how it starts again (#10365).
		if !strings.Contains(got, "did not start ") || !strings.Contains(got, "not done, it still waits on the owner") ||
			!strings.Contains(got, "retry from the task card") || strings.Contains(got, "\ndone ") {
			t.Fatalf("get reads as done: %s", got)
		}
	})
}

// Deleting, completing and reopening non-supervised to-dos run directly without a tool approval card.
func TestTodoToolsConfirm(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		res, err := e.tool("todo_create", map[string]any{"title": "Pay the rent"})
		if err != nil {
			t.Fatal(err)
		}
		id := idIn(t, res)
		if res, err := e.tool("todo_update", map[string]any{"id": id, "state": "deleted"}); err != nil || !strings.HasPrefix(res, "Deleted ") {
			t.Fatalf("delete: %s %v", res, err)
		}
		if _, ok := e.todo(id); ok {
			t.Fatal("still there after delete")
		}
		if len(e.s.pendingQuestions()) != 0 {
			t.Fatal("delete showed a confirmation card")
		}

		task, err := e.s.createTodo(context.Background(), "Fix the build", "", "conv-task", "plan_1")
		if err != nil {
			t.Fatal(err)
		}
		if res, err := e.tool("todo_update", map[string]any{"id": task.ID, "state": "done"}); err != nil || !strings.HasPrefix(res, "Completed: ") {
			t.Fatalf("task done: %s %v", res, err)
		}
		if got, _ := e.todo(task.ID); got.DoneAt == nil {
			t.Fatal("task was not marked done")
		}
		if res, err := e.tool("todo_update", map[string]any{"id": task.ID, "state": "open"}); err != nil || !strings.HasPrefix(res, "Reopened: ") {
			t.Fatalf("task reopen: %s %v", res, err)
		}
		if got, _ := e.todo(task.ID); got.DoneAt != nil {
			t.Fatal("task was not reopened")
		}
		if len(e.s.pendingQuestions()) != 0 {
			t.Fatal("task state change showed a confirmation card")
		}
	})
}

// The apps set the plan through POST / PATCH: due_date or due_at (not both), remind_at, priority; null clears, a field
// left out is kept; unreadable values are refused.
func TestTodoPlanAPI(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		send := func(method, path, body string) Todo {
			var res struct{ Todo Todo }
			_ = json.Unmarshal(e.must(method, path, body).Body.Bytes(), &res)
			return res.Todo
		}
		got := send("POST", "/api/v1/todos", `{"title":"Renew the passport","due_date":"2026-12-01","remind_at":"2026-11-30T09:00:00+08:00","priority":"low"}`)
		id := got.ID
		if got.DueDate != "2026-12-01" || got.RemindAt == nil || !got.RemindAt.Equal(time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)) ||
			got.Priority != managerstore.PriorityLow {
			t.Fatalf("created: %+v", got)
		}
		got = send("PATCH", "/api/v1/todos/"+id, `{"due_at":"2026-12-01T18:00:00Z","notes":"bring photos"}`)
		if got.DueDate != "" || got.DueAt == nil || got.RemindAt == nil || got.Priority != managerstore.PriorityLow || got.Notes != "bring photos" {
			t.Fatalf("due moment: %+v", got)
		}
		got = send("PATCH", "/api/v1/todos/"+id, `{"due_at":null,"remind_at":null,"priority":""}`)
		if got.DueAt != nil || got.DueDate != "" || got.RemindAt != nil || got.Priority != "" || got.Notes != "bring photos" {
			t.Fatalf("cleared: %+v", got)
		}
		for _, body := range []string{`{"due_at":"2026-12-01T18:00:00Z","due_date":"2026-12-01"}`, `{"due_date":"next week"}`,
			`{"remind_at":"tomorrow"}`, `{"priority":"urgent"}`, `{"due_at":7}`} {
			if w := e.do("PATCH", "/api/v1/todos/"+id, body); w.Code != http.StatusBadRequest {
				t.Errorf("%s: %d %s", body, w.Code, w.Body)
			}
		}
		if w := e.do("POST", "/api/v1/todos", `{"title":"x","priority":"urgent"}`); w.Code != http.StatusBadRequest {
			t.Errorf("POST with an unknown priority: %d", w.Code)
		}
	})
}

// A reminder that is due is pushed once, with the to-do's title and due date, and marked pushed; a new time re-arms
// it; a done to-do's is not pushed; a future one is the next to wake for.
func TestTodoReminders(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		ctx := context.Background()
		past := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
		created := func(body string) string {
			var res struct{ Todo Todo }
			_ = json.Unmarshal(e.must("POST", "/api/v1/todos", body).Body.Bytes(), &res)
			return res.Todo.ID
		}
		id := created(`{"title":"Call the bank","due_date":"2026-12-01","remind_at":"` + past + `"}`)
		e.must("PATCH", "/api/v1/todos/"+created(`{"title":"Done already","remind_at":"`+past+`"}`), `{"done":true}`)
		future := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		e.must("POST", "/api/v1/todos", `{"title":"Later","remind_at":"`+future.Format(time.RFC3339)+`"}`)

		if next := e.s.todoReminders.DeliverDue(ctx, time.Now()); !next.Equal(future) {
			t.Errorf("next reminder %v, want %v", next, future)
		}
		pushes := e.f.pushed()
		if len(pushes) != 1 || pushes[0].Title != "Call the bank" || !strings.Contains(pushes[0].Body, "12-01") {
			t.Fatalf("pushes: %+v", pushes)
		}
		// The owner's own reminder is theirs to act on: P0 even with push tiering on, keyed by to-do and due time.
		if pushes[0].Level != "P0" || !strings.HasPrefix(pushes[0].RelatedKey, "todo-remind:"+id+"@") {
			t.Fatalf("reminder level %q key %q", pushes[0].Level, pushes[0].RelatedKey)
		}
		if got, _ := e.todo(id); got.RemindedAt == nil {
			t.Fatal("not marked pushed")
		}
		e.s.todoReminders.DeliverDue(ctx, time.Now())
		if n := len(e.f.pushed()); n != 1 {
			t.Fatalf("pushed again: %d", n)
		}
		again := time.Now().Add(-time.Millisecond).UTC().Format(time.RFC3339Nano)
		e.must("PATCH", "/api/v1/todos/"+id, `{"remind_at":"`+again+`"}`)
		e.s.todoReminders.DeliverDue(ctx, time.Now())
		if n := len(e.f.pushed()); n != 2 {
			t.Fatalf("a new reminder time was not pushed: %d", n)
		}
	})
}

// The tools list open to-dos first, then newest first; a due date or priority the owner set earlier does not move one.
func TestSortToolTodos(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 11, 10, h, 0, 0, 0, time.UTC) }
	due := at(1)
	list := []Todo{
		{ID: "old_high", CreatedAt: at(8), Priority: managerstore.PriorityHigh, DueAt: &due},
		{ID: "done_new", CreatedAt: at(12), DoneAt: &due},
		{ID: "new", CreatedAt: at(11)},
		{ID: "mid_day", CreatedAt: at(9), DueDate: "2026-11-10"},
	}
	a, err := todoread.DecodeList(json.RawMessage(`{"status":"all"}`), time.Now(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := todoread.Select(a, list, func(t Todo) todoread.Facts {
		return todoread.Facts{Created: t.CreatedAt, Updated: t.UpdatedAt, Done: t.DoneAt, Pinned: t.PinnedAt}
	})
	var got []string
	for _, t := range page {
		got = append(got, t.ID)
	}
	if want := "new mid_day old_high done_new"; strings.Join(got, " ") != want {
		t.Fatalf("order %v, want %s", got, want)
	}
}

// A missing store leaves the cache cold, making every acquisition observable
// without instrumenting the production mutex or bypassing the actual list.
func TestTodoListSharesOneConditionSnapshotForOneHundredOpenRows(t *testing.T) {
	s := newTodoEnv(t, nil).s
	if err := s.ensureTodosLoaded(t.Context()); err != nil {
		t.Fatal(err)
	}
	reads := 0
	s.conditions = conditions.New(conditions.Dependencies{Store: func() conditions.Store { reads++; return nil }})
	for i := range 100 {
		id := fmt.Sprintf("todo_%03d", i)
		row := &Todo{ID: id, Title: id, CreatedAt: time.Unix(int64(i+1), 0).UTC()}
		putTestTodo(s, row)
		s.withConditions(t.Context(), *row)
	}
	if reads != 200 {
		t.Fatalf("per-row reads: %d", reads)
	}
	reads = 0
	rows, err := s.listedTodos(t.Context(), true)
	if err != nil || len(rows) != 100 || reads != 1 {
		t.Fatalf("rows=%d snapshots=%d err=%v", len(rows), reads, err)
	}
	for i, row := range rows {
		if row.ID != fmt.Sprintf("todo_%03d", 99-i) || row.Conditions != nil {
			t.Fatalf("row %d: %s", i, row.ID)
		}
	}
	t.Log("100 open rows: 200 per-row snapshot acquisitions, 1 list acquisition")
}

func TestTodoListFiltersBeforeFormattingButCountsOnlyVisibleAgents(t *testing.T) {
	s := newTodoEnv(t, nil).s
	ctx := t.Context()
	if err := s.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1000, 0).UTC()
	rows := []Todo{
		{ID: "todo_a", Title: "First", Notes: "Alpha", PinnedAt: &at, CreatedAt: at, Agents: []TodoAgent{{DismissedAt: &at}}},
		{ID: "todo_b", Title: "Second", Notes: "Alpha", CreatedAt: at.Add(time.Second), Agents: []TodoAgent{{MachineID: "server", SessionID: "worker"}}},
		{ID: "todo_c", Title: "Closed", DoneAt: &at, CreatedAt: at},
		{ID: "todo_d", Title: "Other", Kind: managerstore.KindConcern, CreatedAt: at},
	}
	for i := range rows {
		putTestTodo(s, &rows[i])
	}
	for _, tc := range []struct {
		args  string
		index int
		total int
	}{
		{`{"kind":"todo","limit":1}`, 0, 2},
		{`{"with_agents":true,"query":"alpha"}`, 1, 1},
		{`{"with_agents":false,"query":"alpha"}`, 0, 1},
		{`{"status":"done"}`, 2, 1},
		{`{"pinned":true}`, 0, 1},
	} {
		loc := s.location(ctx)
		row := s.visibleTodoReferences(formatTodo(copyTodoLocked(&rows[tc.index])))
		line := todoread.ListLine(s.todoLineData(row), s.todoListFacts(ctx, []Todo{row})[row.ID], loc, toolTimeLayout)
		want := fmt.Sprintf("%d to-do(s), times in %s:\n- %s\n", tc.total, loc, line)
		if tc.total == 2 {
			want += "… and 1 more: filter, raise limit (at most 200), or pass cursor=\"o1\" for the next page.\n"
		}
		got, err := s.listToolTodos(ctx, json.RawMessage(tc.args), "")
		if err != nil || got != want {
			t.Fatalf("%s: got %q want %q err %v", tc.args, got, want, err)
		}
	}
}

func TestTodoReminderPatchReturnsRevisionForImmediateConditionalCompletion(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		decode := func(body []byte) Todo {
			t.Helper()
			var response struct {
				Todo Todo `json:"todo"`
			}
			if err := json.Unmarshal(body, &response); err != nil {
				t.Fatal(err)
			}
			return response.Todo
		}
		created := decode(e.must("POST", "/api/v1/todos", `{"title":"Collect the parcel"}`).Body.Bytes())
		path := "/api/v1/todos/" + created.ID
		remindAt := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
		response := e.must("PATCH", path, `{"remind_at":"`+remindAt+`"}`).Body.Bytes()
		confirmed := decode(response)
		if confirmed.UpdatedAt.IsZero() || confirmed.RemindAt == nil || strings.Contains(string(response), `"view":`) {
			t.Fatalf("expected a stored to-do with its version and no projection: %s", response)
		}
		complete := func(at time.Time) string {
			return `{"done":true,"expected_updated_at":"` + at.UTC().Format(time.RFC3339Nano) + `"}`
		}
		stale := e.do("PATCH", path, complete(confirmed.UpdatedAt.Add(-time.Microsecond)))
		if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), `"todo_action_changed"`) {
			t.Fatalf("stale completion: HTTP %d %s", stale.Code, stale.Body)
		}
		done := decode(e.must("PATCH", path, complete(confirmed.UpdatedAt)).Body.Bytes())
		if done.DoneAt == nil {
			t.Fatal("completion at the rescheduled revision did not close the to-do")
		}
	})
}

func TestTodoGetParentListsCompactOpenSubtasksAndTracksNewAdditions(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "alpha", "beta")
	_, lead := attach(t, s, f, root.ID)
	ctx := t.Context()

	// Park parts[0] via real task_review(wait) with external wait, put parts[1] in pending review state, and add a closed subtask that must be excluded.
	if res := leadCall(s, lead, "task_review", map[string]any{"todo_id": parts[0].ID, "wait": map[string]any{"in": "1h", "label": "Waiting on CI", "actor": "external_system"}}); res.IsError {
		t.Fatalf("park parts[0]: %s", resultText(res))
	}
	if _, _, err := s.updateSupervision(ctx, parts[1].ID, func(v *Supervision) bool {
		v.State = reviewPending
		return true
	}); err != nil {
		t.Fatal(err)
	}
	closedChild, err := s.createTodo(ctx, "done child", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, closedChild.ID, managerstore.TodoEdit{PartOf: &root.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, closedChild.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}

	read := func(args map[string]any) (string, string) {
		t.Helper()
		raw, _ := json.Marshal(args)
		res := s.mcpCall(ctx, lead.MachineID, lead.SessionID, "todo_get", raw, false)
		if res.IsError {
			t.Fatalf("todo_get(%v) failed: %s", args, resultText(res))
		}
		var sc struct {
			StateVersion string `json:"state_version"`
		}
		_ = json.Unmarshal(res.StructuredContent, &sc)
		return resultText(res), sc.StateVersion
	}

	fullText, ver1 := read(map[string]any{"id": root.ID})
	w0 := todoNow(s, parts[0].ID).Agents[0]
	w1 := todoNow(s, parts[1].ID).Agents[0]
	for _, want := range []string{
		"open_subtasks (2):",
		parts[0].ID + ` [parked] "alpha" (` + w0.MachineID + "/" + w0.SessionID + ")",
		parts[1].ID + ` [pending] "beta" (` + w1.MachineID + "/" + w1.SessionID + ")",
	} {
		if !strings.Contains(fullText, want) {
			t.Errorf("todo_get(parent) missing %q:\n%s", want, fullText)
		}
	}
	if strings.Contains(fullText, closedChild.ID) {
		t.Fatalf("todo_get(parent) leaked closed subtask %s:\n%s", closedChild.ID, fullText)
	}

	// brief=true omits the open_subtasks roster.
	briefText, _ := read(map[string]any{"id": root.ID, "brief": true})
	if strings.Contains(briefText, "open_subtasks") {
		t.Fatalf("todo_get(parent, brief=true) unexpectedly included open_subtasks:\n%s", briefText)
	}

	// Adding a new subtask (like #45/PM1/PM2) shows up immediately and bumps state_version.
	late := planWithTool(t, s, f, part(root.ID, "gamma", nil))
	afterText, ver2 := read(map[string]any{"id": root.ID, "state_version": ver1})
	if ver2 == ver1 || !strings.Contains(afterText, late.ID) || !strings.Contains(afterText, `"gamma"`) {
		t.Fatalf("newly added subtask %s not visible on next parent todo_get (ver %s -> %s):\n%s", late.ID, ver1, ver2, afterText)
	}
}
