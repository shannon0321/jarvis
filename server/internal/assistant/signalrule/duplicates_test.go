package signalrule

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDuplicateHints(t *testing.T) {
	t.Parallel()
	task := PlannedTask{Title: "iOS 侧边栏显示扩展页面", Prompt: "做 #2813", Machine: "mac", Cwd: "/code/app"}
	todos := []OpenTodo{
		{ID: "t1", Title: "iPad 侧边栏", Notes: "见 issues/2813", Dirs: []AgentDir{{Machine: "box", Cwd: "/x"}}},
		{ID: "t2", Title: "iOS 侧边栏显示扩展的页面", Dirs: []AgentDir{{Machine: "box", Cwd: "/y"}}},
		{ID: "t3", Title: "修登录崩溃", Dirs: []AgentDir{{Machine: "mac", Cwd: "/code/app/ios"}}},
	}
	sessions := []proto.Session{
		{MachineID: "mac", SessionID: "abcdef123456", Cwd: "/code/app", Title: "侧边栏扩展页面", State: proto.StateWorking},
		{MachineID: "mac", SessionID: "zzz", Cwd: "/code/app", Title: "无关的事", State: proto.StateWorking},
		{MachineID: "mac", SessionID: "yyy", Cwd: "/code/app", Title: "侧边栏扩展页面", State: proto.StateIdle},
	}
	got := DuplicateHints(task, todos, sessions)
	want := []prompts.PlanDuplicateHint{
		{Todo: "t1", Title: "iPad 侧边栏", Shared: "#2813"},
		{Todo: "t2", Title: "iOS 侧边栏显示扩展的页面"},
		{Machine: "mac", Session: "abcdef123456", Title: "侧边栏扩展页面"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("hints:\n%+v\nwant\n%+v", got, want)
	}
	if pr := DuplicateHints(PlannedTask{Title: "Coordinate release", Prompt: "Follow up on #1234"},
		[]OpenTodo{{ID: "existing", Title: "Repair upload parser", PRURL: "https://github.com/example/project/pull/1234"}}, nil); len(pr) != 1 ||
		pr[0].Todo != "existing" || pr[0].Shared != "#1234" {
		t.Fatalf("a to-do's PR number was not matched: %+v", pr)
	}
}

func TestLinkedTodosExcludeEveryNamedToDoAndBatchSlots(t *testing.T) {
	t.Parallel()
	own := LinkedTodos([]PlanLinks{
		{Reuse: "todo_reuse", PartOf: "todo_request", After: []string{"todo_before", "#2"}, Related: []string{"todo_peer"}},
		{Reserved: "todo_slot2"},
	})
	for _, id := range []string{"todo_reuse", "todo_request", "todo_before", "todo_peer", "todo_slot2"} {
		if !own[id] {
			t.Errorf("%s is linked but not excluded: %v", id, own)
		}
	}
	if own["#2"] || own[""] || len(own) != 5 {
		t.Fatalf("unexpected exclusions: %v", own)
	}
}

func TestDuplicateHintsLeaveOutALinkedToDoAndItsAgents(t *testing.T) {
	t.Parallel()
	task := PlannedTask{Title: "Repair upload parser", Prompt: "Follow up on #1234", Machine: "box", Cwd: "/code/app"}
	prior := OpenTodo{ID: "todo_prior", Title: "Repair upload parser", Notes: "#1234", Dirs: []AgentDir{{Machine: "box", Session: "s-prior", Cwd: "/code/app"}}}
	running := []proto.Session{
		{MachineID: "box", SessionID: "s-prior", Cwd: "/code/app", Title: "Repair upload parser", LastText: "#1234", State: proto.StateWorking},
		{MachineID: "box", SessionID: "s-other", Cwd: "/code/app", Title: "Repair upload parser", State: proto.StateWorking},
	}
	hinted := func(hints []prompts.PlanDuplicateHint, todo, session string) bool {
		return slices.ContainsFunc(hints, func(h prompts.PlanDuplicateHint) bool {
			return todo != "" && h.Todo == todo || session != "" && h.Session == session
		})
	}
	if got := DuplicateHints(task, []OpenTodo{prior}, running); !hinted(got, "todo_prior", "") || !hinted(got, "", "s-prior") {
		t.Fatalf("an unlinked to-do and its Agent must be hinted:\n%+v", got)
	}
	prior.Linked = true
	got := DuplicateHints(task, []OpenTodo{prior}, running)
	if hinted(got, "todo_prior", "s-prior") || !hinted(got, "", "s-other") {
		t.Fatalf("a linked to-do or its Agent was hinted, or another Agent was lost:\n%+v", got)
	}
}
