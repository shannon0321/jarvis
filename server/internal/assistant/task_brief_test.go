package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// briefService is the main conversation conv1 on a fake hub, with task_plan held to what a brief requires, and the
// owner's message said in it at asked.
func briefService(t testing.TB, said string) (*Service, *fakeHub, time.Time) {
	t.Helper()
	return briefServiceOn(t, nil, said)
}

func briefServiceOn(t testing.TB, st Store, said string) (*Service, *fakeHub, time.Time) {
	t.Helper()
	s, f := newQuietServiceOn(t, st)
	s.briefsOptional = false
	asked := time.Date(2026, 11, 3, 9, 30, 0, 0, time.UTC)
	f.setItems(proto.Item{ID: "m1", Seq: 1, TS: asked, Role: "user", Kind: proto.KindText, Text: said})
	givenOwnerTurn(s, "conv1", "m1", said, asked)
	return s, f, asked
}

// givenOwnerTurn: conversation is on a turn the owner's message id, saying text, written at at, started
// (assistant/turnctx).
func givenOwnerTurn(s *Service, conversation, id, text string, at time.Time) {
	in := turnctx.OfOwner(id, text)
	in.Owner.At = at
	s.turnCtx.Delivered(conversation, in)
	s.turnCtx.Started(conversation)
}

// legacyLink puts to-do todoID on brief id as an older Persona's take-over did: continuing to-do continues, for reason.
// task_plan no longer continues a to-do; the lineage of the links stored before still reads.
func legacyLink(t testing.TB, s *Service, id, todoID, continues, reason string) {
	t.Helper()
	l := taskBriefLink{Brief: id, Continues: continues, Reason: reason, At: time.Now().UTC()}
	if st := s.taskBriefDB(); st != nil {
		if _, err := st.LinkTaskBriefTodo(context.Background(), managerstore.TaskBriefTodoRow{TodoID: todoID, BriefID: id, Continues: continues,
			Reason: reason, LinkedAt: l.At}); err != nil {
			t.Fatal(err)
		}
	}
	s.tbriefs.mu.Lock()
	s.tbriefs.init()
	s.tbriefs.links[todoID] = l
	s.tbriefs.mu.Unlock()
}

// legacyBrief stores raw as brief id's record as an older hub wrote it, puts to-do todoID on it and reads the briefs
// back from the store.
func legacyBrief(t testing.TB, s *Service, id, todoID, raw string) {
	t.Helper()
	ctx := context.Background()
	st := s.taskBriefDB()
	if st == nil {
		t.Fatal("the service keeps no briefs")
	}
	at := time.Now().UTC()
	if _, err := st.CreateTaskBrief(ctx, managerstore.TaskBriefRow{ID: id, Brief: json.RawMessage(raw), CreatedAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	legacyLink(t, s, id, todoID, "", "")
	if err := s.loadTaskBriefs(ctx); err != nil {
		t.Fatal(err)
	}
}

// givenPersonaTurn: conversation is on a turn a message of Persona's from source started.
func givenPersonaTurn(s *Service, conversation string, source *proto.MessageSource, text string) {
	s.turnCtx.Delivered(conversation, turnctx.OfSend(newTurnID(), source, text))
	s.turnCtx.Started(conversation)
}

// tool is a model's call of an assistant tool from conv1, as the hub passes it on.
func tool(t testing.TB, s *Service, name string, args any) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Tool(context.Background(), ToolCall{Name: name, Arguments: raw, MachineID: "server", SessionID: "conv1"})
	if len(r.Content) == 0 {
		t.Fatalf("%s: no answer", name)
	}
	return r.Content[0].Text, r.IsError
}

func briefTask(over map[string]any) map[string]any {
	task := map[string]any{"title": "fix the login crash", "prompt": "the login page crashes in landscape: fix it and add a test",
		"role": "worker", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"PR merged to main", "a test covers landscape"}}
	for k, v := range over {
		if v == nil {
			delete(task, k)
		} else {
			task[k] = v
		}
	}
	return map[string]any{"tasks": []map[string]any{task}}
}

func todoByTitle(s *Service, title string) (Todo, bool) {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if t.Title == title {
			return copyTodoLocked(t), true
		}
	}
	return Todo{}, false
}

// task_plan refuses a task without done_when or with a field the contract does not have. Missing
// time is automatic. Refusals name what is wrong and plan nothing.
func TestTaskPlanRequiresABrief(t *testing.T) {
	s, _, _ := briefService(t, "please fix the login crash")
	for _, c := range []struct {
		name string
		over map[string]any
		want []string
	}{
		{"no criteria", map[string]any{"done_when": nil}, []string{"a task needs", "done_when"}},
		{"blank criteria", map[string]any{"done_when": []string{" ", ""}}, []string{"done_when"}},
		{"seven criteria", map[string]any{"done_when": []string{"1", "2", "3", "4", "5", "6", "7"}}, []string{"done_when", "at most 6 items"}},
		{"unknown field", map[string]any{"permission": "plan"}, []string{"permission", "unexpected property"}},
		{"no machine", map[string]any{"machine": nil}, []string{"machine"}},
	} {
		got, isErr := tool(t, s, "task_plan", briefTask(c.over))
		if !isErr {
			t.Fatalf("%s: accepted: %s", c.name, got)
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: the refusal does not say %q: %s", c.name, w, got)
			}
		}
	}
	todoRead := s.todos.Read()
	n := todoRead.Count()
	todoRead.Close()
	if n != 0 {
		t.Fatalf("%d to-dos were made by refused plans", n)
	}
	if got, isErr := tool(t, s, "task_plan", briefTask(nil)); isErr {
		t.Fatalf("plan with criteria: %s", got)
	}
}

// A field the contract does not have, one it once had or a typo, is refused with its name and the task's number, and
// nothing is planned.
func TestTaskPlanRefusesAFieldOutsideTheContract(t *testing.T) {
	s, _, _ := briefService(t, "please fix the login crash")
	for _, field := range []string{"goal", "context", "why", "user_requested", "permission", "launcher", "speed", "ultracode",
		"workspace", "host", "expect_minutes", "checks", "project", "inbox_item", "continues", "continues_why",
		"scope_revision", "started_why", "join", "brief", "reuse_todo", "tittle"} {
		args := briefTask(map[string]any{field: "x"})
		tasks := args["tasks"].([]map[string]any)
		tasks = append([]map[string]any{briefTask(nil)["tasks"].([]map[string]any)[0]}, tasks...)
		got, isErr := tool(t, s, "task_plan", map[string]any{"tasks": tasks})
		if !isErr || !strings.Contains(got, `"`+field+`"`) || !strings.Contains(got, "task 2") {
			t.Errorf("%s: want a refusal naming the field and task 2, got (error %v): %s", field, isErr, got)
		}
	}
	s.tasks.mu.Lock()
	n := len(s.tasks.plans)
	s.tasks.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d plans were made by refused calls", n)
	}
}

// Dispatched task_plan builds the brief from the owner's words and criteria, and drops any brief the tool call
// supplies itself.
func TestPlannedTaskCarriesTheBrief(t *testing.T) {
	s, _, asked := briefService(t, "please fix the login crash before Friday")
	args := briefTask(nil)
	if got, isErr := tool(t, s, "task_plan", args); isErr || !strings.Contains(got, "dispatch") {
		t.Fatalf("task_plan: %s", got)
	}
	var plan *TaskPlan
	waitFor(t, "dispatched plan", func() bool {
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		for _, p := range s.tasks.plans {
			if p.State == planStarted && len(p.Tasks) > 0 && p.Tasks[0].TodoID != "" {
				cp := *p
				cp.Tasks = append([]PlanTask(nil), p.Tasks...)
				plan = &cp
				return true
			}
		}
		return false
	})
	if plan == nil || plan.State != planStarted || plan.Tasks[0].Brief == nil {
		t.Fatalf("plan = %+v", plan)
	}
	b := plan.Tasks[0].Brief
	if b.Request == nil || b.Request.Text != "please fix the login crash before Friday" || !b.Request.At.Equal(asked) ||
		b.Request.Conversation != "conv1" || b.Request.MessageID != "m1" || b.StartedBy != briefByOwner {
		t.Fatalf("request = %+v (%s)", b.Request, b.StartedBy)
	}
	if b.Goal != "fix the login crash" || len(b.DoneWhen) != 2 || b.ExpectMinutes != 0 || len(b.Criteria) != 2 {
		t.Fatalf("brief = %+v", b)
	}
	waitFor(t, "todo carries brief", func() bool { return len(s.briefTodos(b.ID)) == 1 })
}

// A brief stored while task_plan still took out_of_bounds reads as it was without it, and the apps never get it back.
func TestABriefStoredWithOutOfBoundsStillReads(t *testing.T) {
	s, _, _ := briefServiceOn(t, todoTestDB(t), "fix the login crash")
	todo, err := s.createTaskTodo(context.Background(), "Fix login", "Fix login", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	legacyBrief(t, s, "brief_legacy", todo.ID, `{"id":"brief_legacy","created_at":"2026-01-02T03:04:05Z","started_by":"owner",`+
		`"goal":"Fix login","done_when":["PR merged"],"expect_minutes":30,"out_of_bounds":["Do not merge"]}`)
	b, ok := s.briefOfTodo(todo.ID)
	if !ok || b.ID != "brief_legacy" || b.Goal != "Fix login" || len(b.DoneWhen) != 1 || b.DoneWhen[0] != "PR merged" || b.ExpectMinutes != 30 {
		t.Fatalf("legacy brief = %+v (%t)", b, ok)
	}
	if raw, err := json.Marshal(b); err != nil || strings.Contains(string(raw), "out_of_bounds") || strings.Contains(string(raw), "Do not merge") {
		t.Fatalf("the brief the apps get: %s %v", raw, err)
	}
}

// Historical multi-to-do briefs remain readable even though new continuations no longer create successor to-dos.
func TestLegacyBriefLineageSurvivesSupersededTaskCancellation(t *testing.T) {
	s, _, _ := briefService(t, "fix the login crash")
	ctx := context.Background()
	first, err := s.createTaskTodo(ctx, "Original fix", "Fix login", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	brief, err := s.ensureTaskBrief(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.createTaskTodo(ctx, "Legacy successor", "Finish login", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	legacyLink(t, s, brief.ID, second.ID, first.ID, "The old Agent stopped")
	if got, isErr := tool(t, s, "task_review", withTodo(first.ID, closeTaskArgs("unwanted", "superseded"))); isErr {
		t.Fatal(got)
	}
	if got, _ := s.briefOfTodo(second.ID); got.Result != nil {
		t.Fatalf("cancelling a historical predecessor ended its open successor's brief: %+v", got.Result)
	}
	lineage := s.taskLineage(second.ID)
	if len(lineage) != 2 || lineage[0].SupersededBy != second.ID ||
		lineage[0].Why != "The old Agent stopped" || lineage[1].Continues != first.ID || !lineage[1].Current {
		t.Fatalf("legacy lineage was lost: %+v", lineage)
	}
}

// Work the assistant starts after a supervision message is marked as its own, with what it followed; an older message
// of the owner's is not attributed to it.
func TestBriefOfAssistantInitiatedWork(t *testing.T) {
	s, _, asked := briefService(t, "what is on my calendar today?")
	s.turnCtx.Ended("conv1")
	givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision},
		prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{ID: "todo_1", Title: "deploy", Kind: sigWorkerStopped}}}))
	if got, isErr := tool(t, s, "task_plan", briefTask(nil)); isErr {
		t.Fatal(got)
	}
	waitFor(t, "the agent", func() bool { return len(onlyTodo(s).Agents) == 1 })
	b, ok := s.briefOfTodo(onlyTodo(s).ID)
	if !ok || b.Request != nil || b.StartedBy != briefByAssistant || b.Trigger != "supervision" {
		t.Fatalf("brief = %+v", b)
	}
	// A scheduled routine's run is a routine's, another conversation's message the assistant's; a turn not known names
	// nobody.
	for _, c := range []struct {
		source *proto.MessageSource
		by     string
	}{
		{&proto.MessageSource{Kind: proto.SourcePatrol, Title: "evening review"}, briefByRoutine},
		{&proto.MessageSource{Kind: proto.SourceConversation, Title: "billing"}, briefByAssistant},
		{nil, briefByUnknown},
	} {
		s.turnCtx.Ended("conv1")
		conversation := "conv1"
		if c.source != nil {
			givenPersonaTurn(s, conversation, c.source, "run")
		} else {
			conversation = "never-seen"
		}
		if got := s.briefOrigin(context.Background(), conversation); got.StartedBy != c.by || got.Request != nil {
			t.Fatalf("%s: %+v", c.by, got)
		}
	}
	// A long message of the owner's is cut with a pointer to the rest.
	long := strings.Repeat("x", briefRequestMax+50)
	s.turnCtx.Ended("conv1")
	givenOwnerTurn(s, "conv1", "m9", long, asked)
	got := s.briefOrigin(context.Background(), "conv1")
	if got.Request == nil || !got.Request.Truncated || len([]rune(got.Request.Text)) != briefRequestMax || got.Request.MessageID != "m9" ||
		got.StartedBy != briefByOwner {
		t.Fatalf("request = %+v", got.Request)
	}
}

// A scope change is an entry in the brief's log that applies the new criteria; the brief itself stays. New criteria
// declare their effects; one the task did not declare is a step only the owner may allow, which requires the owner's
// own turn, and the task declares it from then on. The change is in the next briefing, once.
func TestTaskScopeIsLogged(t *testing.T) {
	s, f, asked := briefService(t, "please fix the login crash before Friday")
	if got, isErr := tool(t, s, "task_plan", briefTask(nil)); isErr {
		t.Fatal(got)
	}
	waitFor(t, "the agent", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)
	supervision := proto.Item{ID: "m2", Seq: 2, TS: asked.Add(time.Hour), Role: "user", Kind: proto.KindText,
		Text: prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{ID: todo.ID, Title: todo.Title, Kind: sigWorkerStopped}}})}
	f.setItems(supervision)
	s.turnCtx.Ended("conv1")
	givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision}, supervision.Text)

	if got, isErr := tool(t, s, "todo_update", map[string]any{"id": todo.ID, "why": "x"}); !isErr {
		t.Fatalf("a change without words: %s", got)
	}
	// Dropping a criterion: logged, applied, the brief unchanged.
	got, isErr := tool(t, s, "todo_update", map[string]any{"id": todo.ID,
		"why": "the simulator cannot rotate in CI", "done_when": []string{"PR merged to main"}})
	if isErr || !strings.Contains(got, "Logged") {
		t.Fatalf("todo_update: %s", got)
	}
	b, _ := s.briefOfTodo(todo.ID)
	if len(b.DoneWhen) != 2 || len(b.Criteria) != 1 || b.ExpectMinutes != 0 || b.ExpectNow != 0 || len(b.Log) != 2 ||
		b.Log[1].Kind != briefEventScope || b.Log[1].By != "conv1" ||
		!b.ClockAt.Equal(b.Log[1].At) {
		t.Fatalf("brief = %+v", b)
	}
	if v := onlyTodo(s).Supervision; strings.Join(v.DoneWhen, "|") != "PR merged to main" || v.ExpectMinutes != 0 {
		t.Fatalf("ledger = %+v", v)
	}
	// Adding a deploy: not the supervisor's to add after a supervision message, and not without saying so.
	risky := map[string]any{"id": todo.ID, "why": "it is ready",
		"done_when": []string{"PR merged to main", "deployed to production and checked"}}
	if got, isErr := tool(t, s, "todo_update", risky); !isErr || !strings.Contains(got, "give effects") {
		t.Fatalf("new criteria without their effects: %s", got)
	}
	risky["effects"] = []string{"deploy-production"}
	if got, isErr := tool(t, s, "todo_update", risky); !isErr || !strings.Contains(got, "only the owner may allow (deploy-production)") || !strings.Contains(got, "native question tool") {
		t.Fatalf("a risky change after a supervision message: %s", got)
	}
	if b, _ := s.briefOfTodo(todo.ID); len(b.Log) != 2 || len(b.Criteria) != 1 {
		t.Fatalf("the refused change was applied: %+v", b)
	}
	// The owner says yes: the turn their message starts may add the step, and the message stays on the entry.
	f.setItems(supervision, proto.Item{ID: "m3", Seq: 3, TS: asked.Add(2 * time.Hour), Role: "user", Kind: proto.KindText, Text: "yes, deploy it to production too"})
	s.turnCtx.Ended("conv1")
	givenOwnerTurn(s, "conv1", "m3", "yes, deploy it to production too", asked.Add(2*time.Hour))
	if got, isErr := tool(t, s, "todo_update", risky); isErr {
		t.Fatalf("the approved change: %s", got)
	}
	b, _ = s.briefOfTodo(todo.ID)
	if e := b.Log[len(b.Log)-1]; e.Approval == nil || e.Approval.Text != "yes, deploy it to production too" || e.Approval.MessageID != "m3" ||
		!slices.Equal(e.Effects, []string{"deploy-production"}) {
		t.Fatalf("approval = %+v", e)
	}
	if effects, _, ok := s.declaredEffects(context.Background(), todo); !ok || !slices.Contains(effects, "deploy-production") {
		t.Fatalf("the allowed effect is not the task's: %v, %t", effects, ok)
	}
	// Another conversation is not its supervisor.
	raw, _ := json.Marshal(map[string]any{"id": todo.ID, "why": "y", "done_when": []string{"x"}})
	if r := s.Tool(context.Background(), ToolCall{Name: "todo_update", Arguments: raw, MachineID: "server", SessionID: "conv2"}); !r.IsError {
		t.Fatalf("another conversation changed the scope: %+v", r)
	}

	// The next briefing says the changes, in the owner's words; the one after has nothing new to say of it.
	now := time.Now()
	open, done := s.briefDigest(context.Background(), now, s.briefDigestSince(context.Background(), now), time.UTC)
	if len(done) != 0 || len(open) != 1 || open[0].Words != "please fix the login crash before Friday" || open[0].Date != "2026-11-03" ||
		len(open[0].Scope) != 2 || open[0].Scope[0] != "the simulator cannot rotate in CI" {
		t.Fatalf("digest = %+v / %+v", open, done)
	}
	s.briefDigestTold(context.Background(), now)
	if open, _ := s.briefDigest(context.Background(), now.Add(time.Hour), s.briefDigestSince(context.Background(), now.Add(time.Hour)), time.UTC); len(open) != 0 {
		t.Fatalf("an unchanged task that needs nothing was listed again: %+v", open)
	}
}

func TestTodoUpdateScopesANamedAgentsTaskThroughItsBrief(t *testing.T) {
	s, f, _ := briefService(t, "keep an eye on the weekly report agent")
	secretary(f)
	if got, isErr := tool(t, s, "task_plan", map[string]any{"tasks": []map[string]any{{"title": "weekly report", "prompt": "go on", "machine": "box",
		"agent": "sec00001", "done_when": []string{"the table link is posted"}}}}); isErr {
		t.Fatal(got)
	}
	requestTestIdle(t, s)
	todo := onlyTodo(s)
	b, ok := s.briefOfTodo(todo.ID)
	if !ok || b.Reconstructed || len(b.DoneWhen) != 1 || len(briefEventsOf(b, briefEventScope)) != 0 {
		t.Fatalf("brief = %+v, %v", b, ok)
	}
	// A turn the owner did not start: a risky criterion is refused, a plain one is logged.
	stalled := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{ID: todo.ID, Title: todo.Title, Kind: sigWorkerStopped}}})
	f.setItems(proto.Item{ID: "m2", Role: "user", Kind: proto.KindText, TS: time.Now(), Text: stalled})
	s.turnCtx.Ended("conv1")
	givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision}, stalled)
	if got, isErr := tool(t, s, "todo_update", map[string]any{"id": todo.ID, "why": "include deployment", "effects": []string{"deploy-test"},
		"done_when": []string{"the table link is posted", "deployed to preview"}}); !isErr || !strings.Contains(got, "only the owner may allow") {
		t.Fatalf("todo_update with a risky criterion: %s", got)
	}
	if got, isErr := tool(t, s, "todo_update", map[string]any{"id": todo.ID, "why": "include the comparison", "notes": "Use the weekly table.",
		"effects": []string{}, "done_when": []string{"the table link is posted", "last week's column is there"}}); isErr {
		t.Fatalf("todo_update: %s", got)
	}
	b, _ = s.briefOfTodo(todo.ID)
	scopes := briefEventsOf(b, briefEventScope)
	if len(scopes) != 1 || scopes[0].Why != "include the comparison" || len(b.DoneWhen) != 1 || len(b.Criteria) != 2 {
		t.Fatalf("todo_update did not go through the log: %+v", b)
	}
	if updated := onlyTodo(s); len(updated.Supervision.DoneWhen) != 2 || updated.Notes != "Use the weekly table." {
		t.Fatalf("updated task = %+v", updated)
	}
	if sent := sentToAgent(f); len(sent) != 2 || !strings.Contains(sent[1], "last week's column is there") {
		t.Fatalf("the live Agent did not get the criteria: %q", sent)
	}
}

// A task past its clock is raised once to its supervisor and then stands as overdue in the briefing; a scope change
// starts the clock again.

// A task from before briefs gets one from what it still has: its title as the goal, its notes as the prompt at
// hand-over (not the owner's words), marked reconstructed; nothing is invented.
func TestBriefReconstructedForOldTasks(t *testing.T) {
	s, f, _ := briefService(t, "an unrelated later message")
	ctx := context.Background()
	todo, err := s.newTodo(ctx, "migrate the logs", "you are taking over a session that stopped half-way", "conv1", "", true)
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"old logs are gone"}, 45)
	f.setSessions("box", proto.Session{SessionID: "s9", MachineID: "box", Status: proto.StatusIdle})
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s9", "migrate the logs", "/code", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.briefOfTodo(todo.ID); ok {
		t.Fatal("it has a brief already")
	}
	s.superviseWatch(ctx, time.Now())
	b, ok := s.briefOfTodo(todo.ID)
	if !ok || !b.Reconstructed || b.Request != nil || b.StartedBy != briefByUnknown || b.Goal != "migrate the logs" ||
		b.Handover != "you are taking over a session that stopped half-way" || strings.Join(b.Criteria, "|") != "old logs are gone" ||
		b.ExpectNow != 45 || !b.CreatedAt.Equal(todo.CreatedAt) {
		t.Fatalf("brief = %+v, %v", b, ok)
	}
	raw, _ := s.todoView(ctx, todo.ID)
	if !strings.Contains(string(raw), `"reconstructed":true`) || strings.Contains(string(raw), "an unrelated later message") {
		t.Fatalf("view = %s", raw)
	}
}

// A natural wake carries the event details without restating the task brief.
func TestGoldenSuperviseBrief(t *testing.T) {
	entries := []prompts.SuperviseEntry{
		{ID: "todo_1", Title: "接手登录修复", Kind: sigCheckDue, Detail: "Check whether the login fix has landed.", DoneWhen: []string{"PR 合并到 main"},
			Asked: "登录页横屏会崩，周五前修好", AskedAt: "2026-11-03"},
		{ID: "todo_2", Title: "清理旧日志", Kind: sigWorkerStopped, Last: "Removed logs older than 30 days.", DoneWhen: []string{"旧日志已删除"},
			Started: briefByAssistant, StartedWhy: "部署任务留下的尾巴"},
	}
	golden(t, "supervise.brief", prompts.RenderSupervise(prompts.Supervise{Entries: new(Service).withSpecNotices(entries, "")}))
}

// The briefing's facts with briefs: open work in the owner's words, and what ended since the last briefing with each
// criterion's result. Without any, the facts read as before (routine_facts golden).
func TestGoldenBriefFactsBriefs(t *testing.T) {
	golden(t, "routine_facts.briefs", prompts.RenderBriefFacts(prompts.BriefFacts{Card: true, Hours: 12,
		Briefs: []prompts.BriefTask{
			{Date: "2026-11-03", Words: "登录页横屏会崩，周五前修好", Now: "测试补完了，等合并", Need: "要不要今天合并", Overdue: true,
				Scope: []string{"不再要求横屏测试"}},
			{Date: "2026-11-05", By: briefByAssistant, Goal: "清理旧日志", Now: "在做", Decide: true},
		},
		BriefsDone: []prompts.BriefTask{
			{Date: "2026-11-01", Words: "把周报整理一下", Now: "验收通过", Result: []prompts.BriefCriterion{{Criterion: "周报发到群里", State: "met"},
				{Criterion: "附上数据表", State: "dropped", Change: "数据表下周才有"}, {Criterion: "配图", State: "unchecked"}}, AlsoDone: []string{"顺手修了模板"}},
			{Date: "2026-11-02", By: briefByRoutine, Goal: "巡检", Now: "不做了", Cancelled: true},
		}}))
}

func briefEventsOf(b TaskBrief, kind string) []BriefEvent {
	var out []BriefEvent
	for _, e := range b.Log {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}
