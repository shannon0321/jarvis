package reuse

import (
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAlikeFindsOpenWorkByARequestNumberOrANearlyEqualTitle(t *testing.T) {
	t.Parallel()
	task := Task{Title: "iOS 侧边栏显示扩展页面", Text: "做 #2813"}
	todos := []OpenTodo{
		{ID: "t1", Title: "iPad 侧边栏", Text: "见 issues/2813"},
		{ID: "t2", Title: "iOS 侧边栏显示扩展的页面", Agents: [][2]string{{"box", "on-t2"}}},
		{ID: "t3", Title: "iOS 修登录崩溃"},
	}
	sessions := []proto.Session{
		{MachineID: "mac", SessionID: "abcdef123456", Title: "iOS 侧边栏显示扩展页面 2", State: proto.StateWorking},
		{MachineID: "box", SessionID: "on-t2", Title: "iOS 侧边栏显示扩展的页面", State: proto.StateWorking}, // told by its to-do
		{MachineID: "mac", SessionID: "zzz", Title: "无关的事", State: proto.StateWorking},
		{MachineID: "mac", SessionID: "yyy", Title: "iOS 侧边栏显示扩展页面", State: proto.StateIdle},
	}
	want := []prompts.PlanDuplicateHint{
		{Todo: "t1", Title: "iPad 侧边栏", Shared: "#2813"},
		{Todo: "t2", Title: "iOS 侧边栏显示扩展的页面"},
		{Machine: "mac", Session: "abcdef123456", Title: "iOS 侧边栏显示扩展页面 2"},
	}
	if got := Alike(task, todos, sessions); !slices.Equal(got, want) {
		t.Errorf("alike:\n%+v\nwant\n%+v", got, want)
	}
	if got := Alike(Task{Title: "Coordinate release", Text: "Follow up on #1234"},
		[]OpenTodo{{ID: "existing", Title: "Repair upload parser", Text: "https://github.com/example/project/pull/1234"}}, nil); len(got) != 1 || got[0].Shared != "#1234" {
		t.Fatalf("a to-do's PR number was not matched: %+v", got)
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

func TestAlikeLeavesOutALinkedToDoAndItsAgents(t *testing.T) {
	t.Parallel()
	task := Task{Title: "Repair upload parser", Text: "Follow up on #1234"}
	prior := OpenTodo{ID: "todo_prior", Title: "Repair upload parser", Text: "#1234", Agents: [][2]string{{"box", "s-prior"}}, Linked: true}
	running := []proto.Session{
		{MachineID: "box", SessionID: "s-prior", Title: "Repair upload parser", LastText: "#1234", State: proto.StateWorking},
		{MachineID: "box", SessionID: "s-other", Title: "Repair upload parser", State: proto.StateWorking},
	}
	if got := Alike(task, []OpenTodo{prior}, running); len(got) != 1 || got[0].Session != "s-other" {
		t.Fatalf("a linked to-do or its Agent was shown, or another Agent was lost:\n%+v", got)
	}
}

func TestSameWork(t *testing.T) {
	if refs := IssueRefs("fix #12 and #2813, see https://github.com/o/r/pull/3001"); strings.Join(refs, ",") != "#2813,#3001" {
		t.Fatalf("refs = %q", refs)
	}
	if TitleSimilarity("fix login crash", "fix login crash on ipad") < 0.7 || TitleSimilarity("fix login crash", "write docs") > 0.4 {
		t.Error("similar titles score high, others low")
	}
}
