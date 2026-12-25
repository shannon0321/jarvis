package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskPlanSaysDuplicatesForTodoPRURL(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "Repair upload parser", "Improve parsing.", "", "")
	if err != nil {
		t.Fatal(err)
	}
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).PRURL = "https://github.com/example/project/pull/1234"
	todoEdit.Close()
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Coordinate release", "prompt": "Follow up on #1234", "machine": "box", "cwd": "/code/app",
	}}})
	res, err := s.toolTaskPlan(ctx, "conv1", raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "Possible duplicates") || !strings.Contains(res, todo.ID) || !strings.Contains(res, "#1234") {
		t.Fatalf("missing PR-linked to-do duplicate warning: %s", res)
	}
	waitFor(t, "the new task", func() bool { return todoCount(s) == 2 })
}

// A task that names an open to-do as what it comes after, belongs to or relates to is not told that to-do, or the
// Agent still at work on it in the same folder, is a duplicate of it, however alike they read; the warning header
// stays one short line.
func TestTaskPlanDoesNotCallItsLinkedTodosDuplicates(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	links := []struct {
		field string
		value func(id string) any
	}{
		{"after", func(id string) any { return []string{id} }},
		{"part_of", func(id string) any { return id }},
		{"related_to", func(id string) any { return []string{id} }},
	}
	var running []proto.Session
	for i, link := range links {
		title, ref := fmt.Sprintf("Repair upload parser %d", i), fmt.Sprintf("#123%d", i)
		prior, err := s.createTodo(ctx, title, "Follow up on "+ref+".", "", "")
		if err != nil {
			t.Fatal(err)
		}
		agent := fmt.Sprintf("prior-agent-%d", i)
		if err := s.linkTodoAgent(ctx, prior.ID, "box", agent, title, "/code/app", "claude"); err != nil {
			t.Fatal(err)
		}
		running = append(running, proto.Session{SessionID: agent, MachineID: "box", Cwd: "/code/app", Agent: "claude", Title: title,
			LastText: "Working on " + ref, State: proto.StateWorking, Status: proto.StatusWorking})
		f.setSessions("box", running...)
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": title, "prompt": "Follow up on " + ref,
			"machine": "box", "cwd": "/code/app", link.field: link.value(prior.ID)}}})
		res, err := s.toolTaskPlan(ctx, "conv1", raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, warnings, found := strings.Cut(res, "Possible duplicates"); found && (strings.Contains(warnings, prior.ID) || strings.Contains(warnings, "session_id="+agent+")")) {
			t.Fatalf("%s: a linked to-do or its running Agent was called a duplicate:\n%s", link.field, res)
		}
	}
	// The same to-do and its running Agent are still duplicates of a task that does not name the to-do.
	s2, f2 := newQuietService(t)
	other, err := s2.createTodo(ctx, "Migrate billing export", "Follow up on #4321.", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.linkTodoAgent(ctx, other.ID, "box", "billing-agent", "Migrate billing export", "/code/billing", "claude"); err != nil {
		t.Fatal(err)
	}
	f2.setSessions("box", proto.Session{SessionID: "billing-agent", MachineID: "box", Cwd: "/code/billing", Agent: "claude",
		Title: "Migrate billing export", State: proto.StateWorking, Status: proto.StatusWorking})
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "Migrate billing export", "prompt": "Follow up on #4321",
		"machine": "box", "cwd": "/code/billing"}}})
	if res, err := s2.toolTaskPlan(ctx, "conv1", raw); err != nil || !strings.Contains(res, other.ID) || !strings.Contains(res, "session_id=billing-agent)") {
		t.Fatalf("an unlinked task lost the duplicate warning for a to-do and its running Agent: %v\n%s", err, res)
	}
	header, _, _ := strings.Cut(prompts.RenderPlanDuplicates([]prompts.PlanDuplicate{{Title: "x", Hints: []prompts.PlanDuplicateHint{{Todo: "todo_y", Title: "y"}}}}), "\n")
	if len(header) > 150 {
		t.Fatalf("the duplicate warning is %d bytes: %s", len(header), header)
	}
}

// A new to-do that stands alone in the repository of an open parent's subtasks is told that parent, with the call that
// attaches it: a plan of one task easily leaves part_of out. Nothing is refused or moved, and no parent of another
// repository, folder or conversation is named, nor one whose subtasks are all closed.
func TestTaskPlanNamesThePossibleParentOfAStandaloneTask(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *db.DB) {
		requestTestSetup(t, env)
		s := env.s
		env.f.answerNode("worktree.status", func(_ string, raw json.RawMessage) (any, error) {
			var in struct{ Cwd string }
			_ = json.Unmarshal(raw, &in)
			switch {
			case strings.HasPrefix(in.Cwd, "/worktrees/app/"): // a task's own checkout of /code/app
				return proto.WorktreeStatus{Worktree: true, Path: in.Cwd, Root: "/code/app", Branch: "task"}, nil
			case strings.HasPrefix(in.Cwd, "/code/"):
				return proto.WorktreeStatus{Path: in.Cwd, Branch: "main"}, nil
			}
			return proto.WorktreeStatus{}, nil // in no repository
		})
		plan := func(self, parent string, cwd string, titles ...string) string {
			t.Helper()
			args := map[string]any{}
			if parent != "" {
				args["part_of"] = parent
			}
			var tasks []map[string]any
			for _, title := range titles {
				task := batchTask(title)
				task["cwd"] = cwd
				tasks = append(tasks, task)
			}
			args["tasks"] = tasks
			out := pieceTool(t, s, self, "task_plan", args)
			requestTestIdle(t, s)
			return out
		}
		const title = "Example service rework, every layer from the store to the screen"
		if out := plan("conv1", title, "/worktrees/app/one", "Rework the store", "Rework the screen"); strings.Contains(out, "Possible parents") {
			t.Fatalf("subtasks were told of a parent:\n%s", out)
		}
		plan("conv1", "Unrelated tidying", "/work", "Sort the notes", "Sort the photos")
		parent := mustTodo(t, s, title) // the whole title, however long

		out := plan("conv1", "", "/code/app", "Audit the adapters")
		alone := mustTodo(t, s, "Audit the adapters")
		attach := fmt.Sprintf("“%s” (2 open subtasks): todo_update(id=%s, part_of=%s)", title, alone.ID, parent.ID)
		if alone.PartOf != "" || !strings.Contains(out, "Possible parents") || !strings.HasSuffix(out, "\n- "+attach) {
			t.Fatalf("standalone task (part of %q), want %q alone in:\n%s", alone.PartOf, attach, out)
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": alone.ID, "part_of": parent.ID})
		if got := todoNow(s, alone.ID); got.PartOf != parent.ID {
			t.Fatalf("the call the hint gives did not attach the task: %+v", got)
		}

		for name, out := range map[string]string{
			"another repository":   plan("conv1", "", "/code/other", "Fix the other repository"),
			"no repository":        plan("conv1", "", "/work", "Sort the receipts"),
			"another conversation": plan("conv2", "", "/code/app", "Read the change log"),
			"part_of given":        plan("conv1", parent.ID, "/code/app", "Rework the queue"),
		} {
			if strings.Contains(out, "Possible parents") {
				t.Errorf("%s: a parent was named:\n%s", name, out)
			}
		}

		// A to-do taken up again by its id has its place already: a parent is not offered to itself.
		again := batchTask("Finish the rework")
		again["todo_id"] = parent.ID
		if out := pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{again}}); strings.Contains(out, "Possible parents") {
			t.Errorf("a parent was named to itself:\n%s", out)
		}
		requestTestIdle(t, s)

		// Named by its title, which may have grown since, a parent is found and not opened a second time.
		renamed := title + ", and the tools around it"
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": parent.ID, "title": renamed})
		plan("conv1", renamed, "/code/app", "Rework the tools")
		if got := mustTodo(t, s, "Rework the tools"); got.PartOf != parent.ID {
			t.Fatalf("a parent named by its whole title was not found: %+v", got)
		}

		for _, done := range []string{"Rework the store", "Rework the screen", "Audit the adapters", "Rework the queue", "Rework the tools"} {
			if _, err := s.editTodo(t.Context(), mustTodo(t, s, done).ID, db.TodoEdit{Done: new(true)}); err != nil {
				t.Fatal(err)
			}
		}
		if out := plan("conv1", "", "/code/app", "Start something else"); strings.Contains(out, "Possible parents") {
			t.Fatalf("a parent with no open subtask was named:\n%s", out)
		}
	})
}
