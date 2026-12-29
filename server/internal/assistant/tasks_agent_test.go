package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/rpc"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// giveTask gives Agent sid of box a task as conversation self does, with task_plan's agent, and waits until its start is
// over. task holds further fields of the task, and part_of of the plan.
func giveTask(t *testing.T, s *Service, self, sid, text string, task map[string]any) (string, error) {
	t.Helper()
	full := map[string]any{"title": "Follow up", "prompt": text, "machine": "box", "agent": sid}
	maps.Copy(full, task)
	args := map[string]any{"tasks": []map[string]any{full}}
	if parent, ok := full["part_of"]; ok {
		args["part_of"] = parent
		delete(full, "part_of")
	}
	res, err := runJSON(t, s, self, "task_plan", args)
	if err == nil {
		requestTestIdle(t, s)
	}
	return res, err
}

// didTask puts a finished to-do of conv1 that Agent sid of box did into the book, done ago before now.
func didTask(s *Service, id, title, notes, sid string, ago time.Duration) Todo {
	at := time.Now().UTC().Add(-ago)
	todo := Todo{ID: id, Title: title, Notes: notes, Origin: "conv1", CreatedAt: at.Add(-time.Hour), UpdatedAt: at, DoneAt: &at, DoneBy: managerstore.DoneByReview,
		Agents: []TodoAgent{{MachineID: "box", SessionID: sid, Title: title, Agent: "claude", Source: "manual", LinkedAt: at.Add(-time.Hour)}}}
	putTodo(s, todo)
	return todo
}

func offered(t *testing.T, s *Service, task map[string]any) (string, proto.ToolResult) {
	t.Helper()
	res, err := runResult(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{task}})
	if err == nil {
		requestTestIdle(t, s)
		return "", res
	}
	return err.Error(), res
}

const alarmTodo, reviewTodo = "todo_00000000000000a1", "todo_00000000000000b1"

func liveCheck() map[string]any {
	return map[string]any{"title": "Check the live gateway", "prompt": "Is alarm 442278051 quiet?", "machine": "box", "cwd": "/code/app"}
}

// A task whose subject a free Agent knows starts nobody: the caller is shown that Agent and chooses. Nothing is written.
func TestTaskPlanShowsWhoKnowsTheSubjectBeforeItStartsAnyone(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("know0001"), boxAgent("other001"))
	didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	didTask(s, "todo_00000000000000a2", "Sort the photos", "By year.", "other001", time.Hour)

	text, res := offered(t, s, liveCheck())
	for _, want := range []string{"Nothing started.", "“Check the live gateway”", "free Agent know0001 on box", "It did “Remove the noisy alarm” (" + alarmTodo + "); both name 442278051.",
		`"new: <why>"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("offer lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "other001") || len(f.starts) != 0 || len(sentToAgent(f)) != 0 || todoCount(s) != 2 || len(s.tasks.plans) != 0 {
		t.Fatalf("something started or was written:\n%s", text)
	}
	if r := workReceipt(t, "task_plan", res); r.ErrorCode != proto.WorkErrorAgentOffered || r.Reason == "" || r.PlanID != "" {
		t.Fatalf("receipt: %+v", r)
	}

	// The Agent that did the to-do goes on: told that this is a new task, and nobody starts.
	named := liveCheck()
	named["agent"], named["done_when"] = alarmTodo, []string{"The alarm is quiet"}
	text, res = offered(t, s, named)
	sent := sentToAgent(f)
	if text != "" || len(f.starts) != 0 || len(sent) != 1 {
		t.Fatalf("named Agent: %q, starts %d, sent %q", text, len(f.starts), sent)
	}
	todo := mustTodo(t, s, "Check the live gateway")
	for _, want := range []string{"(Persona: new task " + todo.ID + ". " + alarmTodo + " is closed.", "read again what you rely on. Work in /code/app.)", "\n\nIs alarm 442278051 quiet?\n\n",
		prompts.RenderTaskDoneWhen([]string{"The alarm is quiet"})} {
		if !strings.Contains(sent[0], want) {
			t.Fatalf("the Agent was not told %q:\n%s", want, sent[0])
		}
	}
	if a, ok := workerAgent(todo); !ok || a.SessionID != "know0001" || !a.Active() || a.Cwd != "/code/app" || supervisorOf(todo) != "conv1" {
		t.Fatalf("to-do: %+v", todo)
	}
	if out := resultText(res); !strings.Contains(out, "Agent know0001 takes it.") {
		t.Fatalf("receipt:\n%s", out)
	}
}

// The caller may want a new Agent all the same, and says why: the reason stays with the task, and the new Agent is
// pointed to the earlier to-do.
func TestANewAgentOnAKnownSubjectCarriesTheReasonAndTheRecord(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("know0001"))
	didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	task := liveCheck()
	for _, blank := range []string{"new", "new:", "new:  "} {
		task["agent"] = blank
		if text, _ := offered(t, s, task); !strings.Contains(text, "say why it takes a new Agent") {
			t.Fatalf("agent %q: %q", blank, text)
		}
	}
	task["agent"] = "new: parallel"
	if text, res := offered(t, s, task); text != "" || !strings.Contains(resultText(res), "Its brief points to "+alarmTodo) {
		t.Fatalf("refused: %q %s", text, resultText(res))
	}
	if len(f.starts) != 1 || len(sentToAgent(f)) != 0 {
		t.Fatalf("starts %d", len(f.starts))
	}
	if prompt, _ := f.starts[0]["prompt"].(string); !strings.Contains(prompt, alarmTodo+" “Remove the noisy alarm” was about the same subject") {
		t.Fatalf("brief:\n%s", prompt)
	}
	for _, p := range s.tasks.plans {
		if got := p.Tasks[0]; got.NewAgent != "parallel" || got.Follows != alarmTodo || got.Agent != nil {
			t.Fatalf("plan task: %+v", got)
		}
	}
}

// Who is not free, or is not what the task would run on, is not offered; a new Agent then starts at once, pointed to the
// record where the subject is known.
func TestOnlyAFreeAgentOnTheSameComputerAndModelIsOffered(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(c *proto.Session)
		ago     time.Duration
		busy    bool
		follows bool
	}{
		"on another model":        {change: func(c *proto.Session) { c.Launcher, c.Model = "other", "other-1" }, follows: true},
		"at work on another task": {busy: true, follows: true},
		"stopped by the owner":    {change: func(c *proto.Session) { *c = endedBoxAgent(c.SessionID, proto.StopUser, true) }, follows: true},
		"asking the owner":        {change: func(c *proto.Session) { c.AwaitsReply = true }, follows: true},
		"free for over a day":     {ago: 25 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newQuietService(t)
			c := boxAgent("know0001")
			c.Launcher = "claude"
			if tc.change != nil {
				tc.change(&c)
			}
			f.setSessions("box", c)
			didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", c.SessionID, max(tc.ago, time.Hour))
			if tc.busy {
				putTodo(s, Todo{ID: "todo_00000000000000c1", Title: "Sort the photos", Origin: "conv1", Agents: []TodoAgent{{MachineID: "box", SessionID: c.SessionID}}})
			}
			text, res := offered(t, s, liveCheck())
			if text != "" || len(f.starts) != 1 {
				t.Fatalf("offered or not started: %q", text)
			}
			if got := strings.Contains(resultText(res), "Its brief points to "+alarmTodo); got != tc.follows {
				t.Fatalf("points to the record: %v\n%s", got, resultText(res))
			}
		})
	}
}

// An offer names a to-do by whose ID the planner gets that very Agent: of two that worked on one after the other, the one
// that finished it.
func TestAnOfferLeadsToTheAgentItShows(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("first001"), boxAgent("last0001"))
	todo := didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "first001", time.Hour)
	released := todo.DoneAt.Add(-time.Minute)
	todo.Agents[0].ReleasedAt = &released
	todo.Agents = append(todo.Agents, TodoAgent{MachineID: "box", SessionID: "last0001", Title: todo.Title, Agent: "claude", Source: "manual", LinkedAt: released})
	putTodo(s, todo)
	text, _ := offered(t, s, liveCheck())
	if !strings.Contains(text, "free Agent last0001") || strings.Contains(text, "first001") {
		t.Fatalf("offered:\n%s", text)
	}
	task := liveCheck()
	task["agent"] = alarmTodo
	if text, _ := offered(t, s, task); text != "" || onlyPlanOf(t, s, "Check the live gateway").Agent.Session != "last0001" {
		t.Fatalf("%s, %+v", text, onlyPlanOf(t, s, "Check the live gateway").Agent)
	}
	verify := liveCheck()
	verify["title"], verify["phase"], verify["agent"] = "Verify the fix of alarm 442278051", effectgate.PhaseVerify, "first001"
	if text, _ := offered(t, s, verify); !strings.Contains(text, "which this task verifies") {
		t.Fatalf("one that worked on it first may verify it: %q", text)
	}
}

// One task of a batch that somebody knows holds the whole batch; with the choice made it goes, the other task to a new Agent.
func TestOneKnownSubjectHoldsTheWholeBatch(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("know0001"))
	didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	other := map[string]any{"title": "Write the release notes", "prompt": "For version 12.", "machine": "box", "cwd": "/code/app"}
	known := liveCheck()
	args := map[string]any{"tasks": []map[string]any{other, known}}
	if _, err := runJSON(t, s, "conv1", "task_plan", args); err == nil || strings.Contains(err.Error(), "release notes") || len(f.starts) != 0 {
		t.Fatalf("the batch: %v, %d starts", err, len(f.starts))
	}
	known["agent"] = alarmTodo
	if _, err := runJSON(t, s, "conv1", "task_plan", args); err != nil {
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	if len(f.starts) != 1 || len(sentToAgent(f)) != 1 {
		t.Fatalf("%d starts, sent %q", len(f.starts), sentToAgent(f))
	}
}

// A review marked verify never goes to the author: it is not offered and refused by name. The reviewer of the last round
// is offered for the next one, and a new Agent for the final commit starts with no word of the earlier rounds.
func TestReviewRoundsGoToTheSameReviewerNeverToTheAuthor(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("author01"), boxAgent("review01"))
	didTask(s, alarmTodo, "Repair the parser", "See !391.", "author01", 2*time.Hour)
	round := didTask(s, reviewTodo, "Review of the parser, round 1", "Review !391.", "review01", time.Hour)
	round.PlanID = saveStoredPlan(t, s, "conv1", PlanTask{Title: round.Title, TodoID: round.ID, Machine: "box", Phase: effectgate.PhaseVerify})
	putTodo(s, round)

	next := map[string]any{"title": "Check the fixes", "prompt": "Round 2 of !391: " + alarmTodo, "machine": "box", "cwd": "/code/app", "phase": "verify"}
	text, _ := offered(t, s, next)
	if !strings.Contains(text, "free Agent review01") || strings.Contains(text, "author01") {
		t.Fatalf("the next round:\n%s", text)
	}
	next["agent"] = alarmTodo
	if text, _ := offered(t, s, next); !strings.Contains(text, "author01 is the author of "+alarmTodo) || !strings.Contains(text, "the reviewer of the last round") {
		t.Fatalf("the author by name: %q", text)
	}
	open := onBoxTask(t, s, "author01", "conv1", false, "It is done") // work that is still open has an author too
	next["agent"], next["prompt"] = "author01", "Check "+open.ID
	if text, _ := offered(t, s, next); !strings.Contains(text, "author01 is the author of "+open.ID) {
		t.Fatalf("the author of open work: %q", text)
	}
	closeTodoNow(t, s, open.ID)
	both := []map[string]any{{"title": "Rename the package", "prompt": "Rename it.", "machine": "box", "agent": "author01"},
		{"title": "Look at the rename", "prompt": "Is it whole?", "machine": "box", "agent": "author01", "phase": "verify", "after": []string{"#1"}}}
	if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": both}); err == nil || !strings.Contains(err.Error(), "author01 is the author of #1") || len(sentToAgent(f)) != 0 {
		t.Fatalf("the author in the same plan: %v", err)
	}
	next["agent"], next["prompt"] = reviewTodo, "Round 2 of !391: "+alarmTodo
	if text, _ := offered(t, s, next); text != "" || len(sentToAgent(f)) != 1 || len(f.starts) != 0 {
		t.Fatalf("the reviewer by name: %q, sent %q", text, sentToAgent(f))
	}
	closeTodoNow(t, s, mustTodo(t, s, "Check the fixes").ID)
	last := map[string]any{"title": "Final review", "prompt": "The merged state of !391", "machine": "box", "cwd": "/code/app", "phase": "verify", "agent": "new: final review"}
	if text, res := offered(t, s, last); text != "" || len(f.starts) != 1 || strings.Contains(f.starts[0]["prompt"].(string), "was about the same subject") ||
		strings.Contains(resultText(res), "points to") {
		t.Fatalf("the final review: %q %s", text, resultText(res))
	}
}

// What cannot be meant is refused before anything is written, with what to do instead.
func TestAnAgentThatCannotBeNamedIsRefusedWithTheWayOut(t *testing.T) {
	s, f := newQuietService(t)
	known, viewed := boxAgent("know0001"), boxAgent("viewed01")
	known.Launcher, known.Model, known.Effort = "claude", "example-5[1m]", "high"
	viewed.SourceKind, viewed.Capabilities, viewed.ReadOnlyReason = "codex_history", &proto.SessionCapabilities{Read: true}, "read only"
	f.setSessions("box", known, viewed, boxAgent("theirs01"), boxAgent("owners01"))
	onBoxTask(t, s, "theirs01", "conv2", false, "criteria")
	onBoxTask(t, s, "owners01", "", false)
	before := taskLedger(t, s, "conv1")
	for name, tc := range map[string]struct {
		task map[string]any
		want string
	}{
		"an unknown to-do":              {map[string]any{"agent": "todo_00000000000000ff"}, "there is no to-do"},
		"an unknown session":            {map[string]any{"agent": "nobody01"}, "nobody01"},
		"a view-only Agent":             {map[string]any{"agent": "viewed01"}, "view-only: read only"},
		"another conversation's Agent":  {map[string]any{"agent": "theirs01"}, "another conversation"},
		"an Agent on the owner's to-do": {map[string]any{"agent": "owners01"}, "the user's own todo"},
		"another computer":              {map[string]any{"agent": "know0001", "machine": "server"}, "is on box, not server"},
		"another model":                 {map[string]any{"agent": "know0001", "model": "other-1"}, "keeps it; omit tier, model, effort"},
		"another effort":                {map[string]any{"agent": "know0001", "effort": "low"}, "keeps it; omit tier, model, effort"},
		"a role it does not have":       {map[string]any{"agent": "know0001", "role": "reviewer"}, "does not have the role reviewer"},
		"another context size":          {map[string]any{"agent": "know0001", "context_policy": map[string]any{"auto_compact_tokens": 100000}}, "keeps it; omit tier, model, effort"},
	} {
		if _, err := giveTask(t, s, "conv1", "", "go on", tc.task); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Nothing was written") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(sentToAgent(f)) != 0 || taskLedger(t, s, "conv1") != before {
		t.Fatal("a refused plan left something behind")
	}
	if _, err := giveTask(t, s, "conv1", "know0001", "go on", map[string]any{"model": "example-5", "effort": "high"}); err != nil { // what it runs on is no conflict
		t.Fatal(err)
	}
	if plan := onlyPlanOf(t, s, "Follow up"); plan.Launcher != "claude" || plan.Model != "example-5[1m]" || plan.Agent == nil {
		t.Fatalf("plan task: %+v", plan)
	}
}

func onlyPlanOf(t *testing.T, s *Service, title string) PlanTask {
	t.Helper()
	todo := mustTodo(t, s, title)
	plan, i, err := s.currentPlanAssignment(t.Context(), todo)
	if err != nil {
		t.Fatal(err)
	}
	return plan.Tasks[i]
}

// Tasks for an Agent at work wait behind its open one, first planned first served, and go by themselves: once a to-do
// closes for whatever reason, and after a restart. A closed one is never sent.
func TestTasksForABusyAgentWaitTheirTurn(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.known["conv1"] = true
		f.setSessions("box", boxAgent("work0001"))
		first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
		wait := func(title, behind string) Todo {
			t.Helper()
			res, err := giveTask(t, s, "conv1", "work0001", "please "+title, map[string]any{"title": title, "done_when": []string{title + " is verified"}})
			if err != nil || !strings.Contains(res, "Agent work0001 takes it after that.") || !strings.Contains(res, "waiting_on: "+behind) {
				t.Fatalf("%s: %v\n%s", title, err, res)
			}
			return mustTodo(t, s, title)
		}
		second := wait("Update the schema", first.ID)
		dropped := wait("Rename the flag", second.ID)
		third := wait("Publish the notes", dropped.ID)
		if len(sentToAgent(f)) != 0 {
			t.Fatalf("a waiting task was sent: %q", sentToAgent(f))
		}
		if q := onlyPlanOf(t, s, "Update the schema").Queue; q == nil || !strings.Contains(q.Reason, first.Title) || !slices.Equal(q.Blockers, []string{first.ID}) {
			t.Fatalf("what its card says: %+v", q)
		}
		if !s.awaitingPrerequisites(t.Context(), second) {
			t.Fatal("a task that waits for its Agent has its check fall due")
		}
		closeTodoNow(t, s, dropped.ID)
		if err := s.failTodo(t.Context(), first.ID, "it could not be done"); err != nil { // not accepted: its Agent is free all the same
			t.Fatal(err)
		}
		pass := func(want ...string) {
			t.Helper()
			s.sweepAdmissionQueue(t.Context())
			requestTestIdle(t, s)
			var got []string
			for _, text := range sentToAgent(f) {
				got = append(got, strings.Split(text, "\n\n")[1])
			}
			if !slices.Equal(got, want) {
				t.Fatalf("sent %q, want %q", got, want)
			}
		}
		pass("please Update the schema")
		pass("please Update the schema") // the third waits for the second now
		if on, ok := s.openTodoOfAgent("box", "work0001"); !ok || on.ID != second.ID {
			t.Fatalf("the Agent works on %+v", on)
		}
		closeTodoNow(t, s, second.ID)
		pass("please Update the schema", "please Publish the notes")
		if on, _ := s.openTodoOfAgent("box", "work0001"); on.ID != third.ID || onlyPlanOf(t, s, "Publish the notes").Queue != nil {
			t.Fatalf("the Agent works on %+v", on)
		}
	})
}

// A task keeps its place while the computer of its Agent is away and goes by itself once that is back. Who planned it reads
// so in the answer, and hears of a long wait once.
func TestATaskWaitsWhileItsAgentsComputerIsAway(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("box", boxAgent("work0001"))
	freezeDigestTimers(t.Context(), s)
	away := func(is bool) {
		f.mu.Lock()
		f.down = map[string]bool{"box": is}
		f.mu.Unlock()
	}
	pass := func() {
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
	}
	away(true)
	res, err := giveTask(t, s, "conv1", "work0001", "go on", nil)
	if err != nil || !strings.Contains(res, "queued: box is offline") {
		t.Fatalf("%q %v", res, err)
	}
	todo := mustTodo(t, s, "Follow up")
	told := func() (superviseSignal, bool) {
		g, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]
		return g, ok
	}
	pass()
	if _, ok := told(); ok || sessionSends(f) != 0 || onlyPlanOf(t, s, "Follow up").Queue == nil {
		t.Fatalf("told %v, %d sends, plan %+v", ok, sessionSends(f), onlyPlanOf(t, s, "Follow up"))
	}
	plan, i, err := s.currentPlanAssignment(t.Context(), todo)
	if err == nil {
		err = s.patchPlanTask(t.Context(), plan.ID, i, func(p *PlanTask) { p.Queue.AwaySince = p.Queue.AwaySince.Add(-agentAwayAfter) })
	}
	if err != nil {
		t.Fatal(err)
	}
	pass()
	if g, ok := told(); !ok || g.To != "conv1" || !strings.Contains(g.Detail, "work0001") {
		t.Fatalf("after ten minutes: %+v %v", g, ok)
	}
	s.sendDigest(t.Context())
	pass()
	if g, again := told(); again {
		t.Fatalf("told twice: %+v", g)
	}
	away(false)
	pass()
	if sent := deliveredTo(f, "work0001"); len(sent) != 1 || !strings.Contains(sent[0], "go on") || onlyPlanOf(t, s, "Follow up").Queue != nil {
		t.Fatalf("back: %q, plan %+v", sent, onlyPlanOf(t, s, "Follow up"))
	}
}

// A task that cannot go yet for another reason keeps nobody from its Agent. Otherwise its prerequisite, given to the same
// Agent, would wait behind it for ever.
func TestATaskThatWaitsForAnotherKeepsNobodyFromItsAgent(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"))
		first, err := s.createTodo(t.Context(), "Draw the plan", "", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := giveTask(t, s, "conv1", "work0001", "build it", map[string]any{"title": "Build it", "after": []string{first.ID}}); err != nil {
			t.Fatal(err)
		}
		if _, err := giveTask(t, s, "conv1", "work0001", "draw it", map[string]any{"title": "Draw the plan", "todo_id": first.ID}); err != nil {
			t.Fatal(err)
		}
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
		if on, busy := s.openTodoOfAgent("box", "work0001"); !busy || on.ID != first.ID {
			t.Fatalf("the Agent is on %+v; the first task waits for %v", on, onlyPlanOf(t, s, "Draw the plan").Queue)
		}
		closeTodoNow(t, s, first.ID)
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
		if on, _ := s.openTodoOfAgent("box", "work0001"); on.Title != "Build it" || sessionSends(f) != 2 {
			t.Fatalf("after it closed the Agent is on %+v, %d sends", on, sessionSends(f))
		}
	})
}

// What a task for a named Agent waits for shows as for any other: a prerequisite that failed cannot be waited out.
func TestATaskForANamedAgentSaysThatItsPrerequisiteFailed(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "other001", "conv1", false, "It is done")
	for title, agent := range map[string]string{"Named": "work0001", "Fresh": "new: parallel"} {
		if _, err := giveTask(t, s, "conv1", agent, "build", map[string]any{"title": title, "cwd": "/code/app", "after": []string{first.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.failTodo(t.Context(), first.ID, "it could not start"); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, s)
	if named, fresh := onlyPlanOf(t, s, "Named").Queue.Reason, onlyPlanOf(t, s, "Fresh").Queue.Reason; named != fresh || !strings.Contains(named, "已取消、失败或缺失") {
		t.Fatalf("named %q, fresh %q", named, fresh)
	}
}

// A manager that ended between claiming a task's start and giving it to its Agent sent nothing: the task starts over, and
// what waits behind it for the same Agent is not held for good.
func TestAStartAnEndedManagerClaimedStartsOver(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"))
		busy := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
		for _, title := range []string{"Second", "Third"} {
			if _, err := giveTask(t, s, "conv1", "work0001", "do "+title, map[string]any{"title": title}); err != nil {
				t.Fatal(err)
			}
		}
		requestTestIdle(t, s)
		second := mustTodo(t, s, "Second")
		plan, i, err := s.currentPlanAssignment(t.Context(), second)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.patchPlanTask(t.Context(), plan.ID, i, func(p *PlanTask) { p.Queue.Claimed, p.Queue.ClaimedAt = true, time.Now().UTC() }); err != nil {
			t.Fatal(err)
		}
		// While this manager is still starting it, the claim is its own.
		started := s.tasks.launches.Track(second.ID)
		closeTodoNow(t, s, busy.ID)
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
		if sessionSends(f) != 0 {
			t.Fatal("a start under way began again")
		}
		started()
		for range 2 {
			s.sweepAdmissionQueue(t.Context())
			requestTestIdle(t, s)
		}
		if on, _ := s.openTodoOfAgent("box", "work0001"); on.ID != second.ID || sessionSends(f) != 1 {
			t.Fatalf("the Agent is on %q after %d sends", on.Title, sessionSends(f))
		}
		closeTodoNow(t, s, second.ID)
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
		if on, _ := s.openTodoOfAgent("box", "work0001"); on.Title != "Third" || sessionSends(f) != 2 {
			t.Fatalf("then it is on %q after %d sends", on.Title, sessionSends(f))
		}
	})
}

// An Agent that may have got its task and that the owner then took off the to-do is not put back, and the tasks behind go on.
func TestAnAgentTheOwnerTookOffIsNotPutBack(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"))
		failSends(f, nodeAfterWrite)
		if _, err := giveTask(t, s, "conv1", "work0001", "go on", nil); err != nil {
			t.Fatal(err)
		}
		failSends(f, nil)
		todo, sends := mustTodo(t, s, "Follow up"), sessionSends(f)
		if q := onlyPlanOf(t, s, "Follow up").Queue; q == nil || !q.Claimed || len(todoWorkingMembers(todo)) != 1 {
			t.Fatalf("after a send with no answer: queue %+v, to-do %+v", q, todo)
		}
		env.must("DELETE", "/api/v1/todos/"+todo.ID+"/agents/box/work0001", "")
		if _, err := giveTask(t, s, "conv1", "work0001", "something else", map[string]any{"title": "Next"}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			s.sweepAdmissionQueue(t.Context())
			requestTestIdle(t, s)
		}
		if on, _ := s.openTodoOfAgent("box", "work0001"); on.Title != "Next" || sessionSends(f) != sends+1 || len(todoWorkingMembers(todoNow(s, todo.ID))) != 0 {
			t.Fatalf("the Agent is on %q after %d sends; the first to-do has %+v", on.Title, sessionSends(f), todoNow(s, todo.ID).Agents)
		}
	})
}

// A closed to-do wakes the queue at once: its Agent may be free for the next task.
func TestAClosedToDoWakesTheTaskThatWaitsForItsAgent(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	if _, err := giveTask(t, s, "conv1", "work0001", "go on", nil); err != nil {
		t.Fatal(err)
	}
	for len(s.queueWake) > 0 {
		<-s.queueWake
	}
	closeTodoNow(t, s, first.ID)
	if len(s.queueWake) != 1 {
		t.Fatal("nothing wakes the queue when a to-do closes")
	}
}

// Tasks planned at once for one free Agent: one gets it, the others wait behind.
func TestConcurrentTasksForAFreeAgentTakeItOnce(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("box", boxAgent("work0001"))
	var plans sync.WaitGroup
	for i := range 4 {
		plans.Go(func() {
			if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{"title": fmt.Sprintf("%c task", 'A'+i), "prompt": "go", "machine": "box",
				"agent": "work0001", "done_when": []string{"done"}}}}); err != nil {
				t.Error(err)
			}
		})
	}
	plans.Wait()
	requestTestIdle(t, s)
	waiting := 0
	for i := range 4 {
		if onlyPlanOf(t, s, fmt.Sprintf("%c task", 'A'+i)).Queue != nil {
			waiting++
		}
	}
	if sent := sentToAgent(f); len(sent) != 1 || waiting != 3 {
		t.Fatalf("sent %q, %d waiting", sent, waiting)
	}
}

// A task that takes the to-do of an Agent at rest hands the named one the record; the Agent before stays free, and the
// to-do keeps its ID.
func TestANamedAgentTakesOverAToDoAtRest(t *testing.T) {
	for _, status := range []string{proto.StatusIdle, proto.StatusOffline} {
		for _, closed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s closed=%v", status, closed), func(t *testing.T) {
				s, f := newQuietServiceOn(t, todoTestDB(t))
				before := boxAgent("before01")
				before.Status, before.LastText = status, "Half of it works."
				f.setSessions("box", before, boxAgent("next0001"))
				todo := onBoxTask(t, s, "before01", "conv1", false, "It is published")
				onBoxTask(t, s, "next0001", "conv1", true, "It is written") // the next one comes from work it finished
				if closed {
					acceptTodo(t, s, todo.ID)
				}
				res, err := giveTask(t, s, "conv1", "next0001", "Finish it.", map[string]any{"todo_id": todo.ID, "done_when": []string{"It is published"}})
				if err != nil || !strings.Contains(res, "Agent next0001 takes it.") {
					t.Fatalf("%v\n%s", err, res)
				}
				cur := todoNow(s, todo.ID)
				if members := todoWorkingMembers(cur); cur.DoneAt != nil || len(members) != 1 || members[0].Session != "next0001" || todoCount(s) != 2 {
					t.Fatalf("after the takeover: %+v", cur)
				}
				if _, busy := s.openTodoOfAgent("box", "before01"); busy {
					t.Fatal("the Agent before is still on it")
				}
				if sent := sentToAgent(f); len(sent) != 1 || !strings.Contains(sent[0], "continue task "+todo.ID) || !strings.Contains(sent[0], "session before01") ||
					!strings.Contains(sent[0], "Half of it works.") || !strings.Contains(sent[0], "Finish it.") {
					t.Fatalf("what the new one was told: %q", sent)
				}
			})
		}
	}
}

// A takeover that waits for a busy Agent keeps its place in line. When the Agent it takes over from goes back to work
// meanwhile, it waits until that one rests again, and never leaves two of them on the to-do.
func TestATakeoverWaitsForBothAgents(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		rests, next := boxAgent("rest0001"), boxAgent("next0001")
		f.setSessions("box", rests, next)
		pass := func() {
			s.sweepAdmissionQueue(t.Context())
			requestTestIdle(t, s)
		}
		todo, busy := onBoxTask(t, s, "rest0001", "conv1", false, "It is done"), onBoxTask(t, s, "next0001", "conv1", false, "It is done")
		if _, err := giveTask(t, s, "conv1", "next0001", "take it over", map[string]any{"todo_id": todo.ID}); err != nil {
			t.Fatal(err)
		}
		if _, err := giveTask(t, s, "conv1", "next0001", "and this", map[string]any{"title": "Later"}); err != nil {
			t.Fatal(err)
		}
		if got := onlyPlanOf(t, s, "Later").Queue.Blockers; !slices.Equal(got, []string{todo.ID}) {
			t.Fatalf("the later task waits for %v, not behind the takeover %s", got, todo.ID)
		}
		rests.Status, rests.State = proto.StatusWorking, proto.StateWorking
		f.setSessions("box", rests, next)
		closeTodoNow(t, s, busy.ID)
		pass()
		if cur := todoNow(s, todo.ID); len(todoWorkingMembers(cur)) != 1 || cur.Agents[0].SessionID != "rest0001" || cur.StartError != "" || len(deliveredTo(f, "next0001")) != 0 {
			t.Fatalf("while the first one works: %+v, sent %q", cur, deliveredTo(f, "next0001"))
		}
		rests.Status, rests.State = proto.StatusIdle, proto.StateIdle
		f.setSessions("box", rests, next)
		pass()
		cur, sent := todoNow(s, todo.ID), deliveredTo(f, "next0001")
		if members := todoWorkingMembers(cur); len(members) != 1 || members[0].Session != "next0001" || len(sent) != 1 || !strings.Contains(sent[0], "take it over") {
			t.Fatalf("once it rests: %+v, sent %q", cur.Agents, sent)
		}
		closeTodoNow(t, s, todo.ID)
		pass()
		if on, _ := s.openTodoOfAgent("box", "next0001"); on.Title != "Later" {
			t.Fatalf("then: %+v", on)
		}
	})
}

// The main conversation acts for the owner: it can give an Agent the owner's own open to-do, which becomes its supervised
// task with ID, title and notes kept. No other conversation can, nor when an Agent works on it, nor with a new Agent.
func TestMainGivesAnAgentTheOwnersOwnTodo(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("box", boxAgent("work0001"), boxAgent("mine0001"))
	mine, err := s.newTodo(t.Context(), "Tool contract v3", "track the rollout", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	busy, err := s.newTodo(t.Context(), "Mine", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(t.Context(), busy.ID, "box", "mine0001", "mine", "/code", "claude", "", "manual", ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, conversation, agent string
		todo                      Todo
	}{{"another conversation", "conv2", "work0001", mine}, {"a new Agent", "conv1", "new: parallel", mine}, {"an Agent is on it", "conv1", "work0001", busy}} {
		_, err := giveTask(t, s, tc.conversation, tc.agent, "carry it through", map[string]any{"todo_id": tc.todo.ID, "cwd": "/code"})
		if err == nil || !strings.Contains(err.Error(), "supervised") {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if cur := todoNow(s, tc.todo.ID); cur.Origin != "" || cur.Supervision != nil || len(cur.Agents) != len(tc.todo.Agents) && tc.todo.ID == mine.ID || len(f.agentSent) != 0 {
			t.Fatalf("%s changed the owner's to-do: %+v", tc.name, cur)
		}
	}
	if _, err := giveTask(t, s, "conv1", "work0001", "carry it through", map[string]any{"todo_id": mine.ID, "done_when": []string{"merged and deployed"}}); err != nil {
		t.Fatal(err)
	}
	cur := todoNow(s, mine.ID)
	if cur.Origin != "conv1" || cur.Supervision == nil || cur.Supervision.Supervisor != "conv1" || !slices.Equal(cur.Supervision.DoneWhen, []string{"merged and deployed"}) ||
		cur.Title != "Tool contract v3" || cur.Notes != "track the rollout" || len(todoWorkingMembers(cur)) != 1 || cur.Agents[0].SessionID != "work0001" {
		t.Fatalf("the to-do: %+v, supervision %+v", cur, cur.Supervision)
	}
	if got := deliveredTo(f, "work0001"); len(got) != 1 || !strings.Contains(got[0], "carry it through") {
		t.Fatalf("what the Agent was told: %q", got)
	}
}

var compactFailed = &rpc.Error{Code: proto.CodeCompactFailed, Message: "compacting it failed. The message was not sent", Data: json.RawMessage(`{"delivered":"none"}`)}

// The owner's message to a task's Agent that cannot take it brings no new Agent: they read why.
func TestAMessageToAFullAgentSaysWhyItDidNotGo(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	full := boxAgent("work0001")
	full.ContextTokens, full.ContextWindow = 190000, 200000
	f.setSessions("box", full)
	todo := onBoxTask(t, s, "work0001", "conv1", false, "It is done")
	failSends(f, compactFailed)
	if _, err := s.routeToTask(t.Context(), "conv1", todo.ID, "look at the second case"); err == nil || !strings.Contains(err.Error(), "compacting it failed") || len(startCalls(f)) != 0 || len(todoWorkingMembers(todoNow(s, todo.ID))) != 1 {
		t.Fatalf("%v, %d starts, members %+v", err, len(startCalls(f)), todoWorkingMembers(todoNow(s, todo.ID)))
	}
}

// A named Agent that cannot come back stops nothing: a new one takes the new task with the record of the to-do it was
// named for, and the task says so.
func TestANewAgentTakesTheTaskOfOneThatCannotComeBack(t *testing.T) {
	for name, prepare := range map[string]func(f *fakeHub){
		"its folder is gone": func(f *fakeHub) {
			f.setSessions("box", stoppedBoxAgent("know0001"))
			f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
				if strings.Contains(string(raw), "resume_session_id") {
					return nil, &rpc.Error{Code: proto.CodeWorkdirGone, Message: "its folder is gone"}
				}
				return map[string]any{"session": proto.Session{SessionID: "fresh001", Cwd: "/code/app", Agent: "claude"}}, nil
			})
		},
		"its session is gone": func(f *fakeHub) { f.setSessions("box") },
		"its full context cannot be compacted": func(f *fakeHub) {
			full := boxAgent("know0001")
			full.ContextTokens, full.ContextWindow = 190000, 200000
			f.setSessions("box", full)
			failSends(f, compactFailed)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newQuietService(t)
			prepare(f)
			didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
			task := liveCheck()
			task["agent"] = alarmTodo
			if text, _ := offered(t, s, task); text != "" {
				t.Fatal(text)
			}
			starts := startCalls(f)
			fresh := starts[len(starts)-1]
			words, _ := fresh["prompt"].(string)
			if fresh["resume_session_id"] != nil || strings.Contains(words, "todo_get") {
				t.Fatalf("the new Agent's start: %v", fresh)
			}
			for _, part := range []string{"the record of its earlier task " + alarmTodo + " “Remove the noisy alarm”", "Alarm 442278051 fires every hour.", "session know0001", liveCheck()["prompt"].(string)} {
				if !strings.Contains(words, part) {
					t.Fatalf("%q is missing from what the new Agent is told:\n%s", part, words)
				}
			}
			if plan := onlyPlanOf(t, s, "Check the live gateway"); plan.Agent != nil || plan.NewAgent == "" || plan.Wake != "" {
				t.Fatalf("plan task: %+v", plan)
			}
			if a, ok := workerAgent(mustTodo(t, s, "Check the live gateway")); !ok || !a.Active() || a.SessionID == "know0001" {
				t.Fatalf("its seat: %+v", a)
			}
		})
	}
}

// A computer that has not said what it runs since the manager started proves nothing gone: no new Agent takes the place of
// one there, and a task that waits for it keeps waiting until the computer has said.
func TestAnAgentOnASilentComputerIsNotTakenForGone(t *testing.T) {
	st := todoTestDB(t)
	s, f := newQuietServiceOn(t, st)
	f.known["conv1"] = true
	fd := newFleetDevs()
	fd.add("server", "server")
	box := fd.add("box", "box")
	s.devs = fd
	says := func(rows ...proto.Session) {
		fd.setSessions("box", rows)
		fd.mu.Lock()
		box.unlisted = len(rows) == 0
		fd.mu.Unlock()
	}
	says()
	queued, err := s.createTodo(t.Context(), "Publish the notes", "please publish", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(t.Context(), queuedSendsKey, []any{map[string]any{"todo_id": queued.ID, "agent": map[string]any{"machine_id": "box", "session_id": "know0001"}, "send": map[string]any{
		"machine_id": "server", "session_id": "conv1", "arguments": map[string]any{"session_id": "box/know0001", "text": "please publish", "task": map[string]any{"title": "Publish the notes"}}}}}); err != nil {
		t.Fatal(err)
	}
	if s.planQueuedSends(t.Context()) || !todoNow(s, queued.ID).InPlay() {
		t.Fatalf("what an older manager queued for it was given up: %+v", todoNow(s, queued.ID))
	}
	didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	if _, err := giveTask(t, s, "conv1", alarmTodo, "go on", nil); !errors.Is(err, errUnlisted) || len(f.starts) != 0 {
		t.Fatalf("its Agent was taken for gone: %v, %d starts", err, len(f.starts))
	}
	says(boxAgent("know0001"))
	busy := onBoxTask(t, s, "know0001", "conv1", false, "It is done")
	if _, err := giveTask(t, s, "conv1", alarmTodo, "go on", nil); err != nil {
		t.Fatal(err)
	}
	says() // the manager started again
	closeTodoNow(t, s, busy.ID)
	s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, s)
	if q := onlyPlanOf(t, s, "Follow up").Queue; q == nil || q.AwaySince.IsZero() || !mustTodo(t, s, "Follow up").InPlay() {
		t.Fatalf("queue %+v, to-do %+v", q, mustTodo(t, s, "Follow up"))
	}
	says(boxAgent("know0001"))
	s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, s)
	if on, _ := s.openTodoOfAgent("box", "know0001"); on.Title != "Follow up" || len(sentToAgent(f)) != 1 || len(f.starts) != 0 {
		t.Fatalf("the Agent is on %+v, sent %q, %d starts", on, sentToAgent(f), len(f.starts))
	}
}

// sendTimes is a hub that notes how long each message to an Agent may take.
type sendTimes struct {
	Hub
	left chan time.Duration
}

func (h sendTimes) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method == DeviceSessionSend {
		end, _ := ctx.Deadline()
		h.left <- time.Until(end)
	}
	return h.Hub.DeviceCall(ctx, p)
}

// A nearly full Agent compacts before its new task goes in, which takes longer than a start may.
func TestANearlyFullAgentHasTimeToCompactBeforeItsTask(t *testing.T) {
	for _, full := range []bool{false, true} {
		s, f := newQuietService(t)
		row := boxAgent("work0001")
		if full {
			row.ContextTokens, row.ContextWindow = 190000, 200000
		}
		f.setSessions("box", row)
		h := sendTimes{f, make(chan time.Duration, 1)}
		s.hub = h
		if _, err := giveTask(t, s, "conv1", "work0001", "go on", nil); err != nil {
			t.Fatal(err)
		}
		if left := <-h.left; full != (left > taskStartTimeout) {
			t.Fatalf("nearly full %v: %s for the message", full, left)
		}
	}
}

// "new: <why>" with todo_id brings a new Agent with the record in place of one that rests, finished or not. One at work is
// not pushed aside.
func TestANewAgentAskedForTakesAToDoOver(t *testing.T) {
	for name, tc := range map[string]struct{ closed, working bool }{"finished": {closed: true}, "open": {}, "at work": {working: true}} {
		t.Run(name, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			row := boxAgent("before01")
			row.Launcher, row.PermissionMode = "claude", proto.ModeBypass
			if tc.working {
				row.Status, row.State = proto.StatusWorking, proto.StateWorking
			}
			f.setSessions("box", row)
			todo := onBoxTask(t, s, "before01", "conv1", false, "It is reviewed")
			if tc.closed {
				acceptTodo(t, s, todo.ID)
			}
			_, err := giveTask(t, s, "conv1", "new: final review", "Look with fresh eyes", map[string]any{"todo_id": todo.ID, "cwd": "/code/before01"})
			if tc.working {
				if err == nil || len(startCalls(f)) != 0 {
					t.Fatalf("%v, %d starts", err, len(startCalls(f)))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			members := todoWorkingMembers(todoNow(s, todo.ID))
			if len(members) != 1 || members[0].Session == "before01" || len(sentToAgent(f)) != 0 || len(startCalls(f)) != 1 || !strings.Contains(fmt.Sprint(startCalls(f)[0]["prompt"]), "session before01") {
				t.Fatalf("members %+v, sent %q, starts %v", members, sentToAgent(f), startCalls(f))
			}
		})
	}
}

// An Agent whose folder is gone has no folder to hand on either: the new one opens in the main checkout of its repository.
func TestTheReplacementOfAnAgentWithoutItsFolderOpensInItsRepository(t *testing.T) {
	const gone = "/code/.worktrees/app/fix"
	s, f := newQuietService(t)
	c := stoppedBoxAgent("know0001")
	c.Cwd, c.RepoRoot = gone, "/code/app"
	f.setSessions("box", c)
	f.answerNode("fs.stat", func(string, json.RawMessage) (any, error) {
		return map[string]any{"stats": []map[string]string{{"path": gone, "kind": "missing"}}}, nil
	})
	f.answerNode("worktree.status", func(_ string, raw json.RawMessage) (any, error) {
		if strings.Contains(string(raw), gone) {
			return nil, folderGone
		}
		return proto.WorktreeStatus{Path: "/code/app", Branch: "main"}, nil
	})
	f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
		if strings.Contains(string(raw), "resume_session_id") {
			return nil, &rpc.Error{Code: proto.CodeWorkdirGone, Message: "its folder is gone"}
		}
		return map[string]any{"session": proto.Session{SessionID: "fresh001", Cwd: "/code/app", Agent: "claude"}}, nil
	})
	didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	if _, err := giveTask(t, s, "conv1", alarmTodo, "Is it quiet?", nil); err != nil {
		t.Fatal(err)
	}
	starts := startCalls(f)
	fresh := starts[len(starts)-1]
	if words, _ := fresh["prompt"].(string); fresh["cwd"] != "/code/app" || !strings.Contains(words, "The requested working checkout is "+gone) {
		t.Fatalf("the new Agent opens in %v, told %q", fresh["cwd"], fresh["prompt"])
	}
}

// A message that did not reach the named Agent fails the task like any start and lets the Agent go; one that may have
// arrived keeps both, tells once and is not sent again.
func TestATaskThatDidNotReachItsAgent(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain=%v", uncertain), func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			f.setSessions("box", boxAgent("work0001"))
			cause := errors.New("dialog_open")
			if uncertain {
				cause = nodeAfterWrite
			}
			failSends(f, cause)
			if _, err := giveTask(t, s, "conv1", "work0001", "go on", nil); err != nil {
				t.Fatal(err)
			}
			todo := mustTodo(t, s, "Follow up")
			_, on := s.openTodoOfAgent("box", "work0001")
			if on != uncertain || todo.FailedStart() == uncertain || sessionSends(f) != 1 || len(f.starts) != 0 {
				t.Fatalf("on it %v, %+v, %d sends, %d starts", on, todo, sessionSends(f), len(f.starts))
			}
			s.sweepAdmissionQueue(t.Context())
			requestTestIdle(t, s)
			if sessionSends(f) != 1 {
				t.Fatal("it was sent again")
			}
		})
	}
}

// Trying a failed start again goes back to the named Agent; on another launcher, which that Agent cannot change to, a new
// one starts.
func TestARetryGoesBackToTheNamedAgent(t *testing.T) {
	for _, launcher := range []string{"", "work2"} {
		t.Run("launcher="+launcher, func(t *testing.T) {
			s, f := launcherRetryHub(t)
			row := boxAgent("work0001")
			row.Launcher = "work"
			f.setSessions("box", row)
			failSends(f, errors.New("dialog_open"))
			if _, err := giveTask(t, s, "conv1", "work0001", "go on", nil); err != nil {
				t.Fatal(err)
			}
			todo := mustTodo(t, s, "Follow up")
			failSends(f, nil)
			if _, err := s.retryTaskWith(t.Context(), todo.ID, retryWith{launcher: launcher}); err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			f.mu.Lock()
			starts := slices.Clone(f.starts)
			f.mu.Unlock()
			on, busy := s.openTodoOfAgent("box", "work0001")
			sent, plan := deliveredTo(f, "work0001"), onlyPlanOf(t, s, "Follow up")
			if launcher == "" {
				if !busy || on.ID != todo.ID || len(starts) != 0 || len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "go on") || plan.Agent == nil {
					t.Fatalf("on %+v, starts %v, sent %q, plan %+v", on, starts, sent, plan)
				}
				return
			}
			if busy || len(starts) != 1 || starts[0]["launcher"] != launcher || plan.Agent != nil || plan.Wake != "" {
				t.Fatalf("on %+v, starts %v, plan %+v", on, starts, plan)
			}
		})
	}
}

// Whoever waits for an Agent does not hold up the task it is on: its irreversible step looks at its own prerequisites, and
// its list entry says nothing of the line behind it. A list tells the line as the queue last found it.
func TestTheLineForAnAgentDoesNotBlockItsOwnTask(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"))
		checked := onBoxTask(t, s, "someone1", "conv1", false, "It is checked")
		acceptTodo(t, s, checked.ID)
		if _, err := giveTask(t, s, "conv1", "work0001", "merge it", map[string]any{"title": "Merge it", "phase": "effect", "after": []string{checked.ID}}); err != nil {
			t.Fatal(err)
		}
		on, _ := s.openTodoOfAgent("box", "work0001")
		if on.Title != "Merge it" {
			t.Fatalf("the Agent is on %+v", on)
		}
		if _, err := giveTask(t, s, "conv1", "work0001", "and this", map[string]any{"title": "Later"}); err != nil {
			t.Fatal(err)
		}
		if a, ok := (effectAssignments{s}).Assignment(t.Context(), "box", "work0001"); !ok || a.TodoID != on.ID || a.Phase != effectgate.PhaseEffect || len(a.Blockers) != 0 {
			t.Fatalf("the running task is held up: %+v", a)
		}
		blockers := func(title string) []string {
			views, err := s.listedTodosOf(t.Context(), false, map[string]bool{mustTodo(t, s, title).ID: true})
			if err != nil || len(views) != 1 {
				t.Fatalf("%d views, %v", len(views), err)
			}
			return views[0].PrerequisiteBlockers
		}
		if a, b := blockers("Merge it"), blockers("Later"); len(a) != 0 || !slices.Equal(b, []string{on.ID}) {
			t.Fatalf("the lists say %v and %v", a, b)
		}
		closeTodoNow(t, s, on.ID)
		if b := blockers("Later"); len(b) != 0 {
			t.Fatalf("a closed to-do still holds it: %v", b)
		}
	})
}

// Two Agents cannot take over each other's open to-dos, nor can one wait for work that waits for it: nothing is planned that
// would wait for good.
func TestTasksThatWouldWaitForEachOtherAreRefused(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"), boxAgent("work0002"), boxAgent("work0003"))
		one, two := onBoxTask(t, s, "work0001", "conv1", false, "It is done"), onBoxTask(t, s, "work0002", "conv1", false, "It is done")
		take := func(todo Todo, agent string, after ...string) map[string]any {
			return briefTask(map[string]any{"title": todo.Title, "todo_id": todo.ID, "agent": agent, "after": append([]string{}, after...)})["tasks"].([]map[string]any)[0]
		}
		fresh := briefTask(map[string]any{"title": "Something else", "agent": "work0001"})["tasks"].([]map[string]any)[0]
		for name, tasks := range map[string][]map[string]any{
			"a swap":                               {take(one, "work0002"), take(two, "work0001")},
			"work that its own Agent waits behind": {fresh, take(one, "work0003", "#1")},
		} {
			before := len(s.todosOf(t.Context(), "*"))
			if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": tasks}); proto.WorkRefusalCode(err) != proto.WorkErrorDependencyCycle || len(s.todosOf(t.Context(), "*")) != before {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{take(one, "work0002")}}); err != nil {
			t.Fatal(err)
		}
		requestTestIdle(t, s)
		if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{take(two, "work0001")}}); proto.WorkRefusalCode(err) != proto.WorkErrorDependencyCycle || !strings.Contains(err.Error(), one.ID) {
			t.Fatalf("a swap in two plans: %v", err)
		}
		closeTodoNow(t, s, two.ID)
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
		if on, _ := s.openTodoOfAgent("box", "work0002"); on.ID != one.ID {
			t.Fatalf("the first takeover did not go on: %+v", on)
		}
	})
}

// A start that is tried again waits like the first one while its Agent is on something else.
func TestARetryWaitsForABusyAgent(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"))
		failSends(f, errors.New("dialog_open"))
		if _, err := giveTask(t, s, "conv1", "work0001", "go on", nil); err != nil {
			t.Fatal(err)
		}
		failSends(f, nil)
		todo, other := mustTodo(t, s, "Follow up"), onBoxTask(t, s, "work0001", "conv1", false, "It is done")
		if _, err := s.retryTaskWith(t.Context(), todo.ID, retryWith{}); err != nil {
			t.Fatal(err)
		}
		requestTestIdle(t, s)
		if got := onlyPlanOf(t, s, "Follow up").Queue; got == nil || !slices.Equal(got.Blockers, []string{other.ID}) || todoNow(s, todo.ID).StartError != "" {
			t.Fatalf("queue %+v, to-do %+v", got, todoNow(s, todo.ID))
		}
		sends := sessionSends(f)
		closeTodoNow(t, s, other.ID)
		s.sweepAdmissionQueue(t.Context())
		requestTestIdle(t, s)
		if on, _ := s.openTodoOfAgent("box", "work0001"); on.ID != todo.ID || sessionSends(f) != sends+1 {
			t.Fatalf("the Agent is on %+v, %d sends", on, sessionSends(f)-sends)
		}
	})
}

// A task that replaces another and keeps its Agent first stops what that one still does for it: once the Agent has its next
// task, the stop that closing the old one asked for leaves it alone.
func TestReplacedWorkStopsBeforeItsAgentGoesOn(t *testing.T) {
	ft, row := closeTestService(t, func(s *proto.Session) { s.Status, s.State = proto.StatusWorking, proto.StateWorking })
	done := time.Now()
	putTodo(ft.s, Todo{ID: "todo_old", DoneAt: &done, DoneBy: managerstore.DoneBySuperseded, Agents: []TodoAgent{{MachineID: "mac", SessionID: row.SessionID, ReleasedAt: &done}}})
	next := PlanTask{TodoID: "todo_next", Supersedes: "todo_old", Agent: &agents.Ref{Machine: "mac", Session: "another1"}}
	ft.s.endReplacedWork(t.Context(), next)
	if calls := nodeCalls(ft.f, "session.interrupt"); len(calls) != 0 {
		t.Fatalf("an Agent that was not on it was stopped: %v", calls)
	}
	next.Agent.Session = row.SessionID
	ft.s.endReplacedWork(t.Context(), next)
	if calls := nodeCalls(ft.f, "session.interrupt"); len(calls) != 1 {
		t.Fatalf("stops: %v", calls)
	}
}

// What the owner told an Agent themselves comes first: the planner reads it before it gives that Agent work, and until then
// the Agent is not offered. The same holds when they speak to it while a task waits for it.
func TestTheOwnersOwnWordToAnAgentComesFirst(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("box", boxAgent("know0001"))
	speak := func(text string) {
		s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "box", SessionID: "know0001"}, Text: text})
	}
	read := func() {
		ref := s.ownerInputRef("box", "know0001")
		s.ownerInputs.Observe(s.ownerInputRef("server", "conv1"), ref, s.ownerInputs.Latest(ref))
	}
	didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	speak("leave the alarm as it is")
	for _, agent := range []string{alarmTodo, "know0001"} {
		if _, err := giveTask(t, s, "conv1", agent, "change it", nil); err == nil || !strings.Contains(err.Error(), "leave the alarm as it is") || len(sentToAgent(f)) != 0 {
			t.Fatalf("%s: %v", agent, err)
		}
	}
	if text, _ := offered(t, s, liveCheck()); text != "" {
		t.Fatalf("offered all the same: %s", text)
	}
	read()
	onBoxTask(t, s, "know0001", "conv1", false, "It is done")
	busy, _ := s.openTodoOfAgent("box", "know0001")
	if _, err := giveTask(t, s, "conv1", "know0001", "change it", nil); err != nil {
		t.Fatal(err)
	}
	speak("wait with everything")
	mainOwnerTurn(t, s, f, "What is the weather tomorrow?") // no word on what was planned before
	closeTodoNow(t, s, busy.ID)
	s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, s)
	todo := mustTodo(t, s, "Follow up")
	if !strings.Contains(todo.StartError, "wait with everything") || strings.Contains(todo.StartError, "persona-context") || len(todo.Agents) != 0 || len(sentToAgent(f)) != 0 {
		t.Fatalf("it went over the owner's word: %q, Agents %+v, sent %q", todo.StartError, todo.Agents, sentToAgent(f))
	}
	if _, err := s.retryTaskWith(t.Context(), todo.ID, retryWith{by: "user"}); err != nil { // their own Retry is their latest word
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	if on, _ := s.openTodoOfAgent("box", "know0001"); on.ID != todo.ID || len(sentToAgent(f)) != 1 {
		t.Fatalf("the owner's Retry: %+v, sent %q", mustTodo(t, s, "Follow up"), sentToAgent(f))
	}
}

// Two tasks of one plan for one Agent go one after the other, in the plan's order.
func TestOnePlanGivesAnAgentItsTasksInOrder(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"))
		var tasks []map[string]any
		for _, title := range []string{"First", "Second", "Third"} {
			tasks = append(tasks, map[string]any{"title": title, "prompt": "do " + title, "machine": "box", "agent": "work0001"})
		}
		res, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": tasks})
		if err != nil || strings.Count(res, "waiting_on: ") != 2 {
			t.Fatalf("%v\n%s", err, res)
		}
		for _, title := range []string{"First", "Second", "Third"} {
			requestTestIdle(t, s)
			on, _ := s.openTodoOfAgent("box", "work0001")
			if on.Title != title {
				t.Fatalf("the Agent is on %q, want %s", on.Title, title)
			}
			closeTodoNow(t, s, on.ID)
			s.sweepAdmissionQueue(t.Context())
		}
		if sent := deliveredTo(f, "work0001"); len(sent) != 3 {
			t.Fatalf("sent %q", sent)
		}
	})
}

// A side conversation may name an Agent too; the main conversation supervises the work.
func TestASideConversationsTaskForANamedAgentIsSupervisedByMain(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	if _, err := giveTask(t, s, "conv2", "work0001", "go on", nil); err != nil {
		t.Fatal(err)
	}
	if todo := mustTodo(t, s, "Follow up"); todo.Origin != "conv2" || supervisorOf(todo) != "conv1" {
		t.Fatalf("to-do: %+v", todo)
	}
}

// The attachments, leases and earlier decisions a new Agent would be given reach a named one as well, and an Agent the
// named one starts for the work joins the same task.
func TestANamedAgentGetsWhatANewOneWould(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	if _, err := giveTask(t, s, "conv1", "work0001", "go on", map[string]any{"resources": []map[string]any{{"key": "repo:main", "mode": "exclusive"}}}); err != nil {
		t.Fatal(err)
	}
	if sent := sentToAgent(f); len(sent) != 1 || !strings.Contains(sent[0], "repo:main") {
		t.Fatalf("sent %q", sent)
	}
	todo := mustTodo(t, s, "Follow up")
	s.autoLinkTodos("dev", []proto.Session{{SessionID: "helper01", MachineID: "dev", Status: proto.StatusWorking, SpawnFrom: todo.ID + "@box/work0001"}})
	if cur := todoNow(s, todo.ID); len(cur.Agents) != 2 || cur.Agents[1].SessionID != "helper01" || cur.Agents[1].Source != "spawned" {
		t.Fatalf("agents: %+v", cur.Agents)
	}
}

// What an older manager queued for a busy Agent, in a setting of its own, waits as a plan once its computer is there.
func TestFollowUpsAnOlderManagerQueuedArePlanned(t *testing.T) {
	st := todoTestDB(t)
	s, f := newQuietServiceOn(t, st)
	f.setSessions("box", boxAgent("work0001"))
	onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	queued, err := s.createTodo(t.Context(), "Publish the notes", "please publish", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	entry := func(todo, machine string) map[string]any {
		return map[string]any{"todo_id": todo, "agent": map[string]any{"machine_id": machine, "session_id": "work0001"}, "send": map[string]any{
			"machine_id": "server", "session_id": "conv1", "arguments": map[string]any{"session_id": "box/work0001", "text": "please publish",
				"task": map[string]any{"title": "Publish the notes", "done_when": []string{"They are out"}}}}}
	}
	if err := st.PutSetting(t.Context(), queuedSendsKey, []any{entry("todo_later", "elsewhere"), entry("todo_gone", "box"), entry(queued.ID, "box")}); err != nil {
		t.Fatal(err)
	}
	if s.planQueuedSends(t.Context()) {
		t.Fatal("a follow-up on a computer that is not here was dropped")
	}
	requestTestIdle(t, s)
	plan := onlyPlanOf(t, s, "Publish the notes")
	if plan.Agent == nil || plan.Agent.Session != "work0001" || plan.Queue == nil || plan.Prompt != "please publish" || len(sentToAgent(f)) != 0 {
		t.Fatalf("planned: %+v", plan)
	}
	var left []map[string]any
	if _, err := st.Setting(t.Context(), queuedSendsKey, &left); err != nil || len(left) != 1 || left[0]["todo_id"] != "todo_later" {
		t.Fatalf("left: %v, %v", left, err)
	}
}

// A new to-do that stands alone in the repository of an open parent's subtasks is told that parent, with the call that
// attaches it: a plan of one task easily leaves part_of out. Nothing is refused or moved, and no parent of another
// repository, folder or conversation is named, nor one whose subtasks are all closed.
func TestTaskPlanNamesThePossibleParentOfAStandaloneTask(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s := env.s
		env.f.answerNode("worktree.status", func(_ string, raw json.RawMessage) (any, error) {
			var in struct{ Cwd string }
			_ = json.Unmarshal(raw, &in)
			switch {
			case strings.HasPrefix(in.Cwd, "/worktrees/app/"): // a task's own checkout of /code/app
				return proto.WorktreeStatus{Worktree: true, Path: in.Cwd, Root: "/code/app", Branch: "task"}, nil
			case strings.HasPrefix(in.Cwd, "/code/"):
				return proto.WorktreeStatus{Path: in.Cwd, Branch: "main"}, nil
			}
			return proto.WorktreeStatus{}, nil // in no repository
		})
		plan := func(self, parent string, cwd string, titles ...string) string {
			t.Helper()
			args := map[string]any{}
			if parent != "" {
				args["part_of"] = parent
			}
			var tasks []map[string]any
			for _, title := range titles {
				task := batchTask(title)
				task["cwd"] = cwd
				tasks = append(tasks, task)
			}
			args["tasks"] = tasks
			out := pieceTool(t, s, self, "task_plan", args)
			requestTestIdle(t, s)
			return out
		}
		const title = "Example service rework, every layer from the store to the screen"
		if out := plan("conv1", title, "/worktrees/app/one", "Rework the store", "Rework the screen"); strings.Contains(out, "Possible parents") {
			t.Fatalf("subtasks were told of a parent:\n%s", out)
		}
		plan("conv1", "Unrelated tidying", "/work", "Sort the notes", "Sort the photos")
		parent := mustTodo(t, s, title) // the whole title, however long

		out := plan("conv1", "", "/code/app", "Audit the adapters")
		alone := mustTodo(t, s, "Audit the adapters")
		attach := fmt.Sprintf("“%s” (2 open subtasks): todo_update(id=%s, part_of=%s)", title, alone.ID, parent.ID)
		if alone.PartOf != "" || !strings.Contains(out, "Possible parents") || !strings.HasSuffix(out, "\n- "+attach) {
			t.Fatalf("standalone task (part of %q), want %q alone in:\n%s", alone.PartOf, attach, out)
		}
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": alone.ID, "part_of": parent.ID})
		if got := todoNow(s, alone.ID); got.PartOf != parent.ID {
			t.Fatalf("the call the hint gives did not attach the task: %+v", got)
		}

		for name, out := range map[string]string{
			"another repository":   plan("conv1", "", "/code/other", "Fix the other repository"),
			"no repository":        plan("conv1", "", "/work", "Sort the receipts"),
			"another conversation": plan("conv2", "", "/code/app", "Read the change log"),
			"part_of given":        plan("conv1", parent.ID, "/code/app", "Rework the queue"),
		} {
			if strings.Contains(out, "Possible parents") {
				t.Errorf("%s: a parent was named:\n%s", name, out)
			}
		}

		// A to-do taken up again by its id has its place already: a parent is not offered to itself.
		again := batchTask("Finish the rework")
		again["todo_id"] = parent.ID
		if out := pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{again}}); strings.Contains(out, "Possible parents") {
			t.Errorf("a parent was named to itself:\n%s", out)
		}
		requestTestIdle(t, s)

		// Named by its title, which may have grown since, a parent is found and not opened a second time.
		renamed := title + ", and the tools around it"
		pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": parent.ID, "title": renamed})
		plan("conv1", renamed, "/code/app", "Rework the tools")
		if got := mustTodo(t, s, "Rework the tools"); got.PartOf != parent.ID {
			t.Fatalf("a parent named by its whole title was not found: %+v", got)
		}

		for _, done := range []string{"Rework the store", "Rework the screen", "Audit the adapters", "Rework the queue", "Rework the tools"} {
			if _, err := s.editTodo(t.Context(), mustTodo(t, s, done).ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
				t.Fatal(err)
			}
		}
		if out := plan("conv1", "", "/code/app", "Start something else"); strings.Contains(out, "Possible parents") {
			t.Fatalf("a parent with no open subtask was named:\n%s", out)
		}
	})
}

func closeTodoNow(t *testing.T, s *Service, id string) {
	t.Helper()
	if _, err := s.editTodo(t.Context(), id, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
}

// Taking over a to-do clears the earlier plan's queue binding, and authorProblem ignores retired queued tasks without panicking.
func TestRetiredQueuedPlanClearsQueueAndNeverPanicsAuthorCheck(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		requestTestSetup(t, env)
		s, f := env.s, env.f
		f.setSessions("box", boxAgent("work0001"), boxAgent("next0001"))
		failSends(f, nodeAfterWrite)
		if _, err := giveTask(t, s, "conv1", "work0001", "Fix issue !777", map[string]any{"title": "Fix !777"}); err != nil {
			t.Fatal(err)
		}
		failSends(f, nil)
		todo := mustTodo(t, s, "Fix !777")
		// Wait past unconfirmed launch budget by backdating ClaimedAt, then take over with next0001.
		p1, idx, err := s.currentPlanAssignment(t.Context(), todo)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.patchPlanTask(t.Context(), p1.ID, idx, func(pt *PlanTask) {
			pt.Queue.ClaimedAt = time.Now().UTC().Add(-nodeStartBudget - time.Minute)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := giveTask(t, s, "conv1", "next0001", "Take over !777", map[string]any{"todo_id": todo.ID}); err != nil {
			t.Fatal(err)
		}
		retired, err := s.loadPlan(t.Context(), p1.ID)
		if err != nil {
			t.Fatal(err)
		}
		if retired.Tasks[idx].TodoID != "" || retired.Tasks[idx].Queue != nil {
			t.Fatalf("retired plan kept binding or queue: todo=%q queue=%+v", retired.Tasks[idx].TodoID, retired.Tasks[idx].Queue)
		}
		// Even a persisted legacy retired plan with TodoID=="" and Queue!=nil must not panic authorProblem.
		if err := s.patchPlanTask(t.Context(), p1.ID, idx, func(pt *PlanTask) {
			pt.Queue = &TaskQueue{Key: requestGateKey, Claimed: true, QueuedAt: time.Now().UTC()}
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := giveTask(t, s, "conv1", "work0001", "Review unrelated PR !888", map[string]any{"title": "Review !888", "phase": "verify"}); err != nil {
			t.Fatalf("verify plan with legacy retired queue failed: %v", err)
		}
	})
}

// Naming the same active Agent on an open to-do via todo_id + agent is refused; taking over while the occupant goes back to work is also refused.
func TestReusableTodoRefusesSameActiveAgentAndBusyTakeoverRace(t *testing.T) {
	for _, status := range []string{proto.StatusWorking, proto.StatusIdle} {
		t.Run("same_"+status, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			a := boxAgent("same0001")
			a.Status = status
			if status == proto.StatusWorking {
				a.State = proto.StateWorking
			}
			f.setSessions("box", a)
			todo := onBoxTask(t, s, "same0001", "conv1", false, "It is done")
			_, err := giveTask(t, s, "conv1", "same0001", "Second brief", map[string]any{"todo_id": todo.ID, "done_when": []string{"New criteria"}})
			if err == nil || !strings.Contains(err.Error(), "already working on it") {
				t.Fatalf("same %s agent was not refused: %v", status, err)
			}
		})
	}
	t.Run("takeover_race_while_taking", func(t *testing.T) {
		s, f := newQuietServiceOn(t, todoTestDB(t))
		occupant, next := boxAgent("occ00001"), boxAgent("next0001")
		occupant.Status, occupant.State = proto.StatusWorking, proto.StateWorking
		f.setSessions("box", occupant, next)
		todo := onBoxTask(t, s, "occ00001", "conv1", false, "It is done")
		task := PlanTask{ReuseTodo: todo.ID, Agent: &agents.Ref{Machine: "box", Session: "next0001"}, Launcher: "claude", Model: "claude-opus-5-6"}
		if _, err := s.reusableTodo(t.Context(), "conv1", todo.ID, task, true); err == nil || !strings.Contains(err.Error(), "already working on it") {
			t.Fatalf("takeover of working occupant was not refused at taking=true: %v", err)
		}
	})
}

// When agent: "todo_..." names a gone Agent and cwd is omitted, nameAgent carries did.Cwd so a new Agent starts cleanly.
func TestGoneNamedTodoCarriesRecordedCwdWhenOmitted(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box") // know0001 is gone from box
	done := didTask(s, alarmTodo, "Remove the noisy alarm", "Alarm 442278051 fires every hour.", "know0001", time.Hour)
	done.Agents[0].Cwd = "/code/app"
	putTodo(s, done)
	task := map[string]any{
		"title":     "Check the live gateway",
		"prompt":    "Is alarm 442278051 quiet?",
		"machine":   "box",
		"agent":     alarmTodo,
		"done_when": []string{"Alarm state reported"},
	}
	if text, _ := offered(t, s, task); text != "" {
		t.Fatalf("gone agent with omitted cwd failed: %s", text)
	}
	starts := startCalls(f)
	if len(starts) != 1 || starts[0]["cwd"] != "/code/app" {
		t.Fatalf("starts = %+v, want cwd /code/app", starts)
	}
}

// A session whose Launcher is empty falls back to c.Agent in nameAgent for matching and fallback launches.
func TestNameAgentUsesAgentWhenLauncherIsEmpty(t *testing.T) {
	s, f := newQuietService(t)
	c := boxAgent("codex001")
	c.Launcher, c.Agent, c.Model = "", "codex", "gpt-5"
	f.setSessions("box", c)
	if _, err := giveTask(t, s, "conv1", "codex001", "Check it", map[string]any{"model": "codex/gpt-5"}); err != nil {
		t.Fatalf("matching codex/gpt-5 was refused: %v", err)
	}
	plan := onlyPlanOf(t, s, "Follow up")
	if plan.Launcher != "codex" {
		t.Fatalf("plan.Launcher = %q, want codex", plan.Launcher)
	}
}

// An Agent that earlier authored an implementation to-do (even if released) is not offered to verify it, even if it also finished a review to-do.
func TestOfferPlanExcludesReleasedAuthorAndMultiMemberTodoID(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("auth0001"), boxAgent("pair0001"), boxAgent("pair0002"))
	// auth0001 was released from implTodo after authoring it, and finished a separate verify todo mentioning !444.
	impl, err := s.createTodo(t.Context(), "Implement !444", "Change !444", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(t.Context(), impl.ID, "box", "auth0001", "author", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseStoppedAgents(t.Context(), impl.ID, todoNow(s, impl.ID).Agents); err != nil {
		t.Fatal(err)
	}
	closeTodoNow(t, s, impl.ID)
	rev := didTask(s, "todo_4444444444444444", "Review !444 round 1", "Check !444", "auth0001", time.Hour)
	if err := s.savePlan(t.Context(), &TaskPlan{ID: "plan_rev444", Conversation: "conv1", State: planStarted,
		Tasks: []PlanTask{{Title: rev.Title, TodoID: rev.ID, Phase: effectgate.PhaseVerify}}}); err != nil {
		t.Fatal(err)
	}
	// Multi-member closed to-do mentioning !555 must not be offered by ambiguous to-do ID.
	multi, err := s.createTodo(t.Context(), "Pair on !555", "Work on !555", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(t.Context(), multi.ID, "box", "pair0001", "p1", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(t.Context(), multi.ID, "box", "pair0002", "p2", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	closeTodoNow(t, s, multi.ID)

	verify444 := map[string]any{"title": "Verify !444 round 2", "prompt": "Check !444 fixes", "machine": "box", "cwd": "/code/app", "phase": "verify", "done_when": []string{"Checked"}}
	if text, _ := offered(t, s, verify444); strings.Contains(text, "auth0001") {
		t.Fatalf("released author was offered to verify its own work:\n%s", text)
	}
	follow555 := map[string]any{"title": "Follow up on !555", "prompt": "Ship !555", "machine": "box", "cwd": "/code/app", "done_when": []string{"Shipped"}}
	if text, _ := offered(t, s, follow555); strings.Contains(text, multi.ID) {
		t.Fatalf("multi-member to-do was offered by ambiguous to-do ID:\n%s", text)
	}
}

// Same-plan tasks queued at identical QueuedAt preserve plan index order in agentBehind.
func TestAgentBehindBreaksEqualQueuedAtByPlanOrder(t *testing.T) {
	s, _ := newQuietService(t)
	t0, err := s.createTodo(t.Context(), "First", "one", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	t1, err := s.createTodo(t.Context(), "Second", "two", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	// Force t0.ID > t1.ID scenario via explicit strings so lexicographic TodoID order disagrees with plan index.
	now := time.Now().UTC()
	ref := &agents.Ref{Machine: "box", Session: "work0001"}
	firstID, secondID := t0.ID, t1.ID
	if firstID < secondID {
		firstID, secondID = secondID, firstID
	}
	p := &TaskPlan{ID: "plan_same_ts", State: planStarted, Tasks: []PlanTask{
		{TodoID: firstID, Agent: ref, Queue: &TaskQueue{Key: requestGateKey, QueuedAt: now}},
		{TodoID: secondID, Agent: ref, Queue: &TaskQueue{Key: requestGateKey, QueuedAt: now}},
	}}
	task0 := p.Tasks[0]
	task0.planID, task0.planIndex = p.ID, 0
	task1 := p.Tasks[1]
	task1.planID, task1.planIndex = p.ID, 1
	if behind := s.agentBehind(t.Context(), task0, []*TaskPlan{p}); behind != "" {
		t.Fatalf("first task waited behind %q", behind)
	}
	if behind := s.agentBehind(t.Context(), task1, []*TaskPlan{p}); behind != firstID {
		t.Fatalf("second task waited behind %q, want %q", behind, firstID)
	}
}
