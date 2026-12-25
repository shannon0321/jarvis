package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// planTaskArgs is a one-task plan on box with its criteria.
func planTaskArgs(title string, doneWhen ...string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": title, "prompt": title, "machine": "box", "cwd": "/code/app",
		"done_when": doneWhen,
	}}})
	return raw
}

// startPlanTask plans args in conv1 and waits for its agent link.
func startPlanTask(t *testing.T, s *Service, args json.RawMessage) Todo {
	t.Helper()
	ctx := context.Background()
	if _, err := s.toolTaskPlan(ctx, "conv1", args); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	return onlyTodo(s)
}

// A task starts general whatever its words ask for, read-only or not; a change its Agent reports makes it code, and it
// stays code when its kind is worked out again.
func TestTaskStageKindFollowsReportedChange(t *testing.T) {
	ctx := context.Background()
	s, _ := newTaskService(t)
	todo := startPlanTask(t, s, planTaskArgs("Fix the login crash", "PR merged with a regression test"))
	if got := todoNow(s, todo.ID).StageKind; got != "general" {
		t.Fatalf("a code-sounding task's kind = %s", got)
	}
	s.advanceReported(ctx, todoNow(s, todo.ID), reportedWork{Delivery: deliveryPR})
	if got := todoNow(s, todo.ID).StageKind; got != "code" {
		t.Fatalf("after a reported PR delivery = %s", got)
	}
	s.restage(ctx, todo.ID, nil)
	if got := s.todoStages(ctx)[todo.ID]; got.Kind != "code" || !got.Change {
		t.Fatalf("after restage = %+v", got)
	}

	s2, _ := newTaskService(t)
	ro := dispatchLegacyReadonlyTask(t, s2, PlanTask{Title: "Find out why the login page crashes",
		Prompt: "Inspect the login page crash", DoneWhen: []string{"the cause of the crash is named"}})
	if got := todoNow(s2, ro.ID); got.StageKind != "general" {
		t.Fatalf("read-only kind = %s", got.StageKind)
	}
	s2.advanceReported(ctx, todoNow(s2, ro.ID), reportedWork{Delivery: deliveryPR})
	if got := todoNow(s2, ro.ID).StageKind; got != "code" {
		t.Fatalf("a reported change after a read-only start = %s", got)
	}
}

// Closed with nothing left to deploy, the strip ends with Done; deployed, held, cancelled, failed or general work does not.
func TestTaskStageDone(t *testing.T) {
	done := time.Now()
	pr := "https://github.com/o/r/pull/7"
	for _, tc := range []struct {
		name string
		todo Todo
		want bool
	}{
		{"accepted at develop", Todo{DoneAt: &done, DoneBy: "review", Stage: "develop", StageKind: "code"}, true},
		{"closed by the judge at develop", Todo{DoneAt: &done, DoneBy: "auto", Stage: "develop", StageKind: "code"}, true},
		{"kind from an older hub", Todo{DoneAt: &done, Stage: "develop"}, true},
		{"nothing to ship after a merge", Todo{DoneAt: &done, Stage: "merge", StageKind: "code", PRURL: pr,
			Delivery: &TodoDelivery{State: deliveryNone}}, true},
		{"still open", Todo{Stage: "develop", StageKind: "code"}, false},
		{"general", Todo{DoneAt: &done, Stage: "develop", StageKind: "general"}, false},
		{"no stage", Todo{DoneAt: &done, StageKind: "code"}, false},
		{"cancelled", Todo{DoneAt: &done, DoneBy: "cancelled", Stage: "develop", StageKind: "code"}, false},
		{"cancelled, with its time", Todo{DoneAt: &done, CancelledAt: &done, Stage: "develop", StageKind: "code"}, false},
		{"failed start", Todo{DoneAt: &done, StartError: "offline", Stage: "develop", StageKind: "code"}, false},
		{"deployed", Todo{DoneAt: &done, Stage: "deploy", StageKind: "code", PRURL: pr}, false},
		{"verified", Todo{DoneAt: &done, Stage: "verify", StageKind: "code", PRURL: pr}, false},
		{"held at merge", Todo{DoneAt: &done, Stage: "merge", StageKind: "code", PRURL: pr,
			Delivery: &TodoDelivery{State: deliveryMerged}}, false},
		{"merged, delivery not said", Todo{DoneAt: &done, Stage: "merge", StageKind: "code", PRURL: pr}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stageDone(tc.todo); got != tc.want {
				t.Fatalf("stageDone = %v, want %v", got, tc.want)
			}
		})
	}
}

// The apps get stage_done on a listed to-do, worked out from its state; it is never stored.
func TestTaskStageDoneOnTheWire(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	s, _ := newTaskServiceOn(t, st)
	todo, err := s.createTodo(ctx, "Upgrade the CLI", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.setTaskStageKind(ctx, todo.ID, "develop", "", "code", false)
	wire, _ := json.Marshal(formatTodo(todoNow(s, todo.ID)))
	if strings.Contains(string(wire), "stage_done") {
		t.Fatalf("open to-do wire = %s", wire)
	}
	closeTodo(t, s, todo.ID)
	wire, _ = json.Marshal(formatTodo(todoNow(s, todo.ID)))
	if !strings.Contains(string(wire), `"stage_done":true`) || !strings.Contains(string(wire), `"stage":"develop"`) {
		t.Fatalf("closed to-do wire = %s", wire)
	}
	var stored map[string]json.RawMessage
	if _, err := st.Setting(ctx, reportStagesKey, &stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored[todo.ID]), "done") {
		t.Fatalf("stored stage = %s", stored[todo.ID])
	}
}
