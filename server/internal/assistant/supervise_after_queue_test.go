package assistant

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// queuedAfterTask plans a to-do that starts after one prerequisite to-do, still open, and returns both, the plan and
// the dependent as its plan left it: supervised, no Agent, its start queued behind the prerequisite.
func queuedAfterTask(t *testing.T, env *todoEnv) (prereq, dependent Todo, plan *TaskPlan) {
	t.Helper()
	root := requestTestSetup(t, env)
	holdDigests(env.s)
	prereq = requestTestPiece(t, env.s, root, "Build")
	dependent = requestTestPiece(t, env.s, root, "Package", prereq.ID)
	plan = requestTestPlan(t, env.s, dependent)
	requestTestIdle(t, env.s)
	requestTestBlockers(t, env.s, plan.ID, 0, prereq.ID)
	dependent = todoNow(env.s, dependent.ID)
	if v := dependent.Supervision; v == nil || v.NextCheckAt == nil || len(dependent.Agents) != 0 {
		t.Fatalf("the queued dependent is not supervised with a first check: %+v", dependent)
	}
	return prereq, dependent, plan
}

// dueNow makes to-do id's check fall due a minute before now, as a plan's first check does when its start waits longer.
func dueNow(t *testing.T, s *Service, id string, now time.Time) {
	t.Helper()
	due := now.Add(-time.Minute).UTC()
	if _, _, err := s.updateSupervision(t.Context(), id, func(v *Supervision) bool {
		v.NextCheckAt = &due
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

// checkDueRaised reports whether to-do id's check_due was raised: still pending, or already sent to the main
// conversation.
func checkDueRaised(env *todoEnv, id string) bool {
	return checkDueRaisedOn(env.s, env.f, id)
}

func checkDueRaisedOn(s *Service, f *fakeHub, id string) bool {
	if slices.Contains(pendingKinds(s, id), sigCheckDue) {
		return true
	}
	b := &s.supervise
	b.mu.Lock()
	_, sent := b.Sent[superviseSignal{Todo: id, Kind: sigCheckDue}.id()]
	b.mu.Unlock()
	return sent || slices.ContainsFunc(f.noticesTo("conv1"), func(text string) bool {
		return strings.Contains(text, id) && strings.Contains(text, sigCheckDue)
	})
}

// checkArmedFromStart fails t unless to-do id's first check is supervision.FirstCheckIn after a start between before and
// after, with no liveness carried over from the wait.
func checkArmedFromStart(t *testing.T, s *Service, id string, before, after time.Time) Supervision {
	t.Helper()
	v := todoNow(s, id).Supervision
	at := v.NextCheckAt
	if at == nil || at.Before(before.Add(supervision.FirstCheckIn-time.Second)) || at.After(after.Add(supervision.FirstCheckIn+time.Second)) {
		t.Fatalf("first check = %v, want %s after the start (%s..%s)", at, supervision.FirstCheckIn, before, after)
	}
	if v.Control.Liveness != nil {
		t.Fatalf("the started check kept the wait's liveness: %+v", v.Control.Liveness)
	}
	return *v
}

func TestQueuedAfterTaskDoesNotWakeItsSupervisorWhilePrerequisitesRun(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *db.DB) {
		ctx := t.Context()
		_, dependent, _ := queuedAfterTask(t, env)
		for round := range 3 { // every time it falls due again while the prerequisite still runs
			now := time.Now()
			dueNow(t, env.s, dependent.ID, now)
			env.s.superviseWatch(ctx, now)
			requestTestIdle(t, env.s)
			if checkDueRaised(env, dependent.ID) {
				t.Fatalf("round %d: check_due raised for a start still waiting for its prerequisites", round)
			}
			cur := todoNow(env.s, dependent.ID)
			if at := cur.Supervision.NextCheckAt; at == nil || at.Before(now.Add(supervision.FirstCheckIn-time.Second)) {
				t.Fatalf("round %d: check not moved on while waiting: %v", round, at)
			}
			if len(cur.Agents) != 0 {
				t.Fatalf("round %d: the dependent started before its prerequisite: %+v", round, cur.Agents)
			}
		}

		// A check_due raised before the wait was seen (an older hub, a restart) is retired at delivery, not sent.
		now := time.Now()
		dueNow(t, env.s, dependent.ID, now)
		cur := todoNow(env.s, dependent.ID)
		stale := superviseSignal{Todo: cur.ID, Kind: sigCheckDue, Key: supervisionCheckKey(cur.Supervision, cur), At: now, Epoch: cur.Supervision.Epoch(cur)}
		if _, ok := env.s.digestEntry(ctx, stale, ""); ok {
			t.Fatal("a stale check_due of a waiting start was delivered")
		}
		if at := todoNow(env.s, dependent.ID).Supervision.NextCheckAt; at == nil || !at.After(now) {
			t.Fatalf("delivery did not move the waiting check on: %v", at)
		}
	})
}

func TestQueuedAfterTaskChecksFromItsStartOncePrerequisitesFinish(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *db.DB) {
		ctx := t.Context()
		prereq, dependent, _ := queuedAfterTask(t, env)
		dueNow(t, env.s, dependent.ID, time.Now()) // it waited past the plan's first check
		before := time.Now()
		if closed, err := env.s.autoDoneTodo(ctx, prereq.ID, "Completed", time.Now()); err != nil || !closed {
			t.Fatalf("complete prerequisite: %t, %v", closed, err)
		}
		requestTestIdle(t, env.s)
		after := time.Now()
		cur := todoNow(env.s, dependent.ID)
		if len(cur.Agents) != 1 {
			t.Fatalf("the dependent did not start after its prerequisite: %+v", cur)
		}
		at := checkArmedFromStart(t, env.s, dependent.ID, before, after).NextCheckAt
		if env.s.awaitingPrerequisites(ctx, cur) {
			t.Fatal("a started task still counts as waiting for its prerequisites")
		}
		env.s.superviseWatch(ctx, time.Now())
		if checkDueRaised(env, dependent.ID) {
			t.Fatal("the started task's supervisor was woken before its first check")
		}
		env.s.superviseWatch(ctx, at.Add(time.Second)) // supervision runs as for any task from here
		if !checkDueRaised(env, dependent.ID) && todoNow(env.s, dependent.ID).Supervision.NextCheckAt.Equal(*at) {
			t.Fatal("the started task's first check neither fell due nor went through the liveness check")
		}
	})
}

func TestQueuedAfterTaskWakesItsSupervisorWhenAPrerequisiteCannotFinish(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(t *testing.T, env *todoEnv, id string)
	}{
		{"cancelled", func(t *testing.T, env *todoEnv, id string) {
			if closed, err := env.s.closeTodo(t.Context(), id, reviewClose(false, "Cancelled"), nil); err != nil || !closed {
				t.Fatalf("cancel: %t, %v", closed, err)
			}
		}},
		{"failed start", func(t *testing.T, env *todoEnv, id string) {
			if err := env.s.failTodo(t.Context(), id, "the launcher refused"); err != nil {
				t.Fatal(err)
			}
		}},
		{"deleted", func(t *testing.T, env *todoEnv, id string) {
			env.must(http.MethodDelete, "/api/v1/todos/"+id, "")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			todoStores(t, func(t *testing.T, env *todoEnv, _ *db.DB) {
				ctx := t.Context()
				prereq, dependent, _ := queuedAfterTask(t, env)
				now := time.Now()
				dueNow(t, env.s, dependent.ID, now)
				env.s.superviseWatch(ctx, now)
				if checkDueRaised(env, dependent.ID) {
					t.Fatal("check_due raised while the prerequisite still ran")
				}
				c.end(t, env, prereq.ID)
				requestTestIdle(t, env.s)
				now = time.Now()
				dueNow(t, env.s, dependent.ID, now)
				env.s.superviseWatch(ctx, now)
				requestTestIdle(t, env.s)
				if !checkDueRaised(env, dependent.ID) {
					t.Fatalf("a start that can no longer go ahead did not wake its supervisor: pending %v", pendingKinds(env.s, dependent.ID))
				}
				if cur := todoNow(env.s, dependent.ID); len(cur.Agents) != 0 || cur.DoneAt != nil {
					t.Fatalf("the blocked dependent started or closed by itself: %+v", cur)
				}
			})
		})
	}
}

func checkDueEntries(id string) []prompts.SuperviseEntry {
	return []prompts.SuperviseEntry{{ID: id, Title: "Package", Kind: sigCheckDue}}
}

func specNoticeTo(s *Service, to, id string) bool {
	return strings.Contains(s.renderQueuedDigest(context.Background(), to, checkDueEntries(id)), "Specification updated")
}

func TestSupervisorsOwnSpecEditIsNoNewsToIt(t *testing.T) {
	for _, mode := range []string{"memory", "store"} {
		t.Run(mode, func(t *testing.T) {
			var database *db.DB
			var store Store
			if mode == "store" {
				database = todoTestDB(t)
				store = database
			}
			s, f, todo := newSupervisedServiceOn(t, store)
			holdDigests(s)
			ctx := t.Context()
			// conv1 is the main conversation and the task's supervisor: it narrows the criteria, then the notes.
			if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{
				"id": todo.ID, "done_when": []string{"the crash no longer reproduces"}, "effects": []string{}, "why": "the owner narrowed the goal",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": todo.ID, "notes": "Only the iPad layout."}); err != nil {
				t.Fatal(err)
			}
			v := todoNow(s, todo.ID).Supervision
			if v.SpecRev != 2 || v.SeenSpecRev != 0 || v.Control.OwnSpecRev != 2 {
				t.Fatalf("own revisions: rev %d, seen %d, own %d", v.SpecRev, v.SeenSpecRev, v.Control.OwnSpecRev)
			}
			if specNoticeTo(s, "conv1", todo.ID) {
				t.Fatal("the supervisor was told about its own specification edit")
			}
			if kinds := s.runTargets([]superviseSignal{{Todo: todo.ID, Kind: sigCheckDue}}, "conv1")[todo.ID]; slices.Contains(kinds, "spec_updated") {
				t.Fatalf("its own edit counted as a spec update: %v", kinds)
			}
			// Its review still reads the current specification first (the review guard is unchanged).
			if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1)); err == nil || !strings.Contains(err.Error(), "Call todo_get") {
				t.Fatalf("the review guard no longer asks for the current specification: %v", err)
			}
			if database != nil { // what it wrote itself stays no news after a restart
				s = newServiceOn(t, f, database)
				holdDigests(s)
				if specNoticeTo(s, "conv1", todo.ID) {
					t.Fatal("its own edit became news after a restart")
				}
			}

			// Someone else (the owner in the app) changes the notes: news, and still news after conv1 edits on top.
			other := "Also the iPhone layout."
			if _, err := s.editTodo(ctx, todo.ID, db.TodoEdit{Notes: &other}); err != nil {
				t.Fatal(err)
			}
			if got := s.renderQueuedDigest(ctx, "conv1", checkDueEntries(todo.ID)); !strings.Contains(got, "Specification updated (rev 0 → 3)") {
				t.Fatalf("another writer's edit was not news:\n%s", got)
			}
			if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{
				"id": todo.ID, "done_when": []string{"the crash no longer reproduces on either device"}, "effects": []string{}, "why": "cover both layouts",
			}); err != nil {
				t.Fatal(err)
			}
			if got := s.renderQueuedDigest(ctx, "conv1", checkDueEntries(todo.ID)); !strings.Contains(got, "Specification updated (rev 0 → 4)") {
				t.Fatalf("an own edit on top of an unread one swallowed it:\n%s", got)
			}
			if _, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID})); err != nil {
				t.Fatal(err)
			}
			if specNoticeTo(s, "conv1", todo.ID) {
				t.Fatal("a read revision stayed news")
			}
		})
	}
}

func TestMainsSpecEditIsNewsToTheTasksSupervisorAgent(t *testing.T) {
	s, _, todo, lead := supervisedLongIDs(t)
	holdDigests(s)
	reviewer := leaderRef(lead.MachineID, lead.SessionID)
	if todoNow(s, todo.ID).Supervision.Supervisor != reviewer {
		t.Fatalf("the task is not supervised by its supervisor Agent: %+v", todoNow(s, todo.ID).Supervision)
	}
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{
		"id": todo.ID, "done_when": []string{"the crash no longer reproduces"}, "effects": []string{}, "why": "the screenshots are no longer needed",
	}); err != nil {
		t.Fatal(err)
	}
	if v := todoNow(s, todo.ID).Supervision; v.SpecRev != 1 || v.Control.OwnSpecRev != 0 {
		t.Fatalf("main's edit counted as the supervisor's own: rev %d, own %d", v.SpecRev, v.Control.OwnSpecRev)
	}
	if !specNoticeTo(s, reviewer, todo.ID) {
		t.Fatal("the supervisor Agent was not told that main changed its task's specification")
	}
	if specNoticeTo(s, "conv1", todo.ID) {
		t.Fatal("main was told about its own edit of a task it does not supervise")
	}
}

// workspaceQueuedAfter plans a to-do after one open prerequisite, in a checkout another to-do holds: the prerequisite
// itself (prereqHolds) or a to-do unrelated to it. Its start waits in the workspace queue, not the prerequisite queue.
func workspaceQueuedAfter(t *testing.T, prereqHolds bool) (s *Service, f *fakeHub, prereq, dependent Todo) {
	t.Helper()
	s, f = workspaceQueueService(t, nil)
	holdDigests(s)
	ctx := t.Context()
	root, err := s.createTodo(ctx, "Release", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	partOf := root.ID
	if prereq, err = s.createTodo(ctx, "Backend", "", "conv1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, prereq.ID, db.TodoEdit{PartOf: &partOf}); err != nil {
		t.Fatal(err)
	}
	holder := prereq
	if !prereqHolds {
		if holder, err = s.createTodo(ctx, "Unrelated cleanup", "", "conv1", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.linkTodoAgent(ctx, holder.ID, "box", "holder-sess", holder.Title, "/code/app", ""); err != nil {
		t.Fatal(err)
	}
	_, plan := planWorkspaceQueueTask(t, s, "conv1", map[string]any{
		"title": "Package", "prompt": "Package the backend", "part_of": root.ID, "after": []string{prereq.ID},
	})
	waitWorkspaceStarts(t, s, f, 0)
	loaded, err := s.loadPlan(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if q := loaded.Tasks[0].Queue; q == nil || q.Key != workspaceQueueKey || q.Claimed {
		t.Fatalf("the dependent does not wait in its workspace's queue: %+v", q)
	}
	dependent = todoNow(s, loaded.Tasks[0].TodoID)
	if dependent.Supervision == nil || dependent.Supervision.NextCheckAt == nil || len(dependent.Agents) != 0 {
		t.Fatalf("the queued dependent is not supervised with a first check: %+v", dependent)
	}
	return s, f, prereq, dependent
}

func TestWorkspaceQueuedAfterTaskStaysQuietAndChecksFromItsStart(t *testing.T) {
	s, f, prereq, dependent := workspaceQueuedAfter(t, true)
	ctx := t.Context()
	now := time.Now()
	dueNow(t, s, dependent.ID, now)
	s.superviseWatch(ctx, now)
	waitWorkspaceStarts(t, s, f, 0)
	if checkDueRaisedOn(s, f, dependent.ID) {
		t.Fatal("check_due raised for a workspace-queued start whose prerequisite still runs")
	}
	if at := todoNow(s, dependent.ID).Supervision.NextCheckAt; at == nil || !at.After(now) {
		t.Fatalf("the waiting check was not moved on: %v", at)
	}
	dueNow(t, s, dependent.ID, time.Now()) // it waited past the plan's first check
	before := time.Now()
	if ok, err := s.closeTodo(ctx, prereq.ID, reviewClose(true, "Accepted Backend"), nil); err != nil || !ok {
		t.Fatalf("accept prerequisite: %t, %v", ok, err)
	}
	waitWorkspaceStarts(t, s, f, 1)
	waitFor(t, "the dependent's Agent", func() bool { return len(todoNow(s, dependent.ID).Agents) == 1 })
	checkArmedFromStart(t, s, dependent.ID, before, time.Now())
	s.superviseWatch(ctx, time.Now())
	if checkDueRaisedOn(s, f, dependent.ID) {
		t.Fatal("the started task's supervisor was woken before its first check")
	}
}

func TestWorkspaceQueuedAfterTaskWakesItsSupervisorWhenItCannotStart(t *testing.T) {
	for _, c := range []struct {
		name        string
		prereqHolds bool
		end         func(t *testing.T, s *Service, prereq Todo)
	}{
		{"its prerequisite is cancelled", true, func(t *testing.T, s *Service, prereq Todo) {
			if ok, err := s.closeTodo(t.Context(), prereq.ID, reviewClose(false, "Cancelled"), nil); err != nil || !ok {
				t.Fatalf("cancel prerequisite: %t, %v", ok, err)
			}
		}},
		{"an unrelated task still holds the checkout", false, func(t *testing.T, s *Service, prereq Todo) {
			done := true
			if _, err := s.editTodo(t.Context(), prereq.ID, db.TodoEdit{Done: &done}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f, prereq, dependent := workspaceQueuedAfter(t, c.prereqHolds)
			ctx := t.Context()
			c.end(t, s, prereq)
			waitWorkspaceStarts(t, s, f, 0)
			now := time.Now()
			dueNow(t, s, dependent.ID, now)
			s.superviseWatch(ctx, now)
			waitWorkspaceStarts(t, s, f, 0)
			if !checkDueRaisedOn(s, f, dependent.ID) {
				t.Fatalf("a workspace-queued start that cannot go ahead did not wake its supervisor: pending %v", pendingKinds(s, dependent.ID))
			}
			if cur := todoNow(s, dependent.ID); len(cur.Agents) != 0 {
				t.Fatalf("the blocked dependent started: %+v", cur.Agents)
			}
		})
	}
}

func TestStartEndsAPlainWaitButKeepsAnExternalWait(t *testing.T) {
	for _, c := range []struct {
		name  string
		park  func(t *testing.T, s *Service, id string)
		ended bool
	}{
		{"task_review wait in 30m", func(t *testing.T, s *Service, id string) {
			if out, err := reviewErr(s, id, map[string]any{"wait": map[string]any{"in": "30m"}}); err != nil {
				t.Fatalf("task_review wait: %q, %v", out, err)
			}
		}, true},
		{"a wait for an external event", func(t *testing.T, s *Service, id string) {
			seedLegacyPark(t, s, id, "The upstream release has to ship first", parkExternalEvent, "3d")
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := newTodoEnv(t, nil)
			ctx := t.Context()
			prereq, dependent, _ := queuedAfterTask(t, env)
			c.park(t, env.s, dependent.ID)
			parked := todoNow(env.s, dependent.ID).Supervision
			if p := parked.Parking(); p == nil || supervision.DatePark(p, parkDate) != c.ended {
				t.Fatalf("parking = %+v, want a plain date park %t", p, c.ended)
			}
			before := time.Now()
			if closed, err := env.s.autoDoneTodo(ctx, prereq.ID, "Completed", time.Now()); err != nil || !closed {
				t.Fatalf("complete prerequisite: %t, %v", closed, err)
			}
			requestTestIdle(t, env.s)
			cur := todoNow(env.s, dependent.ID)
			if len(cur.Agents) != 1 {
				t.Fatalf("the dependent did not start after its prerequisite: %+v", cur)
			}
			if !c.ended {
				if cur.Supervision.Parking() == nil || !supervision.Quiescent(cur.Supervision.ControlPhaseFor(cur)) ||
					!cur.Supervision.NextCheckAt.Equal(*parked.NextCheckAt) {
					t.Fatalf("the start ended a wait for an external event: %+v", cur.Supervision)
				}
				return
			}
			v := checkArmedFromStart(t, env.s, dependent.ID, before, time.Now())
			if v.State == reviewParked || v.Parking() != nil || supervision.Quiescent(v.ControlPhaseFor(cur)) {
				t.Fatalf("the start left the task parked: state %q, phase %q", v.State, v.ControlPhaseFor(cur))
			}
			if r := v.Reviews[len(v.Reviews)-1]; r.Verdict != reviewParked || r.ParkEndedAt.IsZero() {
				t.Fatalf("the ended parking has no end recorded: %+v", r)
			}
		})
	}
}

func TestAwaitingPrerequisitesIgnoresTheSupervisorAgentsRow(t *testing.T) {
	env := newTodoEnv(t, nil)
	ctx := t.Context()
	_, dependent, _ := queuedAfterTask(t, env)
	withSupervisor := dependent // a supervisor Agent attached to the waiting start supervises it directly
	ledger := *dependent.Supervision
	ledger.Supervisor = leaderRef("server", "lead-1")
	withSupervisor.Supervision = &ledger
	withSupervisor.Agents = append(slices.Clone(dependent.Agents), TodoAgent{MachineID: "server", SessionID: "lead-1", Source: sourceLeader})
	if !isTodoSupervisorRow(withSupervisor, withSupervisor.Agents[len(withSupervisor.Agents)-1]) {
		t.Fatal("the fixture row is not the to-do's supervisor row")
	}
	if !env.s.awaitingPrerequisites(ctx, withSupervisor) {
		t.Fatal("a supervisor Agent's row counted as the start's worker")
	}
	withWorker := dependent
	withWorker.Agents = append(slices.Clone(dependent.Agents), TodoAgent{MachineID: "server", SessionID: "worker-1", Source: "manual"})
	if env.s.awaitingPrerequisites(ctx, withWorker) {
		t.Fatal("a to-do with a working Agent still counts as waiting")
	}
}
