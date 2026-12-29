package assistant

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestRelayLeaderAndWorkerKeepTheirEffortAndPermission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHub()
		f.sessions["box"] = nil
		f.ownModels = true
		f.launcherList = []proto.Launcher{
			{Name: "claude", Agent: "claude"}, {Name: "codex-relay", Agent: "codex"}, {Name: "codex", Agent: "codex"},
		}
		s := newServiceOn(t, f, &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}})
		ctx := context.Background()
		id := saveStoredPlan(t, s, "conv1", PlanTask{Title: "Coordinate the fix", Prompt: "Review the worker's changes.", Machine: "box", Cwd: "/code/app",
			Role: roleLeader, Launcher: "codex-relay", Model: "relay-example", Effort: "xhigh", Permission: "bypassPermissions", DoneWhen: []string{"Workers have reported their checks."}})
		if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		leader := onlyTodo(s)
		if len(leader.Agents) != 1 || leader.Agents[0].Source != sourceLeader {
			t.Fatalf("leader link = %+v", leader.Agents)
		}
		f.setSessions("box", proto.Session{SessionID: leader.Agents[0].SessionID, MachineID: "box", Cwd: "/code/app",
			Agent: "codex", Launcher: "codex-relay", PermissionMode: proto.ModeBypass, Status: proto.StatusWorking})
		worker := PlanTask{Title: "改登录页", Prompt: "只改登录页的布局，补测试", Role: "worker", DoneWhen: []string{"登录页布局改好"},
			Launcher: "codex", Model: "native-example", Effort: "high", Permission: "bypassPermissions",
			Machine: "box", Cwd: "/code/app", Parent: leader.ID}
		id = saveStoredPlan(t, s, leaderRef("box", leader.Agents[0].SessionID), worker)
		if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		starts := f.started()
		if len(starts) != 2 {
			t.Fatalf("starts = %+v, want a leader and a worker", starts)
		}
		for i, pick := range []struct{ launcher, model, effort string }{
			{"codex-relay", "relay-example", "xhigh"}, {"codex", "native-example", "high"},
		} {
			if start := starts[i]; start["launcher"] != pick.launcher || start["model"] != pick.model ||
				start["effort"] != pick.effort || start["permission_mode"] != proto.ModeBypass {
				t.Fatalf("start %d: %+v", i, start)
			}
		}
	})
}

// profiledTaskService is dispatchTestService with a store (model profiles live there), and launcher agent besides claude.
func profiledTaskService(t *testing.T, agent string) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub()
	f.sessions["box"] = nil
	f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}, {Name: agent, Agent: agent}}
	f.ownModels = true
	return newServiceOn(t, f, &memStore{}), f
}

// A writable task keeps the owner's default permission mode and its tier's effort on Codex and Claude Code.
func TestWritableTaskKeepsDefaultModeAndEffort(t *testing.T) {
	for _, tc := range []struct{ agent, wantMode string }{
		{"codex", proto.ModeBypass},
		{"claude", "bypassPermissions"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			task := inspectTestTask("")
			task.Launcher = tc.agent
			task.DoneWhen, task.ExpectMinutes = []string{"the login flow is fixed"}, 30
			ctx := context.Background()

			// The plan: the card's permission is what will run.
			s, f := dispatchTestService(t)
			f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}, {Name: tc.agent, Agent: tc.agent}}
			setSettings(t, s, func(v *Settings) { v.DefaultPermissionMode = "acceptEdits" })
			if _, err := s.planTasksIn(ctx, "writable-chat", task); err != nil {
				t.Fatal(err)
			}
			if saved := dispatchedFeedPlan(t, s, "writable-chat").Tasks[0]; saved.Permission != tc.wantMode {
				t.Fatalf("the card's permission = %q, want %q: %+v", saved.Permission, tc.wantMode, saved)
			}

			// The start, of a task on a tier with an effort (model profiles need a store).
			s, f = profiledTaskService(t, tc.agent)
			setSettings(t, s, func(v *Settings) { v.DefaultPermissionMode = "acceptEdits" })
			saveTier(t, s, "standard", ModelTier{Launcher: tc.agent, Effort: "high"})
			task.Launcher, task.Tier = "", "standard"
			if _, _, err := s.startTaskAgent(ctx, &task, false); err != nil {
				t.Fatal(err)
			}
			if len(f.starts) != 1 || f.starts[0]["launcher"] != tc.agent {
				t.Fatalf("starts = %v", f.starts)
			}
			if start := f.starts[0]; start["permission_mode"] != tc.wantMode || start["effort"] != "high" {
				t.Fatalf("%s lost its mode or effort: %v", tc.agent, start)
			}
		})
	}
}
