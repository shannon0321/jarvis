package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The manager validates and persists part_of and after for planned tasks and edits to existing to-dos.

func pieceTool(t *testing.T, s *Service, self, name string, args map[string]any) string {
	t.Helper()
	out, err := runJSON(t, s, self, name, args)
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return out
}

func pieceRefused(t *testing.T, s *Service, self, name string, args map[string]any, want string) {
	t.Helper()
	out, err := runJSON(t, s, self, name, args)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s %v: got %q, %v; want an error with %q", name, args, out, err, want)
	}
}

func TestTodoPiecesTools(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		s := e.s
		pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": "Search page"})
		root := mustTodo(t, s, "Search page")
		if root.PartOf != "" || len(root.After) != 0 || root.Origin != "" {
			t.Fatalf("a plain to-do: %+v", root)
		}

		for _, link := range []map[string]any{{"part_of": root.ID}, {"after": []string{root.ID}}} {
			link["title"] = "Placeholder"
			pieceRefused(t, s, "conv1", "todo_create", link, "task_plan")
		}
		if count := todoCount(s); count != 1 {
			t.Fatalf("refused creates left %d to-dos", count)
		}

		piece := func(title string, after ...string) Todo {
			pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": title})
			row := mustTodo(t, s, title)
			args := map[string]any{"id": row.ID, "part_of": " " + root.ID + " "}
			if len(after) > 0 {
				args["after"] = after
			}
			pieceTool(t, s, "conv1", "todo_update", args)
			return todoNow(s, row.ID)
		}
		api := piece("API fields")
		front := piece("Front end", api.ID, " ", api.ID)
		tests := piece("Tests", front.ID)
		if front.PartOf != root.ID || !slices.Equal(front.After, []string{api.ID}) {
			t.Fatalf("after, cleaned: %+v", front)
		}

		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "part_of": "todo_nope"}, `no to-do "todo_nope"`)
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "part_of": api.ID}, "dependency cycle")
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "part_of": api.ID, "after": []string{}})
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "after": []string{root.ID}}, "dependency cycle")
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "part_of": root.ID, "after": []string{front.ID}})
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "after": "todo_a"}, "a list of to-do ids")
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": api.ID, "part_of": api.ID}, "the to-do itself")
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": api.ID, "after": []string{api.ID}}, "dependency cycle")
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": api.ID, "after": []string{tests.ID}}, "dependency cycle")
		pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": "Another request"})
		other := mustTodo(t, s, "Another request")
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "part_of": other.ID})
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": other.ID, "part_of": front.ID}, "cyclic")
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": other.ID, "part_of": other.ID}, "the to-do itself")
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "part_of": ""})

		// Explicit [] and "" clear the respective links.
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "after": []string{front.ID, api.ID}})
		if got := mustTodo(t, s, "Tests"); !slices.Equal(got.After, []string{front.ID, api.ID}) {
			t.Fatalf("after replaced: %+v", got.After)
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "after": []string{}})
		if got := mustTodo(t, s, "Tests"); got.PartOf != root.ID || len(got.After) != 0 {
			t.Fatalf("after cleared: %+v", got)
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": front.ID, "part_of": other.ID})
		if got := mustTodo(t, s, "Front end"); got.PartOf != other.ID || !slices.Equal(got.After, []string{api.ID}) {
			t.Fatalf("moved to another request: %+v", got)
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": front.ID, "part_of": ""})
		if got := mustTodo(t, s, "Front end"); got.PartOf != "" || !slices.Equal(got.After, []string{api.ID}) {
			t.Fatalf("no longer a piece: %+v", got)
		}

		// Read back as the store keeps them (a restart reads them again).
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": tests.ID, "after": []string{api.ID}})
		reloadTodos(t, s)
		if got := mustTodo(t, s, "Tests"); got.PartOf != root.ID || !slices.Equal(got.After, []string{api.ID}) {
			t.Fatalf("after a reload: %+v", got)
		}
	})
}

func TestTodoUpdateAcceptsStandalonePrerequisite(t *testing.T) {
	s, _ := newQuietService(t)
	pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": "Prerequisite"})
	pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": "Dependent"})
	a, b := mustTodo(t, s, "Prerequisite"), mustTodo(t, s, "Dependent")
	pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": b.ID, "after": []string{a.ID}})
	if got := todoNow(s, b.ID); got.PartOf != "" || !slices.Equal(got.After, []string{a.ID}) {
		t.Fatalf("standalone prerequisite = %+v", got)
	}
}

func TestTodoPiecesAPI(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		send := func(method, path, body string) Todo {
			var res struct{ Todo Todo }
			_ = json.Unmarshal(e.must(method, path, body).Body.Bytes(), &res)
			return res.Todo
		}
		root := send("POST", "/api/v1/todos", `{"title":"Move house"}`)
		a := send("POST", "/api/v1/todos", `{"title":"Book the van"}`)
		b := send("POST", "/api/v1/todos", `{"title":"Pack the kitchen"}`)
		if got := send("PATCH", "/api/v1/todos/"+a.ID, `{"part_of":"`+root.ID+`"}`); got.PartOf != root.ID {
			t.Fatalf("part_of: %+v", got)
		}
		got := send("PATCH", "/api/v1/todos/"+b.ID, `{"part_of":"`+root.ID+`","after":["`+a.ID+`"]}`)
		if got.PartOf != root.ID || !slices.Equal(got.After, []string{a.ID}) {
			t.Fatalf("after: %+v", got)
		}
		// The list carries them; a to-do that is no piece carries neither.
		var list struct{ Todos []map[string]any }
		_ = json.Unmarshal(e.must("GET", "/api/v1/todos", "").Body.Bytes(), &list)
		for _, td := range list.Todos {
			_, hasPart := td["part_of"]
			_, hasAfter := td["after"]
			switch td["id"] {
			case root.ID:
				if hasPart || hasAfter {
					t.Fatalf("the root: %v", td)
				}
			case b.ID:
				if td["part_of"] != root.ID || !hasAfter {
					t.Fatalf("the piece: %v", td)
				}
			}
		}
		for _, body := range []string{`{"part_of":"todo_nope"}`, `{"after":["` + root.ID + `"]}`, `{"part_of":7}`, `{"part_of":"` + b.ID + `"}`} {
			if w := e.do("PATCH", "/api/v1/todos/"+root.ID, body); w.Code != http.StatusBadRequest {
				t.Errorf("%s: %d %s", body, w.Code, w.Body)
			}
		}
		if w := e.do("PATCH", "/api/v1/todos/"+a.ID, `{"after":["`+b.ID+`"]}`); w.Code != http.StatusBadRequest {
			t.Errorf("a cycle: %d %s", w.Code, w.Body)
		}
		if got := send("PATCH", "/api/v1/todos/"+b.ID, `{"part_of":null}`); got.PartOf != "" || !slices.Equal(got.After, []string{a.ID}) {
			t.Fatalf("cleared: %+v", got)
		}
	})
}

// A task_plan task names its place in a request; the to-do it starts on carries it, whether new or a piece recorded
// before (todo_id), and the recorded piece keeps its id.
func TestTaskPlanPieces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := dispatchTestService(t)
		ctx := context.Background()
		pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": "Search page"})
		root := mustTodo(t, s, "Search page")
		first := inspectTestTask("")
		first.Title, first.PartOf = "API fields", root.ID
		first.DoneWhen = []string{"Document the API fields."}
		if _, err := s.planTasksIn(ctx, "conv1", first); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		api := mustTodo(t, s, "API fields")
		if api.PartOf != root.ID || len(api.Agents) != 1 {
			t.Fatalf("planned prerequisite = %+v", api)
		}

		task := inspectTestTask("")
		task.Title, task.PartOf, task.After = "Back end", root.ID, []string{api.ID}
		task.DoneWhen = []string{"Describe the backend contract."}
		if _, err := s.planTasksIn(ctx, "conv1", task); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		back := mustTodo(t, s, "Back end")
		if back.PartOf != root.ID || !slices.Equal(back.After, []string{api.ID}) || len(back.Agents) != 0 {
			t.Fatalf("the dependent must wait before dispatch: %+v", back)
		}

		if count := todoCount(s); count != 3 {
			t.Fatalf("%d to-dos: want one request and two planned tasks", count)
		}
	})
}

func TestTaskPlanGroupsCreateReuseAndFollowUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := dispatchTestService(t)
		root := createRequestAndPiece(t, s, "conv1", "Demo release", "", "", nil)
		task := func(title string) map[string]any {
			out := part("", title, nil)
			delete(out, "part_of")
			out["agent"] = "new: parallel" // their titles are alike
			return out
		}
		plan := func(parent, group string, titles ...string) {
			args := map[string]any{"part_of": parent}
			if group != "" {
				args["group"] = group
			}
			var tasks []map[string]any
			for _, title := range titles {
				tasks = append(tasks, task(title))
			}
			args["tasks"] = tasks
			pieceTool(t, s, "conv1", "task_plan", args)
			synctest.Wait()
		}
		pieceRefused(t, s, "conv1", "task_plan", map[string]any{"group": "Visual polish", "tasks": []map[string]any{task("Invalid")}}, "group requires part_of")
		pieceRefused(t, s, "conv1", "task_plan", map[string]any{
			"part_of": root.ID, "group": "Invalid topic",
			"tasks": []map[string]any{part(root.ID, "Invalid task", map[string]any{"after": []string{root.ID}})},
		}, "dependency cycle")
		if todoCount(s) != 1 {
			t.Fatal("rejected plan left a group or a slice")
		}
		plan(root.ID, "Visual polish", "Layout", "Typography", "Contrast")
		group := mustTodo(t, s, "Visual polish")
		if group.PartOf != root.ID || group.PlanID != "" || group.Supervision != nil || len(group.Agents) != 0 {
			t.Fatalf("group is not a pure container: %+v", group)
		}
		plan(root.ID, "visual POLISH", "Spacing")
		plan(group.ID, "", "Icons")
		plan(mustTodo(t, s, "Layout").ID, "", "Layout fix")
		for _, title := range []string{"Layout", "Typography", "Contrast", "Spacing", "Icons", "Layout fix"} {
			row := mustTodo(t, s, title)
			if row.PartOf != group.ID || len(row.Agents) != 1 || row.Agents[0].Cwd != "/code/"+title {
				t.Fatalf("slice %s: %+v", title, row)
			}
		}
		plan(root.ID, "Docs topic", "Guide")
		one := mustTodo(t, s, "Docs topic")
		if mustTodo(t, s, "Guide").PartOf != one.ID {
			t.Fatal("the first and only slice did not get a topic")
		}
		pieceRefused(t, s, "conv1", "task_plan", map[string]any{
			"part_of": group.ID, "group": "Too deep", "tasks": []map[string]any{task("Invalid")},
		}, root.ID)
	})
}

func TestTodoToolsFoldNestedActionUnderItsTopic(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	root := createRequestAndPiece(t, s, "", "Demo release", "", "", nil)
	topic := createRequestAndPiece(t, s, "", "Visual polish", "", root.ID, nil)
	leaf := createRequestAndPiece(t, s, "", "Check contrast", "", topic.ID, nil)
	out := pieceTool(t, s, "conv1", "todo_list", map[string]any{})
	if !strings.Contains(out, "\n  - "+topic.ID) || !strings.Contains(out, "\n    - "+leaf.ID) {
		t.Fatalf("the default list did not fold the topic and its action: %s", out)
	}
}

// createPieceTodo inserts a request piece with its links, before an Agent is linked.
func (s *Service) createPieceTodo(ctx context.Context, conversation, title, notes string, plan managerstore.TodoEdit) (Todo, error) {
	now := time.Now().UTC()
	row := managerstore.TodoRow{ID: "todo_" + randomHex(8), Title: title, Notes: notes, CreatedAt: now, UpdatedAt: now,
		Origin: conversation, Quiet: s.quietTask(ctx, conversation)}
	plan.Title, plan.Notes, plan.Done = nil, nil, nil
	plan.Apply(&row, now)
	return s.insertTodo(ctx, row)
}
