package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReportedPRLinks(t *testing.T) {
	for _, url := range []string{
		"https://github.com/o/r/pull/9",
		"https://gitlab.example.com/group/repo/merge_requests/42",
		"https://example.com/group/subgroup/repo/-/merge_requests/17",
		"https://example.com:8443/group/repo/-/merge_requests/8",
	} {
		if !reportedPR(url) {
			t.Errorf("%s refused", url)
		}
	}
	for _, pr := range []string{"MR !42", "Opened https://github.com/o/r/pull/9", "https://example.com/group/repo/-/merge_requests/not-a-number",
		"https://github.com/o/r/pull/9 https://github.com/o/r/pull/10"} {
		if reportedPR(pr) {
			t.Errorf("%q taken as one PR", pr)
		}
	}
}

// A running task's stage moves with its Agent's reports, not with the words of its list row or its transcript.
func TestTaskStageMidTaskReport(t *testing.T) {
	s, f := newTaskService(t)
	todo := dispatchLegacyReadonlyTask(t, s, PlanTask{Title: "Inspect login", Prompt: "Identify the cause of the crash", DoneWhen: []string{"The cause is documented"}})
	ctx := context.Background()
	if got := todoNow(s, todo.ID); got.StageKind != "general" {
		t.Fatalf("read-only task kind = %s", got.StageKind)
	}
	agentTurn(s, f, proto.StatusWorking, "", 0)
	url := "https://gitlab.example.com/group/repo/-/merge_requests/42"
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{{SessionID: "s1", Status: proto.StatusWorking, LastText: "Opened " + url}}})
	s.SessionItems(ctx, SessionItems{MachineID: "box", SessionID: "s1", Items: []proto.Item{{Role: "assistant", Kind: proto.KindText, Text: "MR " + url + " merged"}}})
	if got := todoNow(s, todo.ID); got.Stage == "review" || got.Stage == "merge" || got.PRURL != "" {
		t.Fatalf("words moved the stage: %+v", got)
	}
	report := func(args string) {
		t.Helper()
		if _, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(args), time.Now()); err != nil && !errors.Is(err, errNoSupervisor) {
			t.Fatal(err)
		}
	}
	report(`{"kind":"progress","text":"Opened the MR","pr":"` + url + `"}`)
	if got := todoNow(s, todo.ID); got.Stage != "review" || got.PRURL != url || got.StageKind != "code" || got.DoneAt != nil {
		t.Fatalf("mid-task review = %+v", got)
	}
	report(`{"kind":"progress","text":"MR merged","delivery":"merged"}`)
	if got := todoNow(s, todo.ID); got.Stage != "merge" || got.PRURL != url {
		t.Fatalf("mid-task merge = %+v", got)
	}
}

func TestTaskStageDeliveryPriority(t *testing.T) {
	url := "https://example.com/g/r/merge_requests/3"
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	ctx := context.Background()
	// A later report can omit the known link without reducing a deployed result to merge.
	s.setTaskStage(ctx, todo.ID, "merge", url)
	s.advanceReported(ctx, todoNow(s, todo.ID), reportedWork{Delivery: deliveryLive})
	if got := todoNow(s, todo.ID); got.Stage != "deploy" || got.PRURL != url {
		t.Fatalf("link-free deployed report = %s %s", got.Stage, got.PRURL)
	}
	s.taskStageSessions(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{{SessionID: "s1", LastText: "交付：已合未上线"}}})
	if got := todoNow(s, todo.ID); got.Stage != "deploy" {
		t.Fatalf("a list row moved deployed progress back: %s", got.Stage)
	}
	s.setTaskStage(ctx, todo.ID, "verify", url)
	s.setTaskDelivery(ctx, todo.ID, TodoDelivery{State: deliveryPR})
	if got := todoNow(s, todo.ID); got.Stage != "verify" {
		t.Fatalf("delivery moved verified progress back: %s", got.Stage)
	}
	s.setTaskStageKind(ctx, todo.ID, "verify", "", "", true)
	s.setTaskDelivery(ctx, todo.ID, TodoDelivery{State: deliveryMerged})
	if got := todoNow(s, todo.ID); got.Stage != "verify" {
		t.Fatalf("explicit acceptance lost: %s", got.Stage)
	}
	s.setTaskStageKind(ctx, todo.ID, "unverified", "", "", false)
	if got := s.todoStages(ctx)[todo.ID]; got.Stage != "merge" || got.Verified {
		t.Fatalf("explicit review did not remove verification: %+v", got)
	}
}

func TestTaskStagePlanFollowsAgent(t *testing.T) {
	for _, remaining := range []bool{false, true} {
		t.Run(map[bool]string{false: "only agent", true: "another pending plan"}[remaining], func(t *testing.T) {
			s, f := newTaskService(t)
			old := startedTask(t, s, f)
			ctx := context.Background()
			next, err := s.createTodo(ctx, "Next task", "", "conv1", "")
			if err != nil {
				t.Fatal(err)
			}
			s.setTaskStage(ctx, old.ID, "develop", "")
			s.setTaskStage(ctx, next.ID, "develop", "")
			if remaining {
				if err := s.linkTodoAgent(ctx, old.ID, "box", "s2", "", "", ""); err != nil {
					t.Fatal(err)
				}
			}
			ix := proto.Interaction{ID: "moving_plan", MachineID: "box", SessionID: "s1", Kind: proto.IxPlan}
			s.fleet.mu.Lock()
			s.fleet.interactions = map[string]*pending{ix.ID: {ix: ix}}
			if remaining {
				s.fleet.interactions["remaining_plan"] = &pending{ix: proto.Interaction{ID: "remaining_plan", MachineID: "box", SessionID: "s2", Kind: proto.IxPlan}}
			}
			s.fleet.mu.Unlock()
			s.taskPlanApproval()
			if got := todoNow(s, old.ID).Stage; got != "plan" {
				t.Fatalf("original stage = %s", got)
			}
			if err := s.linkTodoAgent(ctx, next.ID, "box", "s1", "", "", ""); err != nil {
				t.Fatal(err)
			}
			wantOld := "develop"
			if remaining {
				wantOld = "plan"
			}
			if got := todoNow(s, old.ID).Stage; got != wantOld {
				t.Fatalf("old task stage after relink = %s, want %s", got, wantOld)
			}
			if got := todoNow(s, next.ID).Stage; got != "plan" {
				t.Fatalf("new task stage after relink = %s", got)
			}
			s.finishInteraction(ix.ID)
			if got := todoNow(s, next.ID).Stage; got != "develop" {
				t.Fatalf("new task stage after approval = %s", got)
			}
			if got := todoNow(s, old.ID).Stage; got != wantOld {
				t.Fatalf("old task stage after approval = %s, want %s", got, wantOld)
			}
		})
	}
}

func TestTaskStagePendingPlan(t *testing.T) {
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	ctx := context.Background()
	agentTurn(s, f, proto.StatusWorking, "", 0)
	// A permission or question is not evidence of a plan waiting for approval.
	ix := proto.Interaction{ID: "plan_stage", MachineID: "box", SessionID: "s1", Kind: proto.IxPermission}
	s.fleet.mu.Lock()
	s.fleet.interactions = map[string]*pending{ix.ID: {ix: ix}}
	s.fleet.mu.Unlock()
	s.taskPlanApproval()
	if todoNow(s, todo.ID).Stage != "develop" {
		t.Fatal("permission guessed as plan")
	}
	ix.Kind = proto.IxPlan
	s.fleet.mu.Lock()
	s.fleet.interactions[ix.ID].ix = ix
	s.fleet.mu.Unlock()
	s.InteractionRaised(ctx, InteractionRaised{Interaction: ix})
	if got := todoNow(s, todo.ID); got.Stage != "plan" {
		t.Fatalf("pending plan stage = %s", got.Stage)
	}
	if stored := s.todoStages(ctx)[todo.ID].Stage; stored != "develop" {
		t.Fatalf("pending plan rolled back the stored stage: %s", stored)
	}
	// Starting another turn is not proof that the plan was approved.
	s.taskWorking(ctx, "box", "s1")
	if todoNow(s, todo.ID).Stage != "plan" {
		t.Fatal("working status cleared pending plan")
	}
	s.finishInteraction(ix.ID)
	if todoNow(s, todo.ID).Stage != "develop" {
		t.Fatal("resolved plan still current")
	}
}

func TestTaskStageReviewVerdict(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome string
		want    string
	}{
		{"accepted without deployment verification", "done", "merge"},
		{"cannot", "cannot", "merge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newTaskService(t)
			setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
			todo := startedTask(t, s, f)
			ctx := context.Background()
			s.setTaskDelivery(ctx, todo.ID, TodoDelivery{State: deliveryMerged})
			_, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
				v.Supervisor = "conv1"
				v.DoneWhen = []string{"The change is merged"}
				v.State = reviewPending
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			workerReportedDone(t, s, todo.ID)
			args := acceptEveryCriterion(todoNow(s, todo.ID))
			if tc.outcome == "cannot" {
				args = map[string]any{"todo_id": todo.ID, "close": map[string]any{"outcome": "cannot", "why": "Review complete"}}
			}
			raw, _ := json.Marshal(args)
			if _, err := s.toolTaskReview(ctx, "conv1", raw); err != nil {
				t.Fatal(err)
			}
			if got := s.todoStages(ctx)[todo.ID]; got.Stage != tc.want || got.Verified {
				t.Fatalf("stage = %+v, want %s without verification", got, tc.want)
			}
		})
	}
}

func TestTaskStageMetadataRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	s, _ := newTaskServiceOn(t, st)
	todo, err := s.createTodo(ctx, "Research report", "Inspect the results", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.setTaskStageKind(ctx, todo.ID, "develop", "", "general", false)
	var stored map[string]todoStage
	if _, err := st.Setting(ctx, reportStagesKey, &stored); err != nil {
		t.Fatal(err)
	}
	if stored[todo.ID].Kind != "general" {
		t.Fatalf("stored kind = %+v", stored)
	}
	wire, err := json.Marshal(formatTodo(todoNow(s, todo.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"stage_kind":"general"`) {
		t.Fatalf("wire = %s", wire)
	}
	// Loading by a new service preserves the setting without a schema migration.
	s2, _ := newTaskServiceOn(t, st)
	if got := s2.todoStages(ctx)[todo.ID].Kind; got != "general" {
		t.Fatalf("reloaded kind = %s", got)
	}
	b := (&briefFacts{Progress: []briefProgress{{ID: todo.ID, Stage: "develop", StageKind: "general"}}}).body(s, "progress")
	if b.Progress[0].StageKind != "general" {
		t.Fatal("briefing omitted kind")
	}
}
