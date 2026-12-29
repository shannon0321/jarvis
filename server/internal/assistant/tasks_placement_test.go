package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestFixedTaskPreviewKeepsTheRequestedMachine(t *testing.T) {
	s, _ := launcherHealthHubOn(t, newStorelessService)
	ctx := context.Background()
	postJSON(t, s, "/api/v1/launchers/health/check")
	res, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Inspect files", Permission: "bypassPermissions", Prompt: "Inspect files without writing", Machine: "l4", Cwd: "~/code/app", Launcher: "work"})
	if err != nil {
		t.Fatal(err)
	}
	id := regexp.MustCompile(`plan_[0-9a-f]+`).FindString(res)
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task := p.Tasks[0]; task.Machine != "l4" || task.Cwd != "/home/me/code/app" || strings.Contains(task.Why, "instead") {
		t.Fatalf("fixed task moved during preview: %+v", task)
	}
	if p.Tasks[0].MachinePolicy != machineFixed {
		t.Fatalf("policy was not saved: %+v", p.Tasks[0])
	}
	// The persisted JSON uses the same codec when a manager reads the plan again.
	raw, err := json.Marshal(p.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	restored := planFromRow(managerstore.TaskPlanRow{ID: p.ID, Tasks: raw, State: p.State})
	if restored.Tasks[0].MachinePolicy != machineFixed || restored.Tasks[0].Machine != "l4" {
		t.Fatalf("stored routing changed: %+v", restored)
	}
}

func taskStartMachines(f *fakeHub) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var machines []string
	for _, call := range f.calls {
		if call.Method == DeviceSessionStart {
			machines = append(machines, call.Device)
		}
	}
	return machines
}

func TestFixedTaskHealthChangesBetweenPreviewDispatchAndRetry(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	ctx := context.Background()
	id := saveStoredPlan(t, s, "conv9", PlanTask{Title: "Inspect files", Permission: "bypassPermissions", Prompt: "Inspect local files",
		Machine: "l4", Cwd: "/home/me/code/app", Launcher: "work", MachinePolicy: machineFixed})
	// The launcher fails before dispatch.
	postJSON(t, s, "/api/v1/launchers/health/check")
	p, err := dispatchStoredPlan(ctx, s, id)
	if err != nil {
		t.Fatal(err)
	}
	todoID := p.Tasks[0].TodoID
	waitFor(t, "fixed target failure", func() bool { // the plan is told after the to-do
		p, err := s.loadPlan(ctx, id)
		return err == nil && p.Tasks[0].Error != "" && todoNow(s, todoID).StartError != ""
	})
	if starts := taskStartMachines(f); len(starts) != 0 {
		t.Fatalf("unhealthy fixed target dispatched: %v", starts)
	}
	stored, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task := stored.Tasks[0]; task.Machine != "l4" || task.MachinePolicy != machineFixed || task.Error == "" || task.Cwd != "/home/me/code/app" {
		t.Fatalf("fixed refusal was not retained: %+v", task)
	}
	// A retry while still unhealthy fails there too, without a cross-machine call.
	if _, err := s.retryTask(ctx, todoID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "retry failure", func() bool {
		busy := s.taskStartOnWay(todoID)
		return !busy && todoNow(s, todoID).StartError != ""
	})
	if starts := taskStartMachines(f); len(starts) != 0 {
		t.Fatalf("failed retry moved: %v", starts)
	}
	// An actual passing health result allows the same saved target on retry.
	s.recordHealth(ctx, "l4", "work", healthResult{ok: true, source: healthSourceCheck})
	if _, err := s.retryTask(ctx, todoID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "recovered fixed target", func() bool { return len(todoNow(s, todoID).Agents) == 1 })
	if starts := taskStartMachines(f); len(starts) != 1 || starts[0] != "l4" {
		t.Fatalf("recovery changed target: %v", starts)
	}
	f.mu.Lock()
	start := f.starts[0]
	f.mu.Unlock()
	if start["cwd"] != "/home/me/code/app" || start["permission_mode"] != "bypassPermissions" || !strings.Contains(start["prompt"].(string), "Inspect local files") {
		t.Fatalf("retry changed task inputs: %v", start)
	}
}

func TestFixedTaskAsyncAuthenticationFailureIsNotMoved(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	receiptPosted := make(chan struct{}, 1)
	f.readHooks.receipt = func(item FeedItem) {
		if item.Conversation == "conv9" {
			select {
			case receiptPosted <- struct{}{}:
			default:
			}
		}
	}
	f.failStart = &rpc.Error{Message: "Not logged in; sign in to continue"}
	res, err := s.planTasksIn(context.Background(), "conv9", PlanTask{Title: "Inspect", Prompt: "Inspect", Machine: "l4", Cwd: "/work", Launcher: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "Queued 1 task(s)") || strings.Contains(res, "Started 1") {
		t.Fatalf("claimed a start: %s", res)
	}
	select {
	case <-receiptPosted:
	case <-time.After(5 * time.Second):
		t.Fatal("missing asynchronous failure receipt")
	}
	if starts := taskStartMachines(f); len(starts) != 1 || starts[0] != "l4" {
		t.Fatalf("authentication failure moved: %v", starts)
	}
	todo := onlyTodo(s)
	if !todo.FailedStart() || len(todo.Agents) != 0 || !strings.Contains(todo.StartError, "Not logged in") {
		t.Fatalf("failure hidden: %+v", todo)
	}
	items, _, err := s.feed(t.Context(), "conv9", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind != feedReceipt {
			continue
		}
		var receipt receiptBody
		if err := json.Unmarshal(item.Body, &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.State == "failed" {
			return
		}
	}
	t.Fatal("missing asynchronous failure receipt")
}

func TestFixedTaskRejectsUnknownPolicies(t *testing.T) {
	s, _ := newTaskService(t)
	if _, err := s.planTasksIn(context.Background(), "conv1", PlanTask{Title: "Inspect", Permission: "bypassPermissions", Prompt: "Inspect", Machine: "box", Cwd: "/work", MachinePolicy: "anywhere"}); err == nil {
		t.Fatal("unknown policy accepted")
	}
	legacy := PlanTask{Machine: "l4"}
	if err := legacy.normalizeMachinePolicy(); err != nil || legacy.MachinePolicy != machineFixed {
		t.Fatalf("legacy plan was allowed to move: %+v %v", legacy, err)
	}
}

func TestTaskStartRequiresTheRequestedSessionIdentity(t *testing.T) {
	for _, session := range []proto.Session{{}, {MachineID: "other", SessionID: "foreign"}, {SessionID: "failed", StartError: "Not logged in"}} {
		s, f := newTaskService(t)
		f.nodes = map[string]nodeAnswer{DeviceSessionStart: func(string, json.RawMessage) (any, error) {
			return map[string]any{"session": session}, nil
		}}
		_, _, err := s.startTaskAgent(context.Background(), &PlanTask{Machine: "box", Cwd: "/work"}, false)
		if err == nil {
			t.Fatalf("invalid start treated as success: %+v", session)
		}
	}
	s, f := newTaskService(t)
	f.nodes = map[string]nodeAnswer{DeviceSessionStart: func(string, json.RawMessage) (any, error) {
		return map[string]any{"session": proto.Session{SessionID: "pending", MachineID: "box", Starting: true}}, nil
	}}
	if _, _, err := s.startTaskAgent(context.Background(), &PlanTask{Machine: "box", Cwd: "/work"}, false); err != nil {
		t.Fatal(err)
	}
	if r, ok := s.launcherHealth(context.Background(), "box", "claude"); ok {
		t.Fatalf("pending start recorded as health success: %+v", r)
	}
}

func TestFixedTaskUnknownOrOfflineTargetNeverFallsBack(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	f.devices[1].Reachable = false
	_, _, err := s.startTaskAgent(context.Background(), &PlanTask{Machine: "l4", Cwd: "/work", Launcher: "work"}, false)
	if !errors.Is(err, errMachineOffline) {
		t.Fatalf("offline target: %v", err)
	}
	_, _, err = s.startTaskAgent(context.Background(), &PlanTask{Machine: "unknown", Cwd: "/work", Launcher: "work"}, false)
	if err == nil {
		t.Fatal("unknown target accepted")
	}
	if starts := taskStartMachines(f); len(starts) != 0 {
		t.Fatalf("unavailable targets dispatched: %v", starts)
	}
}

func TestFixedTaskExplicitRetryRechecksTheOriginalTerminal(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	ctx := context.Background()
	f.failStart = &rpc.Error{Code: proto.CodeLauncherMissing, Message: "terminal has no launcher", Data: json.RawMessage(`{"where":"terminal","launcher":"work"}`)}
	if _, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Inspect", Prompt: "Inspect", Machine: "l4", Cwd: "/work", Launcher: "work"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "terminal refusal", func() bool { return onlyTodo(s).StartError != "" })
	if r := healthState(s, "l4", "work"); r.Kind != errKindNotInTerminal {
		t.Fatalf("terminal refusal lost: %+v", r)
	}
	// A login-shell check cannot establish that the terminal shell was fixed.
	s.recordHealth(ctx, "l4", "work", healthResult{ok: true, source: healthSourceCheck})
	f.mu.Lock()
	f.failStart = nil
	f.mu.Unlock()
	if _, err := s.retryTask(ctx, onlyTodo(s).ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "original terminal recovery", func() bool { return len(onlyTodo(s).Agents) == 1 })
	if starts := taskStartMachines(f); len(starts) != 2 || starts[0] != "l4" || starts[1] != "l4" {
		t.Fatalf("terminal recovery moved: %v", starts)
	}
	if r := healthState(s, "l4", "work"); r.State != healthOK {
		t.Fatalf("real terminal success did not clear failure: %+v", r)
	}
}

func TestReturnedTaskFailureCountsOnceAndPendingSuccessIsFollowed(t *testing.T) {
	s, f := newTaskService(t)
	ctx := context.Background()
	session := proto.Session{SessionID: "failed", Launcher: "work", StartError: "terminal has no launcher", StartErrorCode: proto.CodeLauncherMissing, StartErrorArgs: map[string]string{"where": "terminal", "launcher": "work"}}
	f.nodes = map[string]nodeAnswer{DeviceSessionStart: func(string, json.RawMessage) (any, error) {
		return map[string]any{"session": session}, nil
	}}
	if _, _, err := s.startTaskAgent(ctx, &PlanTask{Machine: "box", Cwd: "/work", Launcher: "work"}, false); err == nil {
		t.Fatal("failed session accepted")
	}
	s.followStarts(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{session}})
	if r := healthState(s, "box", "work"); r.Fails != 1 {
		t.Fatalf("one session counted more than once: %+v", r)
	}
	f.mu.Lock()
	session = proto.Session{SessionID: "pending", Launcher: "work", Starting: true}
	f.mu.Unlock()
	if _, _, err := s.startTaskAgent(ctx, &PlanTask{Machine: "box", Cwd: "/work", Launcher: "work"}, true); err != nil {
		t.Fatal(err)
	}
	if r := healthState(s, "box", "work"); r.State == healthOK {
		t.Fatal("pending response cleared terminal failure")
	}
	// Even if the first list arrives after startup, the returned pending session
	// was registered with the existing watcher, so its success clears the block.
	s.followStarts(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{{SessionID: "pending", Launcher: "work"}}})
	if r := healthState(s, "box", "work"); r.State != healthOK {
		t.Fatalf("pending start was not followed: %+v", r)
	}
}

func TestTaskPlanReportsQueuedDispatchBeforeAnAgentExists(t *testing.T) {
	s, _ := newTaskService(t)
	res, err := s.toolTaskPlan(context.Background(), "conv1", planArgs())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "Queued 1 task(s)") || strings.Contains(res, "Started 1 task(s)") || !strings.Contains(res, "not confirmation") {
		t.Fatalf("dispatch was reported as an actual start: %s", res)
	}
}

// A saved writable plan starts without a permission or with another mode: no permission is required.
func TestStartTakesASavedWritablePlanWithoutPermission(t *testing.T) {
	s, f := newTaskService(t)
	ctx := context.Background()
	for _, saved := range []string{"", "default", "acceptEdits"} {
		id := saveStoredPlan(t, s, "conv1", PlanTask{Title: "Fix", Permission: saved, Prompt: "Fix it", Machine: "box", Cwd: "/code/app"})
		want := len(f.started()) + 1
		if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
			t.Fatalf("saved permission %q: %v", saved, err)
		}
		waitFor(t, "the start with permission "+saved, func() bool { return len(f.started()) == want })
	}
}
