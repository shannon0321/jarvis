package projection

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestTodoActionsAreBoundToTheCurrentActorAndWork(t *testing.T) {
	t.Parallel()
	ask := assistantwire.OwnerAsk{ID: "question", Home: "todo", Kind: "decision", Round: "round"}
	cases := []struct {
		name       string
		view       assistantwire.TodoSummary
		facts      ActionFacts
		reason     string
		reasonCode string
		actions    []string
	}{
		{"irreversible expired question", assistantwire.TodoSummary{Asks: []assistantwire.OwnerAsk{ask}},
			ActionFacts{CanWrite: true, ExpiredQuestion: true, RequiresConfirm: true}, "expired_question", "", []string{"answer_question"}},
		{"read-only question", assistantwire.TodoSummary{Asks: []assistantwire.OwnerAsk{ask}},
			ActionFacts{ExpiredQuestion: true}, "expired_question", "read_only", nil},
		{"unassigned ordinary work", assistantwire.TodoSummary{Reason: "rest"},
			ActionFacts{CanWrite: true, Plain: true, Unassigned: true}, "unassigned", "", []string{"delegate_to_assistant", "assign_agent", "complete_plain_todo"}},
		{"offline managed work", assistantwire.TodoSummary{Reason: "computer_offline"},
			ActionFacts{CanWrite: true, Orphaned: true, Unavailable: "original_machine_offline"}, "orphaned", "original_machine_offline", []string{"delegate_to_assistant"}},
		{"stopped agent can resume", assistantwire.TodoSummary{Reason: "stopped_unfinished"},
			ActionFacts{CanWrite: true, Orphaned: true, Resume: &assistantwire.TodoAction{ID: "resume", Kind: "resume_bound_agent", MachineID: "box", SessionID: "session"}},
			"orphaned", "", []string{"delegate_to_assistant", "resume_bound_agent"}},
		{"parent has open steps", assistantwire.TodoSummary{Reason: "rest", Steps: &assistantwire.TodoStepCount{Done: 1, Total: 2}},
			ActionFacts{CanWrite: true, Plain: true, Unassigned: true}, "", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.facts.Revision = "revision"
			AddActions(&tc.view, tc.facts)
			if tc.reason == "" {
				if tc.view.Attention != nil || len(tc.view.Actions) != 0 {
					t.Fatalf("unexpected actions: %+v", tc.view)
				}
				return
			}
			got := tc.view.Attention
			if got == nil || got.Reason != tc.reason || got.ReasonCode != tc.reasonCode || got.Revision != "revision" {
				t.Fatalf("attention = %+v, expected reason %q, code %q", got, tc.reason, tc.reasonCode)
			}
			var kinds []string
			for _, action := range tc.view.Actions {
				kinds = append(kinds, action.Kind)
			}
			if !slices.Equal(kinds, tc.actions) {
				t.Fatalf("actions = %v, expected %v", kinds, tc.actions)
			}
			if tc.facts.RequiresConfirm && !tc.view.Actions[0].RequiresConfirm {
				t.Fatal("the irreversible question omitted confirmation")
			}
		})
	}
}

func TestTodoActionFixtures(t *testing.T) {
	t.Parallel()
	type input struct {
		View  assistantwire.TodoSummary
		Facts ActionFacts
	}
	for _, tc := range readCases[input](t, "todo-actions/attention.json") {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			view := tc.Input.View
			AddActions(&view, tc.Input.Facts)
			sameJSON(t, "TodoSummary", view, tc.Expected.View)
		})
	}
}
