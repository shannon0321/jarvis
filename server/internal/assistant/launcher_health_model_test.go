package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A gateway counts a quota per model: the model that used its own up is kept off the launcher until the reset, and a
// task with another model of the same launcher on the same computer starts. A passing launchers test of the model takes
// the record back at once.
func TestAModelsUsedUpQuotaStopsThatModelOnly(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	ctx := t.Context()
	const spent, healthy = "gateway-flash-neon", "gateway-large-sol[1m]"
	reset := time.Now().Add(15 * time.Hour)
	limit := proto.Session{Model: spent, TurnErrorKind: proto.TurnErrorUsageLimit, UpdatedAt: time.Now(),
		TurnError: "API Error: 403 当前模型的24 小时额度已经用完，额度将在 2030-01-02 13:41:17 恢复"} // i18n-ignore: a gateway's own words
	s.catalog.ObserveLimit(ctx, "l4", "work", limit, reset)
	start := func(model string) Todo {
		t.Helper()
		id := saveStoredPlan(t, s, "conv9", PlanTask{Title: "Inspect " + model, Permission: "bypassPermissions", Prompt: "Inspect local files",
			Machine: "l4", Cwd: "/home/me/code/app", Launcher: "work", Model: model, MachinePolicy: machineFixed})
		p, err := dispatchStoredPlan(ctx, s, id)
		if err != nil {
			t.Fatal(err)
		}
		todoID := p.Tasks[0].TodoID
		waitFor(t, "the start of "+model, func() bool {
			todo := todoNow(s, todoID)
			return todo.StartError != "" || len(todo.Agents) == 1
		})
		return todoNow(s, todoID)
	}
	if todo := start(spent); todo.StartError == "" || len(taskStartMachines(f)) != 0 {
		t.Fatalf("the model without quota was started: %+v", todo)
	}
	if todo := start(healthy); todo.StartError != "" || len(taskStartMachines(f)) != 1 {
		t.Fatalf("another model of the launcher was refused: %q", todo.StartError)
	}
	if r, bad := s.launcherUnusableFor(ctx, "l4", "work", spent); !bad || strings.Join(r.ModelLimits(), ",") != spent {
		t.Fatalf("the record: %+v", r)
	}

	test := func(model string) {
		t.Helper()
		f.mu.Lock()
		f.checks["l4/work"] = proto.LauncherCheck{OK: true, Agent: "claude", Model: model}
		f.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{"key": "launchers", "action": "test", "value": map[string]any{"name": "work", "models": []string{model}}})
		if res := s.catalog.ManageLaunchers(ctx, assistantwire.ToolCall{MachineID: "l4", SessionID: "conv9"}, raw, models.LauncherControl{}, i18n.Default); res.IsError {
			t.Fatalf("%+v", res)
		}
	}
	test(healthy)
	if _, bad := s.launcherUnusableFor(ctx, "l4", "work", spent); !bad {
		t.Fatal("another model's answer gave the spent one its quota back")
	}
	test(spent)
	if r, bad := s.launcherUnusable(ctx, "l4", "work"); bad || r.State != healthOK {
		t.Fatalf("a passing test left the failure: %+v", r)
	}

	// what the launcher itself fails on stays with every model of it, and any model's passing test ends it
	s.recordHealth(ctx, "l4", "work", healthResult{err: "API Error: 401 authentication_error", source: healthSourceCheck})
	if _, bad := s.launcherUnusableFor(ctx, "l4", "work", healthy); !bad {
		t.Fatal("a refused login was read as one model's")
	}
	test(healthy)
	if _, bad := s.launcherUnusable(ctx, "l4", "work"); bad {
		t.Fatal("a passing test left the refused login")
	}
}
