package assistant

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func batchTask(title string) map[string]any {
	return map[string]any{
		"title": title, "prompt": "Inspect the queue", "machine": "server", "cwd": "/code/app",
		"done_when": []string{"Report the outcome"},
	}
}

func TestTaskPlanDispatchesForwardSlotDAG(t *testing.T) {
	for _, gated := range []bool{false, true} {
		t.Run(fmt.Sprintf("acceptance_gate_%t", gated), func(t *testing.T) {
			env := newTodoEnv(t, nil)
			root := requestTestSetup(t, env)
			if gated {
				env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
			}
			tasks := []map[string]any{batchTask("Summary"), batchTask("Build"), batchTask("Check"),
				batchTask("Review"), batchTask("Measure")}
			tasks[0]["after"] = []string{"#2", "#3", "#4", "#5"}
			if gated {
				for _, task := range tasks {
					task["part_of"] = root.ID
				}
			}
			_ = pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": tasks})
			p := dispatchedFeedPlan(t, env.s, "conv1")
			requestTestIdle(t, env.s)
			summary := p.Tasks[0]
			if p.State != planStarted || summary.Title != "Summary" || summary.TodoID == "" {
				t.Fatalf("summary did not keep its original slot: %+v", p)
			}
			var want []string
			dependent := todoNow(env.s, summary.TodoID)
			for _, task := range p.Tasks[1:] {
				prereq := todoNow(env.s, task.TodoID)
				if task.Error != "" || prereq.CreatedAt.After(dependent.CreatedAt) || len(prereq.Agents) != 1 {
					t.Fatalf("prerequisite %s did not dispatch before its dependent: %+v", task.Title, prereq)
				}
				if prereq.PartOf != dependent.PartOf {
					t.Fatalf("mismatched parent: %q versus %q", prereq.PartOf, dependent.PartOf)
				}
				want = append(want, prereq.ID)
			}
			if !slices.Equal(dependent.After, want) || len(dependent.Agents) != 0 {
				t.Fatalf("summary started early or did not store real IDs: %+v", dependent)
			}
			requestTestBlockers(t, env.s, p.ID, 0, want...)
			for i, id := range want {
				if gated {
					acceptTodo(t, env.s, id)
				} else if ok, err := env.s.autoDoneTodo(t.Context(), id, "Completed", time.Now()); err != nil || !ok {
					t.Fatalf("complete prerequisite: %t, %v", ok, err)
				}
				env.s.sweepAdmissionQueue(t.Context())
				requestTestIdle(t, env.s)
				starts := len(todoNow(env.s, summary.TodoID).Agents)
				if i < len(want)-1 && starts != 0 || i == len(want)-1 && starts != 1 {
					t.Fatalf("after %d prerequisites, summary has %d agents", i+1, starts)
				}
			}
		})
	}
}

// A rejected plan's receipt carries its refusal code and a reason for the owner's card.
func TestTaskPlanRejectionCarriesItsRefusalCode(t *testing.T) {
	s, f, _ := briefService(t, "inspect the queue")
	f.mu.Lock()
	f.hello.Locale = "en"
	f.mu.Unlock()
	cycle := []map[string]any{batchTask("First"), batchTask("Second")}
	cycle[0]["after"], cycle[1]["after"] = []string{"#2"}, []string{"#1"}
	elsewhere := batchTask("Elsewhere")
	elsewhere["machine"] = "nowhere"
	long := batchTask("Long")
	long["done_when"] = []string{strings.Repeat("x", criteria.Max+1)}
	for want, tasks := range map[string][]map[string]any{
		proto.WorkErrorDependencyCycle: cycle,
		proto.WorkErrorComputer:        {elsewhere},
		proto.WorkErrorTooLong:         {long, elsewhere},
	} {
		raw, err := json.Marshal(map[string]any{"tasks": tasks})
		if err != nil {
			t.Fatal(err)
		}
		r := s.Tool(t.Context(), ToolCall{Name: "task_plan", Arguments: raw, MachineID: "server", SessionID: "conv1"})
		wantReceipt := proto.WorkReceipt{V: 1, Tool: "task_plan", ErrorCode: want, Reason: clip(oneLine(resultText(r)), 240)}
		if got := workReceipt(t, "task_plan", r); !r.IsError || wantReceipt.Reason == "" || !reflect.DeepEqual(got, wantReceipt) {
			t.Errorf("%s: error=%t receipt %+v, want %+v", want, r.IsError, got, wantReceipt)
		}
	}
}

func TestTaskPlanRejectsEveryInvalidTaskBeforeWriting(t *testing.T) {
	s, _, _ := briefService(t, "inspect the queue")
	tasks := []map[string]any{batchTask("First"), batchTask("Second"), batchTask("Third"),
		batchTask("Fourth"), batchTask("Fifth")}
	tasks[0]["after"] = []string{"#2"}
	tasks[1]["after"] = []string{"#1"}
	tasks[2]["done_when"] = []string{strings.Repeat("界", criteria.Max+1), strings.Repeat("é", criteria.Max+2)}
	tasks[3]["after"] = []string{"#4", "#8", "todo_missing"}
	tasks[3]["done_when"] = []string{" ", "\t"}
	tasks[4]["title"] = strings.Repeat("z", criteria.Max+1)
	tasks[4]["readonly"] = true
	tasks[4]["related_to"] = []string{"#5", "#7"}
	tasks[4]["resources"] = []map[string]string{
		{"key": strings.Repeat("a", 513), "mode": "shared"},
		{"key": strings.Repeat("界", 171), "mode": "shared"},
		{"key": "output", "mode": "shared"},
		{"key": "output", "mode": "exclusive"},
	}
	receipt, failed := tool(t, s, "task_plan", map[string]any{"tasks": tasks})
	for _, want := range []string{
		"Nothing was written", "after dependency cycle #1 -> #2 -> #1",
		"written=false", "task 3: done_when[1]", "actual=4097 limit=4096 unit=runes", "task 3: done_when[2]", "actual=4098 limit=4096 unit=runes", "criterion 2 is 4098 characters long",
		"task 4: after cannot reference itself (#4)", `invalid task slot "#8"`, `no task "todo_missing"`,
		"task 4: a task needs done_when",
		"task 5.title", `task 5: unexpected property "readonly"`, `itself ("#5")`, `invalid task slot "#7"`,
		"task 5.resources[1].key: should be at most 512 characters",
		"task 5: resources[2].key: should be at most 512 UTF-8 bytes",
		"task 5: resources[4]: a resource key may be declared only once",
	} {
		if !failed || !strings.Contains(receipt, want) {
			t.Errorf("missing %q in error=%t response %s", want, failed, receipt)
		}
	}
	for _, field := range []string{"resources[1]", "resources[2]"} {
		if count := strings.Count(receipt, field); count != 1 {
			t.Errorf("expected one message for %s, got %d in %s", field, count, receipt)
		}
	}
	plans, err := s.conversationPlans(t.Context(), "conv1")
	if err != nil || len(plans) != 0 || todoCount(s) != 0 {
		t.Fatalf("rejected call wrote plans or to-dos: %d, %d, %v", len(plans), todoCount(s), err)
	}
}

// A title or criterion longer than a display shows is kept whole: the bound is against oversized input only.
func TestTaskPlanKeepsALongTitleAndCriterion(t *testing.T) {
	s, _, _ := briefService(t, "inspect the queue")
	task := briefTask(map[string]any{"title": strings.Repeat("t", 41), "done_when": []string{strings.Repeat("界", 301)}})["tasks"].([]map[string]any)[0]
	if got, failed := tool(t, s, "task_plan", map[string]any{"tasks": []map[string]any{task}}); failed {
		t.Fatal(got)
	}
	p := dispatchedFeedPlan(t, s, "conv1")
	if want := task["done_when"].([]string); p.Tasks[0].Title != task["title"] || !slices.Equal(p.Tasks[0].DoneWhen, want) {
		t.Fatalf("saved title or criterion was changed: %q %q", p.Tasks[0].Title, p.Tasks[0].DoneWhen)
	}
}

func TestTaskPlanPersistsDependenciesBetweenBatchSlots(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		root := requestTestSetup(t, env)
		prereq := requestTestPiece(t, env.s, root, "Existing")
		tasks := []map[string]any{batchTask("Summary"), batchTask("Build")}
		tasks[0]["part_of"], tasks[0]["after"] = root.ID, []string{"#2", prereq.ID}
		tasks[1]["part_of"] = prereq.ID
		pieceRefused(t, env.s, "conv1", "task_plan", map[string]any{"tasks": tasks}, "must agree")
		tasks[1]["part_of"] = root.ID
		pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": tasks})
		p := dispatchedFeedPlan(t, env.s, "conv1")
		requestTestIdle(t, env.s)
		reloadTodos(t, env.s)
		summary := todoNow(env.s, p.Tasks[0].TodoID)
		if want := []string{p.Tasks[1].TodoID, prereq.ID}; summary.PartOf != root.ID || !slices.Equal(summary.After, want) {
			t.Fatalf("reloaded dependent: %+v; want after %v", summary, want)
		}
	})
}

func TestTaskPlanTopLevelParentAndDependencyView(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		s := env.s
		other := requestTestSetup(t, env)
		before := requestTestPiece(t, s, other, "Prepare artifacts")
		single := batchTask("Inspect documentation")
		count := todoCount(s)
		out := pieceTool(t, s, "conv1", "task_plan", map[string]any{"part_of": "Unneeded parent", "tasks": []map[string]any{single}})
		requestTestIdle(t, s)
		if got := mustTodo(t, s, "Inspect documentation"); got.PartOf != "" || todoCount(s) != count+1 || !strings.Contains(out, "Standalone task") {
			t.Fatalf("single task grouped: %q, %+v", out, got)
		}

		count = todoCount(s)
		invalid := batchTask("Invalid follow-up")
		invalid["after"] = []string{"#1"}
		pieceRefused(t, s, "conv1", "task_plan", map[string]any{"part_of": "Rejected release", "tasks": []map[string]any{invalid, batchTask("Verify")}}, "cannot reference itself")
		if todoCount(s) != count {
			t.Fatal("rejected batch created a parent or subtask")
		}

		tasks := []map[string]any{batchTask("Stage release"), batchTask("Verify rollout"), batchTask("Check metrics"), batchTask("Document result")}
		tasks[0]["after"] = []string{before.ID}
		tasks[1]["after"], tasks[2]["after"], tasks[3]["after"] = []string{"#1"}, []string{"#1"}, []string{"#2", "#3"}
		count = todoCount(s)
		out = pieceTool(t, s, "conv1", "task_plan", map[string]any{"part_of": "Example release", "tasks": tasks})
		requestTestIdle(t, s)
		parent := mustTodo(t, s, "Example release")
		stage := mustTodo(t, s, "Stage release")
		if stage.PartOf != parent.ID || parent.Origin != "conv1" || todoCount(s) != count+5 || !strings.Contains(out, parent.ID) {
			t.Fatalf("grouped plan: %q, parent=%s, stage=%s", out, parent.ID, stage.PartOf)
		}
		view, err := s.todoViewsOf(t.Context(), nil, s.todoViewNow())
		if err != nil {
			t.Fatal(err)
		}
		for i, f := range view.facts {
			v := view.views[i]
			switch f.ID {
			case parent.ID:
				if v.Steps == nil || v.Steps.Queued != 4 || v.Steps.Done != 0 || v.NextActor != "system" {
					t.Fatalf("parent view: %+v", v)
				}
			case stage.ID:
				if v.Reason != "queued" || v.NextActor != "system" || len(v.WaitingOn) != 1 ||
					v.WaitingOn[0].ID != before.ID || v.WaitingOn[0].Parent != other.Title || len(v.Unblocks) != 2 {
					t.Fatalf("stage view: %+v", v)
				}
			case before.ID:
				if len(v.Unblocks) != 1 || v.Unblocks[0].ID != stage.ID || v.Unblocks[0].Parent != parent.Title {
					t.Fatalf("prerequisite view: %+v", v)
				}
			}
		}
		board := s.mainBoardRows(t.Context())
		i := slices.IndexFunc(board, func(row turnctx.BoardRow) bool { return row.ID == parent.ID })
		if i < 0 || board[i].Actor != "system" || len(board[i].WaitingOn) != 1 || board[i].WaitingOn[0].ID != before.ID {
			t.Fatalf("board rows: %+v", board)
		}
		out = pieceTool(t, s, "conv1", "todo_list", map[string]any{"query": "Stage release"})
		if !strings.Contains(out, "next=system waiting") || !strings.Contains(out, "waiting_on: "+other.Title) || !strings.Contains(out, "unblocks:") {
			t.Fatalf("filtered task list: %q", out)
		}
		out = pieceTool(t, s, "conv1", "todo_get", map[string]any{"id": stage.ID})
		if !strings.Contains(out, "waiting_on: "+other.Title) || !strings.Contains(out, "unblocks:") {
			t.Fatalf("task detail: %q", out)
		}
		edited := pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": stage.ID, "part_of": other.ID})
		if got := todoNow(s, stage.ID); !slices.Equal(got.After, []string{before.ID}) {
			t.Fatalf("regrouping lost after: %q %+v", edited, got.After)
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": stage.ID, "after": []string{}})
		requestTestIdle(t, s)
		if got := todoNow(s, stage.ID); len(got.Agents) != 1 {
			t.Fatalf("stale plan after blocked dispatch: %+v", got)
		}

		waits := batchTask("Publish the notes")
		waits["after"] = []string{before.ID, parent.ID}
		pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{waits}})
		requestTestIdle(t, s)
		if _, err := s.editTodo(t.Context(), before.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
			t.Fatal(err)
		}
		requestTestIdle(t, s)
		if partial := s.openTodoViews(t.Context(), []Todo{todoNow(s, before.ID)}); len(partial[before.ID].Unblocks) != 0 {
			t.Fatalf("completed prerequisite still listed as blocking: %+v", partial[before.ID])
		}

		count = todoCount(s)
		pieceTool(t, s, "conv1", "task_plan", map[string]any{"part_of": parent.Title, "tasks": []map[string]any{batchTask("Audit the result")}})
		requestTestIdle(t, s)
		if got := mustTodo(t, s, "Audit the result"); got.PartOf != parent.ID || todoCount(s) != count+1 {
			t.Fatalf("did not reuse parent: %+v", got)
		}
	})
}

func TestTaskPlanGroupsSequentialBatchesWithoutReplacingTheFirstTask(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, st *managerstore.Store) {
		requestTestSetup(t, env)
		const parentTitle = "Example release"
		start := func(title string) Todo {
			t.Helper()
			pieceTool(t, env.s, "conv1", "task_plan", map[string]any{
				"part_of": parentTitle,
				"tasks":   []map[string]any{batchTask(title)},
			})
			requestTestIdle(t, env.s)
			return mustTodo(t, env.s, title)
		}
		count := todoCount(env.s)
		first := start("Prepare the package")
		if first.PartOf != "" || todoCount(env.s) != count+1 || len(first.Agents) != 1 {
			t.Fatalf("first task must dispatch as one standalone task: %+v", first)
		}
		plan, err := env.s.loadPlan(t.Context(), first.PlanID)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(env.s.planWithSpace(t.Context(), plan))
		if err != nil || strings.Contains(string(wire), "deferred_parent_title") {
			t.Fatalf("deferred parent title escaped into the client plan: %v", err)
		}

		if st != nil {
			acceptTodo(t, env.s, first.ID)
			first = todoNow(env.s, first.ID)
			if first.DoneAt == nil || first.Supervision == nil || first.Supervision.LastReview() == nil {
				t.Fatalf("fixture did not accept the first task: %+v", first)
			}
			env.s = newServiceOn(t, env.f, st)
		}
		second := start("Verify the rollout")
		kept := todoNow(env.s, first.ID)
		if second.PartOf == "" || kept.PartOf != second.PartOf || todoCount(env.s) != count+3 {
			t.Fatalf("expected two subtasks and one parent, got parent IDs %q and %q, added %d tasks", kept.PartOf, second.PartOf, todoCount(env.s)-count)
		}
		if parent := todoNow(env.s, second.PartOf); parent.Title != parentTitle || parent.Origin != "conv1" || kept.PlanID != first.PlanID {
			t.Fatalf("incorrect parent or original plan: %+v, plan %q", parent, kept.PlanID)
		}
		if !reflect.DeepEqual(kept.Agents, first.Agents) || !reflect.DeepEqual(kept.DoneAt, first.DoneAt) ||
			kept.DoneBy != first.DoneBy || !reflect.DeepEqual(kept.ReopenedAt, first.ReopenedAt) ||
			!reflect.DeepEqual(kept.Supervision.LastReview(), first.Supervision.LastReview()) {
			t.Fatalf("grouping changed the first task's Agent or acceptance: %+v", kept)
		}
	})
}

func TestTaskPlanDeferredParentTitleStaysWithinItsConversation(t *testing.T) {
	env := newTodoEnv(t, nil)
	requestTestSetup(t, env)
	s := env.s
	start := func(self, title, parent string) Todo {
		t.Helper()
		pieceTool(t, s, self, "task_plan", map[string]any{
			"part_of": parent,
			"tasks":   []map[string]any{batchTask(title)},
		})
		requestTestIdle(t, s)
		return mustTodo(t, s, title)
	}
	const title = "Example release"
	first := start("conv1", "Prepare artifacts", title)
	other := start("conv2", "Write release notes", title)
	separate := start("conv1", title, "")
	if first.PartOf != "" || other.PartOf != "" || separate.PartOf != "" {
		t.Fatal("a first batch in a separate conversation or an explicit standalone task was grouped")
	}
	second := start("conv1", "Verify the artifacts", title)
	if second.PartOf == "" || todoNow(s, first.ID).PartOf != second.PartOf || todoNow(s, other.ID).PartOf != "" ||
		todoNow(s, separate.ID).PartOf != "" {
		t.Fatalf("group %q crossed conversation or standalone boundaries", second.PartOf)
	}
}

func TestTaskPlanFirstTopicAdmission(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, st *managerstore.Store) {
		s := env.s
		requestTestSetup(t, env)
		count := todoCount(s)
		args := func(title string) map[string]any {
			task := batchTask(title)
			task["agent"] = "new: parallel"
			return map[string]any{"part_of": "Release", "group": "Packaging", "tasks": []map[string]any{task}}
		}
		pieceRefused(t, s, "conv2", "task_plan", args("Foreign"), "Main")
		invalid := args("Build")
		bad := batchTask("Check")
		bad["after"] = []string{"#2"}
		invalid["tasks"] = append(invalid["tasks"].([]map[string]any), bad)
		pieceRefused(t, s, "conv1", "task_plan", invalid, "cannot reference itself")
		plans, err := s.conversationPlans(t.Context(), "conv1")
		if err != nil || len(plans) != 0 || todoCount(s) != count || len(taskStartMachines(env.f)) != 0 {
			t.Fatalf("rejected plan left work behind: %v, %v", plans, err)
		}

		start := func(title string) func() {
			return func() {
				if _, err := runJSON(t, s, "conv1", "task_plan", args(title)); err != nil {
					t.Errorf("%s: %v", title, err)
				}
			}
		}
		together(start("Build"), start("Publish notes"))
		requestTestIdle(t, s)
		if st != nil {
			reloadTodos(t, s)
		}
		root, topic := mustTodo(t, s, "Release"), mustTodo(t, s, "Packaging")
		if todoCount(s) != count+4 || root.PartOf != "" || topic.PartOf != root.ID || !pureTaskContainer(root) || !pureTaskContainer(topic) {
			t.Fatalf("expected one root and one topic: %+v, %+v", root, topic)
		}
		for _, title := range []string{"Build", "Publish notes"} {
			if child := mustTodo(t, s, title); child.PartOf != topic.ID || len(child.Agents) != 1 {
				t.Fatalf("task did not dispatch under the shared topic: %+v", child)
			}
		}
	})
}

func TestTaskPlanTopicKeepsDeferredSiblingAndBatchDependencies(t *testing.T) {
	store := todoTestDB(t)
	env := newTodoEnv(t, store)
	requestTestSetup(t, env)
	s := env.s
	pieceTool(t, s, "conv1", "task_plan", map[string]any{"part_of": "Release", "tasks": []any{batchTask("Write notes")}})
	requestTestIdle(t, s)
	first := mustTodo(t, s, "Write notes")
	check := batchTask("Check archives")
	check["after"] = []string{"#2"}
	out := pieceTool(t, s, "conv1", "task_plan", map[string]any{
		"part_of": "Release", "group": "Packaging", "tasks": []any{check, batchTask("Build archives")},
	})
	requestTestIdle(t, s)
	reloadTodos(t, s)
	root, topic := mustTodo(t, s, "Release"), mustTodo(t, s, "Packaging")
	build, verify := mustTodo(t, s, "Build archives"), mustTodo(t, s, "Check archives")
	if topic.PartOf != root.ID || todoNow(s, first.ID).PartOf != root.ID || !strings.Contains(out, topic.ID) ||
		build.PartOf != topic.ID || verify.PartOf != topic.ID || !slices.Equal(verify.After, []string{build.ID}) || len(verify.Agents) != 0 {
		t.Fatalf("incorrect tree, receipt or start order: %s", out)
	}
}

func TestTaskPlanMixedTopicValidatesMovesBeforeAdmittingSiblings(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, st *managerstore.Store) {
		requestTestSetup(t, env)
		s, ctx := env.s, t.Context()
		root, err := s.createTodo(ctx, "Check package", "", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
		before := todoCount(s)
		check := batchTask(root.Title)
		check["todo_id"], check["after"] = root.ID, []string{"#1"}
		args := map[string]any{"part_of": "Release", "group": "Packaging", "tasks": []any{batchTask("Build package"), check}}
		if _, err := runJSON(t, s, "conv1", "task_plan", args); err == nil || !strings.Contains(err.Error(), "written=false") || !strings.Contains(err.Error(), errRequestGateRoot.Error()) {
			t.Fatalf("root move should reject the whole plan: %v", err)
		}
		if st != nil {
			reloadTodos(t, s)
		}
		plans, err := s.conversationPlans(ctx, "conv1")
		current := todoNow(s, root.ID)
		if err != nil || len(plans) != 0 || todoCount(s) != before || len(taskStartMachines(env.f)) != 0 || current.PartOf != "" || len(current.After) != 0 || !current.RequireAcceptedAfter {
			t.Fatalf("partial admission: plans=%d, count=%d, root=%+v, err=%v", len(plans), todoCount(s), current, err)
		}
		env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":false}`)
		pieceTool(t, s, "conv1", "task_plan", args)
		requestTestIdle(t, s)
		if st != nil {
			reloadTodos(t, s)
		}
		build, topic := mustTodo(t, s, "Build package"), mustTodo(t, s, "Packaging")
		moved := todoNow(s, root.ID)
		if moved.PartOf != topic.ID || build.PartOf != topic.ID || !slices.Equal(moved.After, []string{build.ID}) || len(moved.Agents) != 0 {
			t.Fatalf("mixed topic lost the reused task or its dependency: %+v", moved)
		}
	})
}

func TestTaskPlanMovesOnlyIntoExistingTopicSurviveReload(t *testing.T) {
	store := todoTestDB(t)
	env := newTodoEnv(t, store)
	requestTestSetup(t, env)
	s := env.s
	args := map[string]any{"part_of": "Release", "group": "Packaging", "tasks": []any{batchTask("Build package")}}
	pieceTool(t, s, "conv1", "task_plan", args)
	requestTestIdle(t, s)
	group, build := mustTodo(t, s, "Packaging"), mustTodo(t, s, "Build package")
	check, err := s.createTodo(t.Context(), "Check package", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	reuse := batchTask(check.Title)
	reuse["todo_id"], reuse["after"] = check.ID, []string{build.ID}
	args["tasks"] = []any{reuse}
	pieceTool(t, s, "conv1", "task_plan", args)
	requestTestIdle(t, s)
	reloadTodos(t, s)
	if got := todoNow(s, check.ID); got.PartOf != group.ID || !slices.Equal(got.After, []string{build.ID}) {
		t.Fatalf("lost move after reload: parent=%q, after=%v", got.PartOf, got.After)
	}
}

func TestTaskPlanCannotReplaceAndReuseTheSameTask(t *testing.T) {
	env := newTodoEnv(t, todoTestDB(t))
	requestTestSetup(t, env)
	s, ctx := env.s, t.Context()
	original, err := s.createTodo(ctx, "Existing task", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	replace, reuse := batchTask("Replacement"), batchTask(original.Title)
	replace["supersedes"], reuse["todo_id"] = original.ID, original.ID
	before := todoCount(s)
	for _, batch := range [][]any{{replace, reuse}, {reuse, replace}} {
		_, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"part_of": "Release", "group": "Packaging", "tasks": batch})
		requestTestIdle(t, s)
		if err == nil || !strings.Contains(err.Error(), "written=false") || !strings.Contains(err.Error(), "supersedes") {
			t.Fatalf("conflicting batch admitted: %v, starts=%d", err, len(taskStartMachines(env.f)))
		}
	}
	reloadTodos(t, s)
	plans, err := s.conversationPlans(ctx, "conv1")
	if err != nil || len(plans) != 0 || todoCount(s) != before || len(taskStartMachines(env.f)) != 0 || todoNow(s, original.ID).DoneAt != nil {
		t.Fatalf("conflicting plan left work: %v, %v", plans, err)
	}
}

func TestTaskPlanClaimRespectsLaterOwnerClose(t *testing.T) {
	env := newTodoEnv(t, todoTestDB(t))
	requestTestSetup(t, env)
	s, ctx := env.s, t.Context()
	original, err := s.createTodo(ctx, "Existing task", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	task := PlanTask{ReuseTodo: original.ID}
	if err := s.claimTodoForTask(ctx, "conv1", &task); err != nil {
		t.Fatal(err)
	}
	env.must(http.MethodPatch, "/api/v1/todos/"+original.ID, `{"done":true}`)
	_, err = s.takeTodoForTask(ctx, "plan_replacement", "conv1", &task)
	reloadTodos(t, s)
	if err == nil || todoNow(s, original.ID).DoneAt == nil || s.taskStartOnWay(original.ID) {
		t.Fatalf("earlier claim overrode the owner or stayed reserved: %v", err)
	}
}
