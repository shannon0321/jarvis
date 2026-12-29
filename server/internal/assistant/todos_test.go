package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The todos (todos.go, todo_decisions.go, todo_sessions.go) as the apps reach them: their routes as the hub relays
// them, the machines' session lists as sessions.changed, what the hub shows as the snapshot's report.

// autoDoneTodo seeds a legacy completion so readers can be exercised against records from older installations.
func (s *Service) autoDoneTodo(ctx context.Context, id, reason string, work time.Time) (bool, error) {
	return s.closeTodo(ctx, id, managerstore.Close{By: managerstore.DoneByAuto, Reason: reason, WorkSince: &work}, nil)
}

// todoTestDB opens a private SQLite database with the default track.
func todoTestDB(t testing.TB) *managerstore.Store {
	t.Helper()
	url := dbtest.Path(t)
	database, err := managerstore.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	if err := database.InsertTrack(context.Background(), testSpaceRow); err != nil {
		t.Fatal(err)
	}
	return database
}

// todoEnv is the assistant on a fake hub, with st as its store (nil: in memory).
type todoEnv struct {
	t *testing.T
	s *Service
	f *fakeHub
}

func TestPinnedTasksAreOwnerControlledAndVisibleToTheMainConversation(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		first := e.create("Core rollout")
		e.create("Secondary work")
		path := "/api/v1/todos/" + first.ID
		if got := e.doAs(roleExtension, "PATCH", path, `{"pinned":true}`); got.Code != http.StatusForbidden {
			t.Fatalf("extension pin: %d %s", got.Code, got.Body)
		}
		e.must("PATCH", path, `{"pinned":true}`)
		out := pieceTool(t, e.s, "conv1", "todo_list", map[string]any{"pinned": true})
		if !strings.Contains(out, `"Core rollout" [open, pinned]`) || strings.Contains(out, "Secondary work") {
			t.Fatalf("pinned tasks: %s", out)
		}
		e.must("PATCH", path, `{"pinned":false}`)
		if out := pieceTool(t, e.s, "conv1", "todo_list", map[string]any{"pinned": true}); out != "No to-dos match." {
			t.Fatalf("unpinned task: %s", out)
		}
	})
}

func newTodoEnv(t *testing.T, st Store) *todoEnv {
	t.Helper()
	f := newFakeHub().withMachine()
	s := newStorelessService(t, f)
	if st != nil {
		s = newServiceOn(t, f, st)
	}
	return &todoEnv{t: t, s: s, f: f}
}

// todoStores runs body in memory and, when there is a test database, on it.
func todoStores(t *testing.T, body func(t *testing.T, e *todoEnv, database *managerstore.Store)) {
	t.Run("memory", func(t *testing.T) { body(t, newTodoEnv(t, nil), nil) })
	t.Run("store", func(t *testing.T) {
		database := todoTestDB(t)
		body(t, newTodoEnv(t, database), database)
	})
}

// do is an app's request as the hub relays it, from a device with role ("" a full one).
func (e *todoEnv) doAs(role, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		r.Header.Set(RoleHeader, role)
	}
	w := httptest.NewRecorder()
	e.s.ServeHTTP(w, r)
	return w
}

func (e *todoEnv) do(method, path, body string) *httptest.ResponseRecorder {
	return e.doAs("", method, path, body)
}

// must is do, failing the test on anything but 200.
func (e *todoEnv) must(method, path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do(method, path, body)
	if w.Code != http.StatusOK {
		e.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w
}

// create makes a todo by hand.
func (e *todoEnv) create(title string) Todo {
	e.t.Helper()
	var res struct{ Todo Todo }
	_ = json.Unmarshal(e.must("POST", "/api/v1/todos", `{"title":"`+title+`"}`).Body.Bytes(), &res)
	return res.Todo
}

// list is GET /api/v1/todos.
func (e *todoEnv) list() []Todo {
	e.t.Helper()
	var res struct{ Todos []Todo }
	_ = json.Unmarshal(e.must("GET", "/api/v1/todos", "").Body.Bytes(), &res)
	return res.Todos
}

// get is todo id as the apps get it (nil when it is not listed).
func (e *todoEnv) get(id string) *Todo {
	for _, t := range e.list() {
		if t.ID == id {
			return &t
		}
	}
	return nil
}

// sessions is machine's node sending its list (sessions.changed).
func (e *todoEnv) sessions(machine string, list ...proto.Session) {
	copied := make([]proto.Session, len(list))
	for i, s := range list {
		s.MachineID = machine
		copied[i] = s
	}
	e.f.setSessions(machine, copied...)
	e.s.SessionsChanged(context.Background(), DeviceSessions{MachineID: machine, Sessions: copied})
	// The conversations' spaces it noted are in the store (conversation_space.go), as a while after a list.
	waitFor(e.t, "the listed conversations' spaces written", e.s.listedSpacesWritten)
}

// todoOf is the todo the agent works for, as the hub is told (the report: what its session list shows); "" for none.
func (e *todoEnv) todoOf(machine, sid string) string {
	for _, l := range e.s.todoReport(context.Background()).Links {
		if l.MachineID == machine && l.SessionID == sid {
			return l.TodoID
		}
	}
	return ""
}

// reload reads the todos from the store again (a restart).
func reloadTodos(t *testing.T, s *Service) {
	t.Helper()
	todoEdit := s.todos.Edit()
	todoEdit.SetLoaded(false)
	todoEdit.Close()
	if err := s.ensureTodosLoaded(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func agentOf(t Todo, sid string) *TodoAgent {
	for i := range t.Agents {
		if t.Agents[i].SessionID == sid {
			return &t.Agents[i]
		}
	}
	return nil
}

func TestTodosCRUDAndPatch(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		if w := e.do("POST", "/api/v1/todos", `{"title":""}`); w.Code != http.StatusBadRequest {
			t.Fatalf("empty title: %d", w.Code)
		}
		w := e.must("POST", "/api/v1/todos", `{"title":"天气 App 发 1.3 版","notes":"测试说明"}`)
		if !strings.Contains(w.Body.String(), `"agents":[]`) {
			t.Fatalf("created = %s", w.Body)
		}
		var created struct{ Todo Todo }
		_ = json.Unmarshal(w.Body.Bytes(), &created)
		id := created.Todo.ID
		if id == "" || created.Todo.Title != "天气 App 发 1.3 版" || created.Todo.Notes != "测试说明" {
			t.Fatalf("created = %+v", created.Todo)
		}
		if w := e.must("GET", "/api/v1/todos", ""); !strings.Contains(w.Body.String(), `"agents":[]`) || e.list()[0].ID != id {
			t.Fatalf("list = %s", w.Body)
		}

		var patched struct{ Todo Todo }
		_ = json.Unmarshal(e.must("PATCH", "/api/v1/todos/"+id, `{"title":"新标题"}`).Body.Bytes(), &patched)
		if patched.Todo.Title != "新标题" || patched.Todo.Notes != "测试说明" {
			t.Fatalf("patched = %+v", patched.Todo)
		}
		_ = json.Unmarshal(e.must("PATCH", "/api/v1/todos/"+id, `{"done":true}`).Body.Bytes(), &patched)
		if patched.Todo.DoneAt == nil {
			t.Fatal("not done")
		}
		_ = json.Unmarshal(e.must("PATCH", "/api/v1/todos/"+id, `{"done":false}`).Body.Bytes(), &patched)
		if patched.Todo.DoneAt != nil || patched.Todo.ReopenedAt == nil {
			t.Fatalf("reopened = %+v", patched.Todo)
		}
		todosTold(t, e.s)
		if got := e.f.eventTypes(); !strings.Contains(got, "todos") {
			t.Fatalf("the apps were not told: %q", got)
		}

		e.must("DELETE", "/api/v1/todos/"+id, "")
		if w := e.do("PATCH", "/api/v1/todos/"+id, `{"done":false}`); w.Code != http.StatusNotFound {
			t.Fatalf("PATCH after delete: %d", w.Code)
		}
	})
}

// An agent works for one todo at a time: linked to another, it moved (the first lists it as having worked for it);
// a done todo is on no session, back when reopened; removed by hand, it is off.
func TestTodoAgentLinkTransferAndUnlink(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		e.f.setSessions("macbook", proto.Session{MachineID: "macbook", SessionID: "s1", Title: "测试 Agent", Cwd: "/code/weather", Agent: "claude"})
		t1, t2 := e.create("待办 1"), e.create("待办 2")
		e.must("PUT", "/api/v1/todos/"+t1.ID+"/agents/macbook/s1", "")
		if got := e.todoOf("macbook", "s1"); got != t1.ID {
			t.Fatalf("s1 on %q", got)
		}
		if a := agentOf(*e.get(t1.ID), "s1"); a == nil || a.Title != "测试 Agent" || a.Cwd != "/code/weather" || a.Agent != "claude" {
			t.Fatalf("agent = %+v", a)
		}
		snap := e.f.lastSnapshot()
		if snap.Todos == nil || len(snap.Todos.Links) != 1 || snap.Todos.Links[0].Title != "待办 1" {
			t.Fatalf("the hub was told %+v", snap.Todos)
		}

		e.must("PUT", "/api/v1/todos/"+t2.ID+"/agents/macbook/s1", "")
		if got := e.todoOf("macbook", "s1"); got != t2.ID {
			t.Fatalf("s1 on %q after the move", got)
		}
		if a := agentOf(*e.get(t1.ID), "s1"); a == nil || a.ReleasedAt == nil {
			t.Fatalf("todo 1's agent = %+v", a)
		}
		if a := agentOf(*e.get(t2.ID), "s1"); a == nil || a.ReleasedAt != nil {
			t.Fatalf("todo 2's agent = %+v", a)
		}

		e.must("PATCH", "/api/v1/todos/"+t2.ID, `{"done":true}`)
		if got := e.todoOf("macbook", "s1"); got != "" {
			t.Fatalf("s1 on a done todo: %q", got)
		}
		if w := e.do("PUT", "/api/v1/todos/"+t2.ID+"/agents/macbook/s2", ""); w.Code != http.StatusConflict {
			t.Fatalf("link to a done todo: %d", w.Code)
		}
		e.must("PATCH", "/api/v1/todos/"+t2.ID, `{"done":false}`)
		if got := e.todoOf("macbook", "s1"); got != t2.ID {
			t.Fatalf("s1 after the reopen: %q", got)
		}
		e.must("DELETE", "/api/v1/todos/"+t2.ID+"/agents/macbook/s1", "")
		if got := e.todoOf("macbook", "s1"); got != "" {
			t.Fatalf("s1 after its removal: %q", got)
		}
		if w := e.do("DELETE", "/api/v1/todos/"+t2.ID+"/agents/macbook/nope", ""); w.Code != http.StatusNotFound {
			t.Fatalf("removing an agent it never had: %d", w.Code)
		}
	})
}

// countingStore counts the agents' title writes.
type countingStore struct {
	*managerstore.Store
	snapshotCalls atomic.Int64
}

func (c *countingStore) UpdateTodoAgentSnapshot(ctx context.Context, machineID, sessionID, title, startError string) error {
	c.snapshotCalls.Add(1)
	return c.Store.UpdateTodoAgentSnapshot(ctx, machineID, sessionID, title, startError)
}

// The links keep the agents' titles and start errors as their sessions say: written once however many lists come
// while it is on its way.
func TestTodoSnapshotAsyncUpdateAndDedupe(t *testing.T) {
	database := todoTestDB(t)
	cStore := &countingStore{Store: database}
	e := newTodoEnv(t, cStore)
	e.f.setSessions("macbook", proto.Session{SessionID: "s1", Title: "初始标题", Cwd: "/code", Agent: "claude"})
	todo := e.create("待办 A")
	e.must("PUT", "/api/v1/todos/"+todo.ID+"/agents/macbook/s1", "")
	for range 5 {
		e.sessions("macbook", proto.Session{SessionID: "s1", Title: "新 Agent 标题", Cwd: "/code", Agent: "claude", StartError: "start failed reason"})
	}
	waitFor(t, "the title", func() bool {
		a := agentOf(*e.get(todo.ID), "s1")
		return a != nil && a.Title == "新 Agent 标题" && a.StartError == "start failed reason"
	})
	time.Sleep(100 * time.Millisecond)
	if calls := cStore.snapshotCalls.Load(); calls != 1 {
		t.Fatalf("%d writes, want 1", calls)
	}
	agents, err := database.ListAllTodoAgents(context.Background())
	if err != nil || len(agents) != 1 || agents[0].Title != "新 Agent 标题" || agents[0].StartError != "start failed reason" {
		t.Fatalf("stored: %+v %v", agents, err)
	}
}

// A device that may only answer (the watch) writes no todo.
func TestTodoRoutesReadOnlyForbidden(t *testing.T) {
	e := newTodoEnv(t, nil)
	todo := e.create("待办")
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/v1/todos", `{"title":"手表写待办"}`},
		{"PATCH", "/api/v1/todos/" + todo.ID, `{"title":"改"}`},
		{"DELETE", "/api/v1/todos/" + todo.ID, ""},
		{"PUT", "/api/v1/todos/" + todo.ID + "/agents/m/s", ""},
		{"DELETE", "/api/v1/todos/" + todo.ID + "/agents/m/s", ""},
		{"PUT", "/api/v1/todos/" + todo.ID + "/spaces/macbook/any", ""},
		{"DELETE", "/api/v1/todos/" + todo.ID + "/spaces/macbook/any", ""},
		{"POST", "/api/v1/todos/" + todo.ID + "/decisions", `{"question":"q","choice":"c"}`},
		{"PATCH", "/api/v1/todos/" + todo.ID + "/decisions/dec_x", `{"supersedes_id":""}`},
		{"POST", "/api/v1/todos/" + todo.ID + "/done-check", ""},
		{"POST", "/api/v1/todos/" + todo.ID + "/retry", ""},
	} {
		if w := e.doAs("answer", c.method, c.path, c.body); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s as the watch: %d", c.method, c.path, w.Code)
		}
	}
	if w := e.doAs("answer", "GET", "/api/v1/todos", ""); w.Code != http.StatusOK {
		t.Fatalf("the watch reads the todos: %d", w.Code)
	}
}

// The hub asks before an agent is handed work for a todo (assistant.todo_handoff) and links it after
// (assistant.todo_link).
func TestTodoHandoffAndLink(t *testing.T) {
	e := newTodoEnv(t, nil)
	ctx := context.Background()
	if res, err := e.s.TodoHandoff(ctx, TodoHandoff{TodoID: "nope", Text: "x"}); err != nil || res.Found || res.Text != "x" || res.Status != 404 {
		t.Fatalf("unknown todo: %+v %v", res, err)
	}
	todo := e.create("发版")
	res, err := e.s.TodoHandoff(ctx, TodoHandoff{TodoID: todo.ID, Text: "去发版"})
	if err != nil || !res.Found || res.Title != "发版" || res.DoneAt != nil || res.Text != "去发版" || res.Status != 0 {
		t.Fatalf("open todo (no decisions without a store): %+v %v", res, err)
	}
	if linked, err := e.s.TodoLink(ctx, TodoLinkParams{TodoID: todo.ID, MachineID: "box", SessionID: "s9", Cwd: "/code",
		Prompt: "<persona-context kind=\"context\" title=\"待办\">说明</persona-context>\n去发版"}); err != nil || linked.Title != "发版" {
		t.Fatalf("link: %+v %v", linked, err)
	}
	if got := e.todoOf("box", "s9"); got != todo.ID {
		t.Fatalf("linked to %q", got)
	}
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	if res, _ := e.s.TodoHandoff(ctx, TodoHandoff{TodoID: todo.ID}); res.DoneAt == nil || res.Status != 409 {
		t.Fatalf("done todo: %+v", res)
	}
	if _, err := e.s.TodoLink(ctx, TodoLinkParams{TodoID: todo.ID, MachineID: "box", SessionID: "s8"}); !errors.Is(err, managerstore.ErrTodoCompleted) {
		t.Fatalf("link to a done todo: %v", err)
	}
}

// What the hub shows: the open todos' links (a task's marked), the agents of quiet tasks — those done more than
// quietKeep ago left out, and one that now works for a todo that is not quiet.
func TestTodoReport(t *testing.T) {
	e := newTodoEnv(t, nil)
	long := time.Now().Add(-quietKeep - time.Hour)
	recent := time.Now().Add(-time.Hour)
	putTodo(e.s, Todo{ID: "t_task", Title: "任务", Origin: "conv1", Agents: []TodoAgent{{MachineID: "box", SessionID: "s1"}}})
	putTodo(e.s, Todo{ID: "t_hand", Title: "手建", Agents: []TodoAgent{{MachineID: "box", SessionID: "s2"}}})
	putTodo(e.s, Todo{ID: "t_quiet", Title: "安静", Origin: "main", Quiet: true, DoneAt: &recent,
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s3"}, {MachineID: "box", SessionID: "s2"}}})
	putTodo(e.s, Todo{ID: "t_old", Title: "很早", Origin: "main", Quiet: true, DoneAt: &long, Agents: []TodoAgent{{MachineID: "box", SessionID: "s4"}}})
	r := e.s.todoReport(context.Background())
	if len(r.Links) != 2 || r.Links[0].TodoID != "t_task" || !r.Links[0].Task || r.Links[1].TodoID != "t_hand" || r.Links[1].Task {
		t.Fatalf("links = %+v", r.Links)
	}
	if len(r.Quiet) != 1 || r.Quiet[0].SessionID != "s3" {
		t.Fatalf("quiet = %+v", r.Quiet)
	}
	e.s.publish(context.Background())
	if snap := e.f.lastSnapshot(); snap.Partial || snap.Todos == nil || len(snap.Todos.Links) != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

// A judgment that began before the user reopened the todo does not close it.
func TestAutoDoneKeepsTheUsersChange(t *testing.T) {
	e := newTodoEnv(t, nil)
	todo := e.create("修")
	before := time.Now()
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":false}`)
	if ok, err := e.s.autoDoneTodo(context.Background(), todo.ID, "做完了", before); ok || err != nil {
		t.Fatalf("a stale judgment closed it: %v %v", ok, err)
	}
	if ok, err := e.s.autoDoneTodo(context.Background(), todo.ID, "做完了", time.Now()); !ok || err != nil {
		t.Fatalf("a judgment of later work: %v %v", ok, err)
	}
	if got := e.get(todo.ID); got.DoneAt == nil || got.DoneBy != managerstore.DoneByAuto || got.DoneReason != "做完了" {
		t.Fatalf("todo = %+v", got)
	}
}

// failingStore fails reading the todos while failLoad is set.
type failingStore struct {
	*managerstore.Store
	failLoad atomic.Bool
}

func (f *failingStore) ListTodos(ctx context.Context) ([]managerstore.TodoRow, error) {
	if f.failLoad.Load() {
		return nil, errors.New("simulated db failure")
	}
	return f.Store.ListTodos(ctx)
}

// The todos not read yet (the store failing) are no empty list: the routes answer 503 and the report is left out
// (the hub keeps the last one); once the store answers they are read.
func TestTodosCacheReliability(t *testing.T) {
	database := todoTestDB(t)
	now := time.Now().UTC()
	if err := database.CreateTodo(context.Background(), managerstore.TodoRow{ID: "t_exist", Title: "已存在的待办", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	fStore := &failingStore{Store: database}
	fStore.failLoad.Store(true)
	e := newTodoEnv(t, fStore)
	if w := e.do("GET", "/api/v1/todos", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET while failing: %d", w.Code)
	}
	if w := e.do("PATCH", "/api/v1/todos/t_exist", `{"title":"改"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("PATCH while failing: %d", w.Code)
	}
	e.s.publish(context.Background())
	if snap := e.f.lastSnapshot(); !snap.Partial || snap.Todos != nil {
		t.Fatalf("snapshot while failing: partial %v todos %+v", snap.Partial, snap.Todos)
	}
	e.sessions("macbook", proto.Session{SessionID: "s1", SpawnFrom: "t_exist@box/p1", Status: proto.StatusWorking}) // not read on a list
	fStore.failLoad.Store(false)
	if got := e.list(); len(got) != 1 || got[0].ID != "t_exist" {
		t.Fatalf("after recovery: %+v", got)
	}
}

// ---- decisions ----

func listDecisions(t *testing.T, e *todoEnv, todoID, query string) []managerstore.TodoDecisionRow {
	t.Helper()
	var out struct {
		Decisions []managerstore.TodoDecisionRow
	}
	if err := json.Unmarshal(e.must("GET", "/api/v1/todos/"+todoID+"/decisions"+query, "").Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Decisions
}

func TestTodoDecisionsAddAndSupersede(t *testing.T) {
	e := newTodoEnv(t, todoTestDB(t))
	todoID := e.create("天气 App 发 1.3 版").ID
	if w := e.do("POST", "/api/v1/todos/"+todoID+"/decisions", `{"question":"  ","choice":"x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty question: %d", w.Code)
	}
	if w := e.do("GET", "/api/v1/todos/todo_nope/decisions", ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown todo: %d", w.Code)
	}
	if got := listDecisions(t, e, todoID, ""); got == nil || len(got) != 0 {
		t.Fatalf("a todo without decisions lists [] (not null): %#v", got)
	}

	var first struct{ Decision managerstore.TodoDecisionRow }
	_ = json.Unmarshal(e.must("POST", "/api/v1/todos/"+todoID+"/decisions", `{"question":"先发哪个平台？","choice":"iOS","reason":"测试员多"}`).Body.Bytes(), &first)
	// The todo moves with it, so apps that reload decisions on updated_at see it.
	if got := e.get(todoID); !got.UpdatedAt.Equal(first.Decision.CreatedAt) {
		t.Fatalf("todo updated_at = %v, want the decision's %v", got.UpdatedAt, first.Decision.CreatedAt)
	}
	if first.Decision.ID == "" || first.Decision.Source != managerstore.DecisionManual || first.Decision.Reason != "测试员多" {
		t.Fatalf("added = %+v", first.Decision)
	}

	var second struct{ Decision managerstore.TodoDecisionRow }
	_ = json.Unmarshal(e.must("POST", "/api/v1/todos/"+todoID+"/decisions",
		`{"question":"先发哪个平台？","choice":"安卓","reason":"iOS 审核卡住了","supersedes_id":"`+first.Decision.ID+`"}`).Body.Bytes(), &second)
	if live := listDecisions(t, e, todoID, ""); len(live) != 1 || live[0].ID != second.Decision.ID || live[0].SupersedesID != first.Decision.ID {
		t.Fatalf("in effect = %+v, want only the second", live)
	}
	if all := listDecisions(t, e, todoID, "?all=1"); len(all) != 2 || all[0].ID != first.Decision.ID || all[0].SupersededBy != second.Decision.ID {
		t.Fatalf("all = %+v", all)
	}
	if w := e.do("PATCH", "/api/v1/todos/"+todoID+"/decisions/"+first.Decision.ID, `{"supersedes_id":"`+second.Decision.ID+`"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("superseding a later one: %d", w.Code)
	}
	if w := e.do("PATCH", "/api/v1/todos/"+todoID+"/decisions/dec_nope", `{"supersedes_id":""}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown decision: %d", w.Code)
	}
	e.must("PATCH", "/api/v1/todos/"+todoID+"/decisions/"+second.Decision.ID, `{"supersedes_id":""}`)
	if live := listDecisions(t, e, todoID, ""); len(live) != 2 {
		t.Fatalf("after undo, in effect = %+v", live)
	}
}

// Without the database there is nowhere to keep decisions: 503, not an empty list.
func TestTodoDecisionsNeedTheStore(t *testing.T) {
	e := newTodoEnv(t, nil)
	todo := e.create("x")
	if w := e.do("GET", "/api/v1/todos/"+todo.ID+"/decisions", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("decisions without a store: %d", w.Code)
	}
}

// The user answers a question card of an agent working on the todo (interaction.resolved): each answered question
// becomes a decision, once; cards of agents on no todo, permissions and dismissed cards write nothing.
func TestCardAnswerRecordsDecision(t *testing.T) {
	e := newTodoEnv(t, todoTestDB(t))
	e.f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Title: "迁移 Agent", Status: proto.StatusWorking},
		proto.Session{SessionID: "s2", MachineID: "box", Title: "同伴 Agent", Status: proto.StatusWorking})
	todoID := e.create("天气 App 发 1.3 版").ID
	e.must("PUT", "/api/v1/todos/"+todoID+"/agents/box/s1", "")
	e.must("PUT", "/api/v1/todos/"+todoID+"/agents/box/s2", "")
	questions := []proto.Question{
		{Question: "用哪个迁移号？", Options: []proto.QuestionOption{{Label: "0311"}, {Label: "0271"}}},
		{Question: "要不要做安卓？", Options: []proto.QuestionOption{{Label: "另拆 issue"}, {Label: "一起做"}}},
	}
	resolved := func(ix proto.Interaction, r proto.Resolution) {
		e.s.InteractionResolved(context.Background(), InteractionResolved{Interaction: ix, Resolution: r, Status: map[bool]string{true: "dismissed", false: "resolved"}[r.Dismiss]})
	}
	answers := proto.Resolution{Answers: map[string]string{"用哪个迁移号？": "0311", "要不要做安卓？": "另拆 issue"}}
	resolved(proto.Interaction{ID: "ix_q", MachineID: "box", SessionID: "s1", Kind: proto.IxQuestion, Questions: questions}, answers)
	allow := true
	resolved(proto.Interaction{ID: "ix_p", MachineID: "box", SessionID: "s1", Kind: proto.IxPermission, ToolName: "Bash"}, proto.Resolution{Allow: &allow})
	resolved(proto.Interaction{ID: "ix_d", MachineID: "box", SessionID: "s1", Kind: proto.IxQuestion, Questions: questions[:1]}, proto.Resolution{Dismiss: true})
	resolved(proto.Interaction{ID: "ix_o", MachineID: "box", SessionID: "other", Kind: proto.IxQuestion, Questions: questions[:1]},
		proto.Resolution{Answers: map[string]string{"用哪个迁移号？": "0271"}})
	got := listDecisions(t, e, todoID, "?all=1")
	if len(got) != 2 {
		t.Fatalf("decisions = %+v, want the two answers of ix_q", got)
	}
	for i, want := range [][2]string{{"用哪个迁移号？", "0311"}, {"要不要做安卓？", "另拆 issue"}} {
		d := got[i]
		if d.Question != want[0] || d.Choice != want[1] || d.Source != managerstore.DecisionCard || d.SourceMachine != "box" ||
			d.SourceSession != "s1" || d.SourceMessage != "ix_q" {
			t.Fatalf("decision %d = %+v", i, d)
		}
	}
	// The other Agent on the to-do is told both answers at once; the one that asked has its answer already.
	if len(e.f.agentSent) != 1 || e.f.agentSent[0]["session_id"] != "s2" || !strings.Contains(e.f.agentSent[0]["text"].(string), "另拆 issue") ||
		!strings.Contains(e.f.agentSent[0]["text"].(string), "the user's answer to a question from “迁移 Agent”") {
		t.Fatalf("messages: %v", e.f.agentSent)
	}
	// The same answer reported again (a retried resolve) writes nothing new.
	resolved(proto.Interaction{ID: "ix_q", MachineID: "box", SessionID: "s1", Kind: proto.IxQuestion, Questions: questions}, answers)
	if again := listDecisions(t, e, todoID, "?all=1"); len(again) != 2 || len(e.f.agentSent) != 1 {
		t.Fatalf("after a second report: %+v, %d messages", again, len(e.f.agentSent))
	}
	// A decision written by hand reaches every working Agent.
	e.must("POST", "/api/v1/todos/"+todoID+"/decisions", `{"question":"先发哪个平台？","choice":"iOS"}`)
	if len(e.f.agentSent) != 3 || !strings.Contains(e.f.agentSent[1]["text"].(string), "iOS") || !strings.Contains(e.f.agentSent[2]["text"].(string), "iOS") {
		t.Fatalf("messages after a decision by hand: %v", e.f.agentSent)
	}
	// Handed to an agent: the decisions go first (the hub's TestHandoffCarriesDecisions has the whole text).
	if res, _ := e.s.TodoHandoff(context.Background(), TodoHandoff{TodoID: todoID, Text: "发版"}); !strings.Contains(res.Text, "the user's answer to a question from “迁移 Agent”") ||
		!strings.Contains(res.Text, "用哪个迁移号？") || !strings.HasSuffix(res.Text, "\n\n发版") {
		t.Fatalf("handoff = %q", res.Text)
	}
}

// report_to_supervisor's decisions are the Agent's own calls on the to-do it works on: kept as the Agent's, shown to the
// supervisor with the report, told to the other Agents working on the to-do (never to the one that made them), and
// recorded once however often the same report is retried. An Agent on no to-do records nothing.
func TestReportToSupervisorRecordsDecisions(t *testing.T) {
	e := newTodoEnv(t, todoTestDB(t))
	ctx := context.Background()
	e.f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Title: "迁移 Agent", Status: proto.StatusWorking},
		proto.Session{SessionID: "s2", MachineID: "box", Title: "同伴 Agent", Status: proto.StatusWorking}, proto.Session{SessionID: "s3", MachineID: "box", Title: "闲着的 Agent"})
	todoID := e.create("天气 App 发 1.3 版").ID
	other := e.create("别的事").ID
	e.must("PUT", "/api/v1/todos/"+todoID+"/agents/box/s1", "")
	e.must("PUT", "/api/v1/todos/"+todoID+"/agents/box/s2", "")
	report := func(session, args string) proto.ToolResult {
		return e.s.agentTool(ctx, "box", session, "report_to_supervisor", json.RawMessage(args))
	}

	const args = `{"kind":"progress","text":"迁移脚本在跑","decisions":["迁移号用 0311","先发 iOS"]}`
	if res := report("s1", args); res.IsError {
		t.Fatalf("report: %+v", res)
	}
	rows := listDecisions(t, e, todoID, "")
	if len(rows) != 2 || rows[0].Choice != "迁移号用 0311" || rows[1].Choice != "先发 iOS" ||
		rows[0].Source != managerstore.DecisionAgent || rows[0].SourceMachine != "box" || rows[0].SourceSession != "s1" {
		t.Fatalf("recorded: %+v", rows)
	}
	if got := listDecisions(t, e, other, ""); len(got) != 0 {
		t.Fatalf("another to-do got decisions: %+v", got)
	}
	// The other Agent is told, once, with both; the one that made them is not.
	var told []string
	for _, a := range e.f.agentSent {
		if sid, _ := a["session_id"].(string); sid == "s2" {
			told = append(told, a["text"].(string))
		} else {
			t.Fatalf("a message to %v: %v", sid, a["text"])
		}
	}
	if len(told) != 1 || !strings.Contains(told[0], "迁移号用 0311") || !strings.Contains(told[0], "先发 iOS") ||
		!strings.Contains(told[0], "recorded by the Agent during the work, not decided by the user") {
		t.Fatalf("peer told: %q", told)
	}
	// A retry of the same report records and tells nothing more.
	if res := report("s1", args); res.IsError {
		t.Fatalf("retry: %+v", res)
	}
	if got := listDecisions(t, e, todoID, ""); len(got) != 2 || len(e.f.agentSent) != 1 {
		t.Fatalf("after a retry: %d decisions, %d messages", len(got), len(e.f.agentSent))
	}
	// A stopped Agent is not woken, and a successor's first message carries them.
	if h, _ := e.s.TodoHandoff(ctx, TodoHandoff{TodoID: todoID, Text: "发版"}); !strings.Contains(h.Text, "先发 iOS") {
		t.Fatalf("handoff = %q", h.Text)
	}
	// More than six, or an Agent on no open to-do: nothing is recorded.
	if res := report("s1", `{"kind":"progress","text":"x","decisions":["1","2","3","4","5","6","7"]}`); !res.IsError {
		t.Fatalf("seven decisions: %+v", res)
	}
	if res := report("s3", `{"kind":"progress","text":"x","decisions":["c"]}`); res.IsError {
		t.Fatalf("no to-do: %+v", res)
	}
	if got := listDecisions(t, e, todoID, ""); len(got) != 2 {
		t.Fatalf("decisions = %+v", got)
	}
}

// Without the database a report with decisions says so instead of pretending to have kept them.
func TestReportDecisionsNeedTheStore(t *testing.T) {
	e := newTodoEnv(t, nil)
	if res := e.s.agentTool(context.Background(), "box", "s1", "report_to_supervisor", json.RawMessage(`{"kind":"progress","text":"x","decisions":["c"]}`)); !res.IsError {
		t.Fatalf("without a store: %+v", res)
	}
}

// pausingAutoDoneStore closes the todo in the database, then tells the test and waits for it before answering, the
// way a slow round trip leaves room for other writers between the store's write and memory's.
type pausingAutoDoneStore struct {
	*managerstore.Store
	stored, release chan struct{}
}

func (p *pausingAutoDoneStore) CloseTodo(ctx context.Context, id string, c managerstore.Close, at time.Time) (*managerstore.TodoRow, bool, error) {
	r, ok, err := p.Store.CloseTodo(ctx, id, c, at)
	p.stored <- struct{}{}
	<-p.release
	return r, ok, err
}

// The database closed the todo: memory follows it even when something that does not touch done (an agent's title
// synced, a link) bumped the todo's updated time while the store was writing.
func TestAutoDoneFollowsTheStoreAfterAnUnrelatedBump(t *testing.T) {
	database := todoTestDB(t)
	st := &pausingAutoDoneStore{Store: database, stored: make(chan struct{}), release: make(chan struct{})}
	e := newTodoEnv(t, st)
	todo := e.create("修")
	type result struct {
		ok  bool
		err error
	}
	done := make(chan result, 1)
	go func() {
		ok, err := e.s.autoDoneTodo(context.Background(), todo.ID, "做完了", time.Now().Add(-time.Minute))
		done <- result{ok, err}
	}()
	<-st.stored
	todoEdites := e.s.todos.Edit() // as updateTodoAgentSnapshots does (todo_sessions.go)
	todoEdites.Item(todo.ID).UpdatedAt = time.Now().Add(time.Second)
	todoEdites.Close()
	close(st.release)
	if r := <-done; !r.ok || r.err != nil {
		t.Fatalf("autoDoneTodo = %v %v, want closed", r.ok, r.err)
	}
	if got := e.get(todo.ID); got.DoneAt == nil || got.DoneBy != managerstore.DoneByAuto || got.DoneReason != "做完了" {
		t.Fatalf("memory = %+v, want done by auto", got)
	}
	rows, err := database.ListTodos(context.Background())
	if err != nil || len(rows) != 1 || rows[0].DoneAt == nil || rows[0].DoneBy != managerstore.DoneByAuto {
		t.Fatalf("store = %+v %v", rows, err)
	}
}

// The user's reopen that reached the database first stands: the store refuses the stale judgment and memory stays
// open, as the database has it.
func TestAutoDoneRefusedByTheStoreLeavesItOpen(t *testing.T) {
	database := todoTestDB(t)
	e := newTodoEnv(t, database)
	todo := e.create("修")
	before := time.Now().Add(-time.Minute)
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":false}`)
	if ok, err := e.s.autoDoneTodo(context.Background(), todo.ID, "做完了", before); ok || err != nil {
		t.Fatalf("a stale judgment closed it: %v %v", ok, err)
	}
	if got := e.get(todo.ID); got.DoneAt != nil || got.ReopenedAt == nil {
		t.Fatalf("memory = %+v, want open", got)
	}
	rows, err := database.ListTodos(context.Background())
	if err != nil || len(rows) != 1 || rows[0].DoneAt != nil {
		t.Fatalf("store = %+v %v", rows, err)
	}
}

// A delayed done creation-id uses the guarded automatic-link transaction and mirrors only its committed result. A
// manual link committed after the automatic decision wins in both SQLite and assistant memory (#5732).
func TestDelayedDoneCreationStoreKeepsManualChoice(t *testing.T) {
	database := todoTestDB(t)
	s, _ := newQuietServiceOn(t, database)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, row := range []managerstore.TodoRow{
		{ID: "t_done", Title: "done", CreatedAt: now, UpdatedAt: now, DoneAt: &now},
		{ID: "t_hand", Title: "hand", CreatedAt: now, UpdatedAt: now},
	} {
		if err := database.CreateTodo(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	reloadTodos(t, s)
	if _, err := database.LinkTodoAgentWithSource(ctx, "t_hand", "box", "s_choice", "", "", "", "", "manual", "", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	linked := s.autoLinkTodos("box", []proto.Session{{SessionID: "s_choice", MachineID: "box", Status: proto.StatusWorking,
		Hierarchy: &proto.SessionHierarchy{CreationID: "t_done"}, UpdatedAt: now.Add(2 * time.Second)}})
	if linked {
		t.Fatal("a late manual membership was reported as a new delayed auto-link")
	}
	if got := todoNow(s, "t_done"); len(got.Agents) != 0 {
		t.Fatalf("memory overrode the later manual choice: %+v", got.Agents)
	}
	rows, err := database.ListAllTodoAgents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.MachineID == "box" && row.SessionID == "s_choice" && (row.TodoID != "t_hand" || row.ReleasedAt != nil) {
			t.Fatalf("database membership = %+v", row)
		}
	}

	linked = s.autoLinkTodos("box", []proto.Session{{SessionID: "s_exact", MachineID: "box", Status: proto.StatusWorking,
		Hierarchy: &proto.SessionHierarchy{CreationID: "t_done"}, UpdatedAt: now.Add(3 * time.Second)}})
	if !linked {
		t.Fatal("the exact unlinked done creation was not retained")
	}
	got := todoNow(s, "t_done")
	if got.DoneAt == nil || len(got.Agents) != 1 || got.Agents[0].SessionID != "s_exact" {
		t.Fatalf("done creation after the guarded store write = %+v", got)
	}
}

// createTaskTodo is createTodo for a plan's task, in the knowledge-base project the task names (a slug; "" for none).
func (s *Service) createTaskTodo(ctx context.Context, title, notes, origin, planID, project string) (Todo, error) {
	return s.insertTodo(ctx, s.taskTodoRow(ctx, "todo_"+randomHex(8), title, notes, origin, planID, project))
}

// applyTodoRow puts a todo's row as it now is in the store into memory and lets everything that follows from done
// happen as for the user's PATCH: its agents' links count again or no longer do (sessions lose or regain the todo,
// the nodes' persona_todo tokens follow), and the apps refetch.
func (s *Service) applyTodoRow(ctx context.Context, id string, row managerstore.TodoRow) (Todo, bool) {
	out, doneKeys, ok := s.setTodoRow(id, row)
	if ok {
		s.todoRowSet(ctx, doneKeys)
	}
	return out, ok
}
