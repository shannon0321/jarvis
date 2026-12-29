package assistant

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo/related"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestExplicitTodoRelationsAreSymmetricAndDurable(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, database *managerstore.Store) {
		s := e.s
		setSettings(t, s, func(settings *Settings) { settings.Main = "conv1" })
		create := func(title string, peers ...string) Todo {
			args := map[string]any{"title": title}
			if len(peers) > 0 {
				args["related_to"] = peers
			}
			pieceTool(t, s, "conv1", "todo_create", args)
			return mustTodo(t, s, title)
		}
		a := create("Build the release")
		b := create("Check the release", a.ID, a.ID)
		c := create("Roll out the release")
		args := map[string]any{"id": b.ID, "related_to": []string{a.ID, c.ID}}
		pieceRefused(t, s, "another", "todo_update", args, "only the main conversation")
		pieceTool(t, s, "conv1", "todo_update", args)
		for id, want := range map[string][]string{a.ID: {b.ID}, c.ID: {b.ID}, b.ID: {a.ID, c.ID}} {
			slices.Sort(want)
			if got := todoNow(s, id).RelatedIDs; !slices.Equal(got, want) {
				t.Fatalf("%s related_ids = %v, want %v", id, got, want)
			}
		}
		connected := []string{b.ID, c.ID}
		slices.Sort(connected)
		if got := s.relatedTodoIDs(a.ID); !slices.Equal(got, connected) {
			t.Fatalf("connected peers = %v, want %v", got, connected)
		}
		var view struct{ Todos []Todo }
		if err := json.Unmarshal(e.must(http.MethodGet, "/api/v1/todos", "").Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(view.Todos, func(td Todo) bool { return td.ID == a.ID && slices.Equal(td.RelatedIDs, []string{b.ID}) }) {
			t.Fatal("list omitted reciprocal related_ids")
		}
		if database != nil {
			fresh := newTodoEnv(t, database).s
			if err := fresh.ensureTodosLoaded(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := fresh.relatedTodoIDs(a.ID); !slices.Equal(got, connected) {
				t.Fatalf("after reload peers = %v", got)
			}
		}
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": a.ID, "related_to": []string{a.ID}}, "itself")
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": a.ID, "related_to": []string{"todo_missing"}}, "no to-do")
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": b.ID, "related_to": []string{}})
		for _, td := range []Todo{a, b, c} {
			if got := todoNow(s, td.ID).RelatedIDs; len(got) != 0 {
				t.Fatalf("%s retained %v after clearing the shared edges", td.ID, got)
			}
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": a.ID, "related_to": []string{c.ID}})
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": c.ID, "state": "deleted"})
		if got := s.relatedTodoIDs(a.ID); len(got) != 0 {
			t.Fatalf("deleted peer is still reachable: %v", got)
		}
	})
}

func TestTaskPlanResolvesExplicitTodoIDsAndBatchSlots(t *testing.T) {
	for _, backing := range []string{"memory", "store"} {
		t.Run(backing, func(t *testing.T) {
			var store Store
			if backing == "store" {
				store = todoTestDB(t)
			}
			s, _ := newQuietServiceOn(t, store)
			existing, err := s.createTodo(t.Context(), "Existing prerequisite", "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			task := func(title string, peers ...string) map[string]any {
				a := map[string]any{"title": title, "prompt": "Coordinate with the release owner", "machine": "box", "cwd": "/code/app"}
				if len(peers) > 0 {
					a["related_to"] = peers
				}
				return a
			}
			pieceRefused(t, s, "conv1", "task_plan", map[string]any{"tasks": []any{task("Invalid slot", "#2")}}, "invalid task slot")
			receipt := pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []any{
				task("Build", "#2", existing.ID), task("Rollout", "#1"), task("Separate work"),
			}})
			plan := planIDRe.FindString(receipt)
			started, err := s.loadPlan(t.Context(), plan)
			if err != nil || started == nil {
				t.Fatalf("loadPlan: %+v %v", started, err)
			}
			a, b, separate := started.Tasks[0], started.Tasks[1], started.Tasks[2]
			want := []string{b.TodoID, existing.ID}
			slices.Sort(want)
			if a.Error != "" || b.Error != "" || !slices.Equal(todoNow(s, a.TodoID).RelatedIDs, want) ||
				!slices.Equal(todoNow(s, b.TodoID).RelatedIDs, []string{a.TodoID}) || len(todoNow(s, separate.TodoID).RelatedIDs) != 0 {
				t.Fatalf("plan tasks or edges: %+v; got %v %v %v", started.Tasks, todoNow(s, a.TodoID).RelatedIDs, todoNow(s, b.TodoID).RelatedIDs, todoNow(s, separate.TodoID).RelatedIDs)
			}
		})
	}
}

func TestRelatedTodoGetAndPeerTranscriptAreReadOnly(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": "Release peer", "related_to": []string{root.ID}})
	peer := mustTodo(t, s, "Release peer")
	for id, source := range map[string]string{"peer-worker": sourceWorker, "peer-leader": sourceLeader} {
		if err := s.linkTodoAgentWithSource(t.Context(), peer.ID, "box", id, id, "/code/app", "claude", "", source, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.setSessions("box", boxAgent("s1"), boxAgent("peer-worker"), boxAgent("peer-leader"))
	f.mu.Lock()
	f.items = []proto.Item{{Seq: 1, Role: "assistant", Kind: proto.KindText, Text: "Reviewed the release contract"}}
	f.mu.Unlock()

	report := leaderCall(s, "todo_get", map[string]any{"id": root.ID})
	var structured struct {
		RelatedTodos []related.Summary `json:"related_todos"`
	}
	if report.IsError || !strings.Contains(report.Content[0].Text, "related_todos:") ||
		json.Unmarshal(report.StructuredContent, &structured) != nil || len(structured.RelatedTodos) != 1 {
		t.Fatalf("todo_get = %+v", report)
	}
	got := structured.RelatedTodos[0]
	if got.TodoID != peer.ID || got.Title != peer.Title || got.Status == "" || got.Supervisor == nil ||
		got.Supervisor.SessionID != "peer-leader" || len(got.Workers) != 1 || got.Workers[0].SessionID != "peer-worker" {
		t.Fatalf("related peer = %+v", got)
	}
	if res := leaderCall(s, "todo_get", map[string]any{"id": peer.ID}); res.IsError {
		t.Fatalf("read linked peer: %+v", res)
	}
	if res := leaderCall(s, "agent_read", map[string]any{"todo_id": peer.ID, "session_id": "peer-leader"}); res.IsError || !strings.Contains(res.Content[0].Text, "Reviewed the release contract") {
		t.Fatalf("read peer session: %+v", res)
	}
	if res := leaderCall(s, "agent_send", map[string]any{"todo_id": peer.ID, "text": "Do different work"}); !res.IsError {
		t.Fatal("an explicit relationship granted write authority")
	}
	pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": peer.ID, "related_to": []string{}})
	if res := leaderCall(s, "todo_get", map[string]any{"id": peer.ID}); !res.IsError {
		t.Fatal("clearing the link did not revoke peer read access")
	}
}

func TestTodoGetCursorAndRelatedHistory(t *testing.T) {
	env := newTodoEnv(t, nil)
	s := env.s
	ctx := t.Context()
	root := env.create("Current work")
	direct := env.create("Direct work")
	if _, err := s.editTodo(ctx, root.ID, managerstore.TodoEdit{RelatedTo: &[]string{direct.ID}}); err != nil {
		t.Fatal(err)
	}
	var historical []string
	for range 52 {
		item := env.create("Earlier work")
		done := true
		if _, err := s.editTodo(ctx, item.ID, managerstore.TodoEdit{Done: &done, RelatedTo: &[]string{direct.ID}}); err != nil {
			t.Fatal(err)
		}
		historical = append(historical, item.ID)
	}
	active := env.create("Live follow-up")
	if _, err := s.editTodo(ctx, active.ID, managerstore.TodoEdit{RelatedTo: &[]string{direct.ID}}); err != nil {
		t.Fatal(err)
	}
	read := func(version string, history bool) struct {
		StateVersion string            `json:"state_version"`
		Unchanged    bool              `json:"unchanged"`
		Related      []related.Summary `json:"related_todos"`
	} {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"id": root.ID, "state_version": version, "include_related_history": history})
		result, err := s.toolTodoGetResult(ctx, "", "", args, false)
		var got struct {
			StateVersion string            `json:"state_version"`
			Unchanged    bool              `json:"unchanged"`
			Related      []related.Summary `json:"related_todos"`
		}
		if err != nil || json.Unmarshal(result.StructuredContent, &got) != nil || got.StateVersion == "" {
			t.Fatalf("read cursor: %+v, %v", result, err)
		}
		return got
	}
	initial := read("", false)
	if len(initial.Related) != 1 || initial.Related[0].TodoID != direct.ID {
		t.Fatalf("default view should keep only direct links: %+v", initial)
	}
	if got := read(initial.StateVersion, false); !got.Unchanged || len(got.Related) != 0 {
		t.Fatalf("unchanged read expanded payload: %+v", got)
	}
	if got := read(initial.StateVersion, true); got.Unchanged || len(got.Related) != len(historical)+2 {
		t.Fatalf("explicit history = %+v", got)
	}
	title := "Revised direct work"
	if _, err := s.editTodo(ctx, direct.ID, managerstore.TodoEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if got := read(initial.StateVersion, false); got.Unchanged || len(got.Related) != 1 || got.Related[0].Title != title {
		t.Fatalf("changed peer did not invalidate cursor: %+v", got)
	}
}
