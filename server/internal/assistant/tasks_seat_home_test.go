package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// worktreeNodes has the computers' git know <dir>/app as a repository with its linked worktrees under <dir>/.worktrees. One
// called removed is gone, and one called silent gets no answer. asked tells the folders the computers were asked about.
func worktreeNodes(f *fakeHub) (asked func() []string) {
	var seen []string
	gone := func(cwd string) error {
		if !strings.HasSuffix(cwd, "/removed") {
			return nil
		}
		return &rpc.Error{Code: proto.CodeNoFolder, Message: "no such folder"}
	}
	f.answerNode("worktree.status", func(machine string, raw json.RawMessage) (any, error) {
		var in struct{ Cwd string }
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		seen = append(seen, machine+":"+in.Cwd)
		if strings.HasSuffix(in.Cwd, "/silent") {
			return nil, context.DeadlineExceeded
		}
		if dir, _, linked := strings.Cut(in.Cwd, "/.worktrees/"); linked {
			return proto.WorktreeStatus{Worktree: true, Path: in.Cwd, Root: dir + "/app"}, gone(in.Cwd)
		}
		if dir, _, repository := strings.Cut(in.Cwd, "/app"); repository {
			return proto.WorktreeStatus{Path: dir + "/app"}, nil
		}
		return proto.WorktreeStatus{}, nil
	})
	f.answerNode("workspace.resolve", func(_ string, raw json.RawMessage) (any, error) {
		var in struct{ Path string }
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		return proto.Workspace{Cwd: in.Path, Available: true}, gone(in.Path)
	})
	return func() []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(seen)
	}
}

// A planned task's Agent opens in its repository's main checkout and is told the worktree its work is in. The to-do and
// the plan keep that worktree, and the task's other worker works in it too. The computer is asked about it when the plan
// is made and at dispatch: the start adds no question.
func TestPlannedTaskOpensInTheMainCheckoutOfItsWorktree(t *testing.T) {
	const main, blue = "/code/app", "/code/.worktrees/blue"
	s, f := newTaskService(t)
	asked := worktreeNodes(f)
	if _, err := s.planTasksIn(t.Context(), "conv1", PlanTask{Title: "Blue build", Prompt: "Finish the blue build", Machine: "box", Cwd: blue,
		Permission: "bypassPermissions", DoneWhen: []string{"It builds", "It is checked"}, Workers: []planwire.Worker{
			{Title: "Build", Prompt: "Build it", DoneWhen: []string{"It builds"}},
			{Title: "Check", Prompt: "Check it", DoneWhen: []string{"It is checked"}},
		}}); err != nil {
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	starts := f.started()
	if len(starts) != 2 || starts[0]["cwd"] != main || !strings.Contains(starts[0]["prompt"].(string), "The requested working checkout is "+blue) ||
		starts[1]["cwd"] != blue {
		t.Fatalf("starts = %v", starts)
	}
	todo := onlyTodo(s)
	if len(todo.Agents) != 2 || todo.Agents[0].Cwd != blue || todo.Agents[1].Cwd != blue {
		t.Fatalf("the to-do's Agents do not work in the worktree: %+v", todo.Agents)
	}
	plan, err := s.loadPlan(t.Context(), todo.PlanID)
	if err != nil || plan.Tasks[0].Cwd != blue || plan.Tasks[0].Repo != main {
		t.Fatalf("stored plan = %+v, %v", plan, err)
	}
	if got := asked(); !slices.Equal(got, []string{"box:" + blue, "box:" + blue}) {
		t.Fatalf("the computer was asked about %v", got)
	}
}

// A task read back from its plan has no answer about its folder with it, so its start asks once. A worktree removed since
// leaves the main checkout to open in, when the plan knows it.
func TestATaskReadBackFromItsPlanAsksOnceWhereToOpen(t *testing.T) {
	const main, trees = "/code/app", "/code/.worktrees/"
	for _, tc := range []struct{ name, cwd, repo, opens string }{
		{"a worktree", trees + "blue", main, main},
		{"a worktree of a repository the plan does not name", trees + "blue", "", main},
		{"a removed worktree", trees + "removed", main, main},
		{"a removed folder of no known repository", trees + "removed", "", ""},
		{"a computer that does not answer", trees + "silent", main, trees + "silent"},
		{"a folder in the main checkout", main + "/server", main, main + "/server"},
		{"a folder in no repository", "/notes", "", "/notes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newTaskService(t)
			asked := worktreeNodes(f)
			todo, err := s.createTodo(t.Context(), "Blue build", "Finish the blue build", "conv1", "plan_x")
			if err != nil {
				t.Fatal(err)
			}
			s.startPlanTask("plan_x", "conv1", 0, PlanTask{TodoID: todo.ID, Title: todo.Title, Prompt: todo.Notes, Machine: "box",
				Cwd: tc.cwd, Repo: tc.repo, Permission: "bypassPermissions"}, false)
			if got := asked(); !slices.Equal(got, []string{"box:" + tc.cwd}) {
				t.Fatalf("the computer was asked about %v", got)
			}
			starts, got := f.started(), todoNow(s, todo.ID)
			if tc.opens == "" {
				if len(starts) != 0 || !got.FailedStart() {
					t.Fatalf("a folder that is gone took a start: %v, %+v", starts, got)
				}
				return
			}
			if len(starts) != 1 || starts[0]["cwd"] != tc.opens || strings.Contains(starts[0]["prompt"].(string), tc.cwd) != (tc.opens != tc.cwd) {
				t.Fatalf("starts = %v, want one in %s", starts, tc.opens)
			}
			if len(got.Agents) != 1 || got.Agents[0].Cwd != tc.cwd {
				t.Fatalf("the Agent does not work in %s: %+v", tc.cwd, got.Agents)
			}
		})
	}
}

// A flexible task goes to a computer that has its worktree, never to one with the main checkout alone. What its Agent, its
// to-do and its plan say of the folder is that computer's.
func TestAMovedTaskOpensAndWorksWhereItLands(t *testing.T) {
	const main, blue = "/Users/me/code/app", "/Users/me/code/.worktrees/blue"
	for _, tc := range []struct {
		name            string
		blocked, landed bool
	}{
		{name: "moved before its start", blocked: true, landed: true},
		{name: "moved after a failed start", landed: true},
		{name: "no other computer has the worktree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f := launcherHealthHubOn(t, newStorelessService)
			s.taskRetry = time.Millisecond
			failWorkLauncherCheck(s, "server") // box is the one computer left to go to
			asked := worktreeNodes(f)
			f.answerNode("fs.stat", func(_ string, raw json.RawMessage) (any, error) {
				dir := statRequestPath(t, raw)
				if !tc.landed && strings.Contains(dir, "/.worktrees/") {
					return directoryStats(dir, "missing"), nil
				}
				return directoryStats(dir, "dir"), nil
			})
			var opened []string
			var prompt string
			f.answerNode(DeviceSessionStart, func(machine string, raw json.RawMessage) (any, error) {
				var in struct{ Cwd, Prompt string }
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
				opened, prompt = append(opened, machine+":"+in.Cwd), in.Prompt
				if machine == "l4" {
					return nil, &rpc.Error{Code: proto.CodeLauncherMissing, Message: "launcher missing in the terminal",
						Data: json.RawMessage(`{"where":"terminal","launcher":"work"}`)}
				}
				return map[string]any{"session": proto.Session{SessionID: "s1", Cwd: in.Cwd, Agent: "claude"}}, nil
			})
			todo, err := s.createTodo(ctx, "Blue build", "Finish the blue build", "conv9", "plan_moved")
			if err != nil {
				t.Fatal(err)
			}
			task := PlanTask{TodoID: todo.ID, Title: todo.Title, Prompt: todo.Notes, Machine: "l4", Cwd: "/home/me/code/.worktrees/blue",
				Launcher: "work", MachinePolicy: machineFlexible, Permission: "bypassPermissions"}
			s.resolveTaskRepo(ctx, &task)
			if err := s.savePlan(ctx, &TaskPlan{ID: todo.PlanID, Conversation: "conv9", State: planStarted, Tasks: []PlanTask{task}}); err != nil {
				t.Fatal(err)
			}
			if tc.blocked {
				blockWorkLauncher(s, "l4")
			}
			s.startPlanTask(todo.PlanID, "conv9", 0, task, false)

			plan, err := s.loadPlan(ctx, todo.PlanID)
			if err != nil {
				t.Fatal(err)
			}
			wantOpened, wantAsked := []string{"l4:/home/me/code/app"}, []string{"l4:" + task.Cwd}
			if tc.blocked {
				wantOpened = nil
			}
			if tc.landed {
				wantOpened, wantAsked = append(wantOpened, "box:"+main), append(wantAsked, "box:"+blue)
			}
			if got := asked(); !slices.Equal(opened, wantOpened) || !slices.Equal(got, wantAsked) {
				t.Fatalf("opened %v, want %v; asked about %v, want %v", opened, wantOpened, got, wantAsked)
			}
			got, stored := todoNow(s, todo.ID), plan.Tasks[0]
			if !tc.landed {
				if !got.FailedStart() || stored.Machine != "l4" || stored.Cwd != task.Cwd || stored.Repo != "/home/me/code/app" {
					t.Fatalf("a task with nowhere to go: %+v, stored %+v", got, stored)
				}
				return
			}
			if !strings.Contains(prompt, "The requested working checkout is "+blue) || strings.Contains(prompt, "/home/me/") {
				t.Fatalf("the Agent on box is told %q", prompt)
			}
			if len(got.Agents) != 1 || got.Agents[0].MachineID != "box" || got.Agents[0].Cwd != blue ||
				stored.Machine != "box" || stored.Cwd != blue || stored.Repo != main {
				t.Fatalf("the to-do has %+v, its plan %+v", got.Agents, stored)
			}
		})
	}
}

// answerAbout has the computers answer every question about dir with refusal from now on.
func answerAbout(f *fakeHub, dir string, refusal error) {
	for _, method := range []string{"worktree.status", "workspace.resolve"} {
		f.mu.Lock()
		answer := f.nodes[method]
		f.mu.Unlock()
		f.answerNode(method, func(machine string, raw json.RawMessage) (any, error) {
			var in struct{ Cwd, Path string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if cmp.Or(in.Cwd, in.Path) == dir {
				return nil, refusal
			}
			return answer(machine, raw)
		})
	}
}

var (
	folderGone   = &rpc.Error{Code: proto.CodeNoFolder, Message: "no such folder"}
	folderSilent = context.DeadlineExceeded
)

// movable is a flexible task on l4 whose worktree box has too, by its file list. l4 starts no Agent. opened tells where the
// computers were asked to open one, and with what words last.
func movable(t *testing.T) (s *Service, f *fakeHub, task PlanTask, opened func() ([]string, string)) {
	t.Helper()
	s, f = launcherHealthHubOn(t, newStorelessService)
	s.taskRetry = time.Millisecond
	failWorkLauncherCheck(s, "server") // box is the one computer left to go to
	worktreeNodes(f)
	f.answerNode("fs.stat", func(_ string, raw json.RawMessage) (any, error) {
		return directoryStats(statRequestPath(t, raw), "dir"), nil
	})
	var starts []string
	var prompt string
	f.answerNode(DeviceSessionStart, func(machine string, raw json.RawMessage) (any, error) {
		var in struct{ Cwd, Prompt string }
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		starts, prompt = append(starts, machine+":"+in.Cwd), in.Prompt
		if machine == "l4" {
			return nil, &rpc.Error{Code: proto.CodeLauncherMissing, Message: "launcher missing in the terminal",
				Data: json.RawMessage(`{"where":"terminal","launcher":"work"}`)}
		}
		return map[string]any{"session": proto.Session{SessionID: "s1", Cwd: in.Cwd, Agent: "claude"}}, nil
	})
	todo, err := s.createTodo(t.Context(), "Blue build", "Finish the blue build", "conv9", "plan_moved")
	if err != nil {
		t.Fatal(err)
	}
	task = PlanTask{TodoID: todo.ID, Title: todo.Title, Prompt: todo.Notes, Machine: "l4", Cwd: "/home/me/code/.worktrees/blue",
		Repo: "/home/me/code/app", Launcher: "work", MachinePolicy: machineFlexible, Permission: "bypassPermissions"}
	return s, f, task, func() ([]string, string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(starts), prompt
	}
}

// startMovable starts task from its plan, which has it as task says, and answers how the plan has it then.
func startMovable(t *testing.T, s *Service, task PlanTask) PlanTask {
	t.Helper()
	if err := s.savePlan(t.Context(), &TaskPlan{ID: "plan_moved", Conversation: "conv9", State: planStarted, Tasks: []PlanTask{task}}); err != nil {
		t.Fatal(err)
	}
	s.startPlanTask("plan_moved", "conv9", 0, task, false)
	return movedRow(t, s)
}

func movedRow(t *testing.T, s *Service) PlanTask {
	t.Helper()
	plan, err := s.loadPlan(t.Context(), "plan_moved")
	if err != nil {
		t.Fatal(err)
	}
	return plan.Tasks[0]
}

// loadComputers puts the computers of loads behind the admission gate, each under its load. 40 is over its line.
func loadComputers(s *Service, loads map[string]float64) {
	d := &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{}, samples: map[string]*proto.MetricSample{}, versions: map[string]*bool{}}
	for id, load := range loads {
		d.add(id, id)
		d.machines[id], d.samples[id] = admissionMachine(8), admissionSample(load, 16<<30, 2<<30, 1)
	}
	on := true
	s.devs, s.admission.cached, s.admission.at = d, &AdmissionSettings{Enabled: &on}, time.Now()
	s.admission.machineClaims, s.admission.directionClaims = map[string]int{}, map[string]int{}
}

// The main checkout known for a task's folder is the one of the computer it was on. A task that moves leaves it behind,
// whatever moves it: when the worktree its new computer listed is gone, or gets no answer, the Agent never opens in the
// other computer's main checkout, and the plan does not keep that one.
func TestAMovedTaskLeavesItsRepositoryBehind(t *testing.T) {
	const blue = "/Users/me/code/.worktrees/blue"
	for move, prepare := range map[string]func(*Service){
		"before its start":     func(s *Service) { blockWorkLauncher(s, "l4") },
		"after a failed start": func(*Service) {},
		"off a full computer":  func(s *Service) { loadComputers(s, map[string]float64{"l4": 40, "box": 0.5}) },
	} {
		for _, dispatched := range []bool{true, false} { // else read back from its plan
			for _, refusal := range []error{folderGone, folderSilent} {
				t.Run(fmt.Sprintf("%s/dispatched=%t/%v", move, dispatched, refusal), func(t *testing.T) {
					s, f, task, opened := movable(t)
					answerAbout(f, blue, refusal)
					prepare(s)
					if dispatched {
						s.resolveTaskRepo(t.Context(), &task)
					}
					stored, got := startMovable(t, s, task), todoNow(s, task.TodoID)
					if stored.Machine != "box" || stored.Cwd != blue || stored.Repo != "" {
						t.Fatalf("the plan has the task in %s on %s, of repository %q", stored.Cwd, stored.Machine, stored.Repo)
					}
					starts, prompt := opened()
					starts = slices.DeleteFunc(starts, func(at string) bool { return strings.HasPrefix(at, "l4:") })
					if refusal == folderGone {
						if len(starts) != 0 || !strings.Contains(got.StartError, blue) {
							t.Fatalf("a worktree that is gone took a start: %v, %q", starts, got.StartError)
						}
						return
					}
					if !slices.Equal(starts, []string{"box:" + blue}) || strings.Contains(prompt, "/home/me/") || len(got.Agents) != 1 || got.Agents[0].Cwd != blue {
						t.Fatalf("starts = %v with %q, Agents %+v", starts, prompt, got.Agents)
					}
				})
			}
		}
	}
}

// A moved task that then waits for room is kept without the repository it left. The start that goes in the end asks the
// new computer, and the plan keeps what that one says.
func TestAQueuedMoveKeepsWhatItsNewComputerSays(t *testing.T) {
	const main, blue = "/Users/me/code/app", "/Users/me/code/.worktrees/blue"
	for name, tc := range map[string]struct {
		refusal     error
		opens, repo string
	}{
		"a worktree":            {opens: main, repo: main},
		"a worktree gone":       {refusal: folderGone},
		"a computer in silence": {refusal: folderSilent, opens: blue},
	} {
		t.Run(name, func(t *testing.T) {
			s, f, task, opened := movable(t)
			if tc.refusal != nil {
				answerAbout(f, blue, tc.refusal)
			}
			blockWorkLauncher(s, "l4")
			loadComputers(s, map[string]float64{"box": 40})
			if stored := startMovable(t, s, task); stored.Queue == nil || stored.Machine != "box" || stored.Cwd != blue || stored.Repo != "" {
				t.Fatalf("the waiting task is kept in %s on %s, of repository %q, queue %+v", stored.Cwd, stored.Machine, stored.Repo, stored.Queue)
			}
			loadComputers(s, map[string]float64{"box": 0.5})
			if err := s.patchPlanTask(t.Context(), "plan_moved", 0, func(pt *PlanTask) { pt.Queue.NextAt = time.Now().Add(-time.Second) }); err != nil {
				t.Fatal(err)
			}
			s.sweepAdmissionQueue(t.Context())
			requestTestIdle(t, s)
			want := []string{"box:" + tc.opens}
			if tc.opens == "" {
				want = nil
			}
			stored, got := movedRow(t, s), todoNow(s, task.TodoID)
			if starts, _ := opened(); !slices.Equal(starts, want) || got.FailedStart() != (tc.opens == "") {
				t.Fatalf("starts = %v, want %v; the to-do: %+v", starts, want, got)
			}
			if stored.Machine != "box" || stored.Cwd != blue || stored.Repo != tc.repo {
				t.Fatalf("the plan has the task in %s on %s, of repository %q", stored.Cwd, stored.Machine, stored.Repo)
			}
		})
	}
}

// What a plan knows of its folder is about its own Agent's seat. Whoever replaces that Agent goes on in its worktree, also
// once the worktree is gone. Whoever replaces another member goes by that member's own folder.
func TestAReplacedMemberGoesByItsOwnFolder(t *testing.T) {
	const main, blue, other, green = "/code/app", "/code/.worktrees/blue", "/other/app", "/other/.worktrees/green"
	const build, check, helper = 0, 1, 2 // the plan's own Agent, its other worker, and one linked by hand
	for _, tc := range []struct {
		name          string
		alone         bool // the plan has no other worker
		member        int
		checks, links string // where the other worker is planned, and where the member is linked again
		sits, root    string // its row: the folder, and the repository its computer names
		gone          string
		opens, told   string // opens "": nowhere
	}{
		{name: "only Agent, worktree gone", alone: true, sits: blue, gone: blue, opens: main, told: blue},
		{name: "only Agent linked again in the main checkout", alone: true, links: main, sits: main, root: main, opens: main, told: blue},
		{name: "own worktree gone", member: build, sits: blue, gone: blue, opens: main, told: blue},
		{name: "own worktree gone, listed by its physical path", member: build, sits: "/data" + blue, gone: blue, opens: main, told: blue},
		{name: "own Agent in the main checkout", member: build, sits: main, root: main, opens: main, told: blue},
		{name: "own Agent linked again in the main checkout", member: build, links: main, sits: main, root: main, opens: main, told: blue},
		{name: "other worktree gone", member: check, checks: green, sits: green, gone: green},
		{name: "other worktree gone, its repository known", member: check, checks: green, sits: green, root: other, gone: green, opens: other, told: green},
		{name: "other worker in the main checkout", member: check, checks: main, sits: main, root: main, opens: main},
		{name: "other worker in the same worktree, gone", member: check, checks: blue, sits: blue, gone: blue, opens: main, told: blue},
		{name: "worktree of an Agent linked by hand gone", member: helper, links: green, sits: green, gone: green},
		{name: "Agent linked by hand in the main checkout", member: helper, links: main, sits: main, root: main, opens: main},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f := newTaskService(t)
			worktreeNodes(f)
			workers := []planwire.Worker{
				{Title: "Build", Prompt: "Build it", DoneWhen: []string{"It builds"}},
				{Title: "Check", Prompt: "Check it", Cwd: cmp.Or(tc.checks, blue), DoneWhen: []string{"It is checked"}},
			}
			if tc.alone {
				workers = nil
			}
			if _, err := s.planTasksIn(ctx, "conv1", PlanTask{Title: "Blue build", Prompt: "Finish the blue build", Machine: "box", Cwd: blue,
				Permission: "bypassPermissions", DoneWhen: []string{"It builds", "It is checked"}, Workers: workers}); err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			todo, session := onlyTodo(s), "helper-1"
			if tc.member != helper {
				session = todo.Agents[tc.member].SessionID
			}
			if tc.links != "" {
				if err := s.linkTodoAgent(ctx, todo.ID, "box", session, "", tc.links, "claude"); err != nil {
					t.Fatal(err)
				}
			}
			f.setSessions("box", proto.Session{MachineID: "box", SessionID: session, Cwd: tc.sits, RepoRoot: tc.root, Agent: "claude",
				Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{Read: true, StopCause: proto.StopUser}})
			if tc.gone != "" { // under either path
				answerAbout(f, tc.gone, folderGone)
				answerAbout(f, tc.sits, folderGone)
			}
			before := len(f.started())
			_, err := s.routeToTask(withMember(ctx, session), "conv1", todo.ID, "Go on with it.")
			starts := f.started()[before:]
			if tc.opens == "" {
				if err == nil || !strings.Contains(err.Error(), tc.gone) || len(starts) != 0 {
					t.Fatalf("a folder that is gone took a start: %v, %v", starts, err)
				}
				return
			}
			if err != nil || len(starts) != 1 || starts[0]["cwd"] != tc.opens {
				t.Fatalf("starts = %v, want one in %s: %v", starts, tc.opens, err)
			}
			_, told, _ := strings.Cut(starts[0]["prompt"].(string), "The requested working checkout is ")
			if told, _, _ = strings.Cut(told, ". "); told != tc.told {
				t.Fatalf("the Agent is told to work in %q, want %q", told, tc.told)
			}
		})
	}
}

// The owner's scope of a computer holds for the worktree a task works in and for the main checkout its Agent opens in.
func TestAComputersScopeHoldsForAWorktreeAndItsMainCheckout(t *testing.T) {
	const main, blue = "/code/app", "/code/.worktrees/blue"
	for _, denied := range []string{main, blue} {
		t.Run(denied, func(t *testing.T) {
			s, f := newTaskService(t)
			worktreeNodes(f)
			setLaunchPolicy(t, s, &launchpolicy.Rules{Machines: map[string]launchpolicy.Scope{"box": {DenyCwd: []string{denied}}}})
			todo, err := s.createTodo(t.Context(), "Blue build", "Finish the blue build", "conv1", "plan_x")
			if err != nil {
				t.Fatal(err)
			}
			s.startPlanTask("plan_x", "conv1", 0, PlanTask{TodoID: todo.ID, Title: todo.Title, Prompt: todo.Notes, Machine: "box",
				Cwd: blue, Repo: main, Permission: "bypassPermissions"}, false)
			if starts, got := f.started(), todoNow(s, todo.ID); len(starts) != 0 || !strings.Contains(got.StartError, denied) {
				t.Fatalf("a start outside the owner's scope: %v, %q", starts, got.StartError)
			}
		})
	}
}

// A task removed while its start waited takes no Agent: nothing would say whose work it does.
func TestARemovedTaskStartsNoAgent(t *testing.T) {
	s, f := newTaskService(t)
	s.startPlanTask("plan_x", "conv1", 0, PlanTask{TodoID: "todo_removed", Title: "Blue build", Prompt: "Finish the blue build", Machine: "box",
		Cwd: "/code/app", Permission: "bypassPermissions"}, false)
	if starts := f.started(); len(starts) != 0 {
		t.Fatalf("starts = %v", starts)
	}
}
