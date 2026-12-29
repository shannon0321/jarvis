package taskleader

import (
	"strings"
	"testing"
)

func TestScopedSupervisorDispatchScope(t *testing.T) {
	for _, tc := range []struct {
		name, parent, group, rootParent string
		task                            ScopeTask
		want, problem                   string
	}{
		{name: "default", want: "todo_root"},
		{name: "open descendant", parent: "todo_piece", want: "todo_piece"},
		{name: "group on root", group: "Topic", want: "todo_root"},
		{name: "reuse and prerequisites", task: ScopeTask{ReuseTodo: "todo_piece", After: []string{"todo_closed", "#1"}}, want: "todo_root"},
		{name: "foreign parent", parent: "todo_other", problem: "part_of"},
		{name: "title", parent: "The request", problem: "part_of"},
		{name: "closed parent", parent: "todo_closed", problem: "closed"},
		{name: "foreign reuse", task: ScopeTask{ReuseTodo: "todo_other"}, problem: "todo_id"},
		{name: "root reuse", task: ScopeTask{ReuseTodo: "todo_root"}, problem: "todo_id"},
		{name: "owner-closed reuse", task: ScopeTask{ReuseTodo: "todo_closed"}, problem: "todo_id"},
		{name: "finished reuse", task: ScopeTask{ReuseTodo: "todo_accepted"}, want: "todo_root"},
		{name: "foreign prerequisite", task: ScopeTask{After: []string{" todo_other "}}, problem: "after"},
		{name: "group below root", group: "Topic", parent: "todo_piece", problem: "group"},
		{name: "group below seated topic", group: "Topic", rootParent: "todo_goal", problem: "group"},
		{name: "supersedes", task: ScopeTask{Supersedes: "todo_piece"}, want: "todo_root"},
		{name: "other tree", task: ScopeTask{Supersedes: "todo_other"}, problem: "supersedes"},
		{name: "supersede root", task: ScopeTask{Supersedes: "todo_root"}, problem: "supersedes"},
		{name: "supersede closed", task: ScopeTask{Supersedes: "todo_closed"}, problem: "supersedes"},
		{name: "related_to", task: ScopeTask{RelatedTo: []string{}}, problem: "related_to"},
		{name: "attachments", task: ScopeTask{Attachments: []int{1}}, problem: "attachments"},
		{name: "empty attachments", task: ScopeTask{Attachments: []int{}}, problem: "attachments"},
		{name: "supervisor", task: ScopeTask{AutoSupervisor: true}, problem: "workers only"},
		{name: "legacy leader", task: ScopeTask{Role: "leader"}, problem: "workers only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, err := ScopeCheck(ScopeInput{
				Root: "todo_root", RootParent: tc.rootParent, PartOf: tc.parent, Group: tc.group,
				Tree:     Subtree{"todo_root": true, "todo_piece": true, "todo_closed": true, "todo_accepted": true},
				Open:     func(id string) bool { return id != "todo_closed" && id != "todo_accepted" },
				Reusable: func(id string) bool { return id != "todo_closed" },
				Tasks:    []ScopeTask{tc.task},
			})
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || parent != "" {
					t.Fatalf("resolved %q, error %v, want %q", parent, err, tc.problem)
				}
			} else if err != nil || parent != tc.want {
				t.Fatalf("resolved %q, error %v, want %q", parent, err, tc.want)
			}
		})
	}
}
