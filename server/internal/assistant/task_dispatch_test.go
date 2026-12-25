package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func inspectTestTask(permission string) PlanTask {
	return PlanTask{Title: "Inspect source", Prompt: "Read the source and explain the login flow.", Machine: "box",
		Cwd: "/code/app", Permission: permission}
}

// Avoid a real model server in a synctest bubble: these tests inspect dispatch, not generated tab names.
func dispatchTestService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub()
	f.sessions["box"] = nil
	f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}}
	f.ownModels = true
	return newStorelessService(t, f), f
}

func dispatchedFeedPlan(t *testing.T, s *Service, conversation string) *TaskPlan {
	t.Helper()
	_, plans, err := s.feed(context.Background(), conversation, time.Time{})
	if err != nil || len(plans) != 1 {
		t.Fatalf("feed plans = %v, error = %v", plans, err)
	}
	for _, p := range plans {
		return p
	}
	return nil
}

func TestTaskPlanStartsEveryEngine(t *testing.T) {
	for _, launcher := range []string{"claude", "codex", "agy"} {
		t.Run(launcher, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := dispatchTestService(t)
				f.launcherList = []proto.Launcher{{Name: launcher, Agent: launcher}}
				task := inspectTestTask("")
				task.Launcher = launcher
				if _, err := s.planTasksIn(context.Background(), "chat", task); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				starts := f.started()
				if len(starts) != 1 || starts[0]["launcher"] != launcher || starts[0]["permission_mode"] == proto.ModePlan {
					t.Fatalf("unexpected starts: %v", starts)
				}
				if prompt, _ := starts[0]["prompt"].(string); !strings.Contains(prompt, task.Prompt) {
					t.Fatalf("start omitted the prompt: %q", prompt)
				}
			})
		})
	}
}

func TestStoredReadonlyTaskDoesNotLaunchInPlanMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := dispatchTestService(t)
		var task PlanTask
		if err := json.Unmarshal([]byte(`{"title":"Inspect","prompt":"Read the source only.","machine":"box","cwd":"/code/app","launcher":"claude","readonly":true,"permission":"plan","unenforced":["readonly","effect_commands"]}`), &task); err != nil {
			t.Fatal(err)
		}
		if task.Permission != "" || !slices.Equal(task.Unenforced, []string{"effect_commands"}) {
			t.Fatalf("legacy launch settings survived: %+v", task)
		}
		encoded, err := json.Marshal(task)
		if err != nil || bytes.Contains(encoded, []byte(`"readonly"`)) {
			t.Fatalf("legacy field exposed: %s, %v", encoded, err)
		}
		if _, _, err := s.startTaskAgent(context.Background(), &task, true); err != nil {
			t.Fatal(err)
		}
		starts := f.started()
		if len(starts) != 1 || starts[0]["permission_mode"] == proto.ModePlan || starts[0]["readonly"] != nil {
			t.Fatalf("legacy read-only mode reached start: %v", starts)
		}
	})
}
